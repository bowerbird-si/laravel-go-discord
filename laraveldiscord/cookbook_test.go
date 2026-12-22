package laraveldiscord_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/discordtest"
	"github.com/bowerbird-si/laravel-go-discord/laraveldiscord"
)

type cookbookDeployAlert struct {
	Version string
	URL     string
}

func (a cookbookDeployAlert) Messages(_ context.Context, _ notification.Routes) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create(fmt.Sprintf("Deployment **%s** is live!", a.Version)).
				Embed(map[string]any{
					"title": "Release " + a.Version,
					"url":   a.URL,
					"color": 5814783,
				}).
				Components([]map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{
								"type":  2,
								"label": "View Release",
								"style": 5,
								"url":   a.URL,
							},
						},
					},
				}),
		},
	}, nil
}

type cookbookAccountUser struct {
	DiscordUserID string
}

func (u *cookbookAccountUser) DiscordRoute() laraveldiscord.Route {
	return laraveldiscord.DirectMessageRoute(u.DiscordUserID)
}

type cookbookExportReady struct {
	FileName string
}

func (n cookbookExportReady) Messages(_ context.Context, _ *cookbookAccountUser) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create(fmt.Sprintf("Your export **%s** is ready to download.", n.FileName)),
		},
	}, nil
}

func sendWithErrorHandling(ctx context.Context, channelID string, msg discord.Message) (time.Duration, error) {
	_, err := laraveldiscord.Send(ctx, channelID, msg)
	if err == nil {
		return 0, nil
	}
	var httpErr *discord.HTTPError
	if errors.As(err, &httpErr) {
		if httpErr.Status == 429 && httpErr.HasRetryAfter {
			return httpErr.RetryAfter, err
		}
		if httpErr.Permanent() {
			return 0, fmt.Errorf("permanent Discord HTTP %d failure: %w", httpErr.Status, err)
		}
	}
	var apiErr *discord.APIError
	if errors.As(err, &apiErr) {
		return 0, fmt.Errorf("Discord API code %d: %w", apiErr.Code, err)
	}
	return 0, err
}

// TestCookbookRecipes compiles and executes all recipes documented in docs/cookbook.md.
func TestCookbookRecipes(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "testing",
			"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		}),
		Packages: []laravel.Package{
			laraveldiscord.New(func(cfg *laraveldiscord.Config) {
				cfg.Queue = "notifications"
			}),
		},
	})
	fake := laraveldiscord.Fake(client)

	// Recipe 1: Deployment alert on channel route.
	routes := notification.Routes{
		laraveldiscord.ChannelName: laraveldiscord.ChannelRoute("123456789012345678"),
	}
	if err := notification.Send(client.Context(), cookbookDeployAlert{
		Version: "v1.0.0",
		URL:     "https://example.com/releases/v1.0.0",
	}, routes); err != nil {
		t.Fatalf("deploy alert failed: %v", err)
	}
	fake.AssertSentTo(t, "123456789012345678", func(r discordtest.SentRecord) bool {
		return strings.Contains(r.Content(), "v1.0.0")
	})

	// Recipe 2: Automatic DM route.
	fake.SetPrivateChannel("987654321098765432", "111222333444555666")
	user := &cookbookAccountUser{DiscordUserID: "987654321098765432"}
	if err := notification.Send(client.Context(), cookbookExportReady{FileName: "report.csv"}, user); err != nil {
		t.Fatalf("DM recipe failed: %v", err)
	}
	fake.AssertPrivateChannelResolved(t, "987654321098765432")
	fake.AssertSentTo(t, "111222333444555666", func(r discordtest.SentRecord) bool {
		return strings.Contains(r.Content(), "report.csv")
	})

	// Recipe 3: Explicit DM channel caching lookup.
	ch, err := laraveldiscord.GetPrivateChannel(client.Context(), "987654321098765432")
	if err != nil || ch.String() != "111222333444555666" {
		t.Fatalf("GetPrivateChannel recipe = (%v, %v)", ch, err)
	}

	// Recipe 4: Queued delivery.
	if err := notification.Queue(client.Context(), cookbookExportReady{FileName: "queued.csv"}, user); err != nil {
		t.Fatalf("Queue recipe failed: %v", err)
	}

	// Recipe 5: Error handling (429 RetryAfter + APIError).
	fake.FailChannel("222333444555666777", discordtest.FailureRateLimited(3*time.Second))
	retryAfter, err := sendWithErrorHandling(client.Context(), "222333444555666777", discord.Create("rate limited"))
	if !errors.Is(err, discord.ErrHTTP) || retryAfter != 3*time.Second {
		t.Fatalf("rate limit recipe = (%v, %v)", retryAfter, err)
	}

	fake.FailChannel("333444555666777888", discordtest.FailureAPI(10003, "Unknown channel"))
	_, err = sendWithErrorHandling(client.Context(), "333444555666777888", discord.Create("api error"))
	if !errors.Is(err, discord.ErrAPI) {
		t.Fatalf("API error recipe = %v, want ErrAPI", err)
	}
}
