package discordtest_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/discordtest"
)

func TestFakeRecordsAndScriptedFailures(t *testing.T) {
	t.Parallel()

	fake := discordtest.New()
	fake.AssertNothingSent(t)

	// Send and assert defensive copy.
	payload := map[string]any{"content": "Hello", "embeds": []map[string]any{{"title": "T"}}}
	resp, err := fake.SendRaw(context.Background(), "123456789012345678", payload)
	if err != nil {
		t.Fatalf("SendRaw: %v", err)
	}
	payload["content"] = "MutatedOutside"
	if resp["channel_id"] != "123456789012345678" {
		t.Errorf("unexpected response: %#v", resp)
	}
	fake.AssertSentTimes(t, 1)
	fake.AssertSentTo(t, "123456789012345678", func(r discordtest.SentRecord) bool {
		return r.Content() == "Hello"
	})

	// Invalid snowflake rejected even on fake.
	if _, err := fake.Send(context.Background(), "../bad", discord.Create("x")); !errors.Is(err, discord.ErrInvalidSnowflake) {
		t.Errorf("invalid snowflake error = %v, want ErrInvalidSnowflake", err)
	}

	// Private channel resolution (configured and auto-generated).
	fake.SetPrivateChannel("987654321098765432", "111222333444555666")
	ch, err := fake.GetPrivateChannel(context.Background(), "987654321098765432")
	if err != nil || ch.String() != "111222333444555666" {
		t.Fatalf("GetPrivateChannel configured = (%v, %v)", ch, err)
	}
	autoCh, err := fake.GetPrivateChannel(context.Background(), "222333444555666777")
	if err != nil || autoCh.IsZero() {
		t.Fatalf("GetPrivateChannel auto = (%v, %v)", autoCh, err)
	}
	fake.AssertPrivateChannelResolved(t, "987654321098765432")

	// Scripted per-channel and rate-limit failures.
	fake.FailChannel("123456789012345678", discordtest.FailureRateLimited(2*time.Second))
	_, err = fake.Send(context.Background(), "123456789012345678", discord.Create("fail"))
	var httpErr *discord.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != 429 || httpErr.RetryAfter != 2*time.Second {
		t.Fatalf("expected 429 HTTPError, got %v", err)
	}

	// Gateway discovery and identify recording (origin-only summary).
	gwEP, _ := discord.ParseGatewayEndpoint("wss://custom.discord.gg/secret-path?foo=bar")
	fake.SetGateway(gwEP)
	res, err := fake.IdentifyGateway(context.Background(), discord.DefaultGatewayIdentifyProperties())
	if err != nil || res.UsedFallback {
		t.Fatalf("IdentifyGateway: (%v, %v)", res, err)
	}
	fake.AssertGatewayIdentified(t, func(r discordtest.GatewayIdentifyRecord) bool {
		return r.EndpointSummary == "wss://custom.discord.gg"
	})

	fake.FailGatewayDiscovery()
	fallbackRes := fake.GetGatewayOrDefault(context.Background())
	if !fallbackRes.UsedFallback {
		t.Errorf("expected fallback on FailGatewayDiscovery")
	}

	fake.FailIdentify(discordtest.FailureGateway("auth failed"))
	if _, err := fake.IdentifyGateway(context.Background(), discord.DefaultGatewayIdentifyProperties()); !errors.Is(err, discord.ErrGateway) {
		t.Errorf("expected ErrGateway, got %v", err)
	}

	fake.FailAll(discordtest.FailureAPI(10003, "Unknown channel"))
	if _, err := fake.Send(context.Background(), "333444555666777888", discord.Create("x")); !errors.Is(err, discord.ErrAPI) {
		t.Errorf("expected ErrAPI, got %v", err)
	}

	fake.Reset()
	fake.AssertNothingSent(t)
}

func TestFakeConcurrencySafe(t *testing.T) {
	t.Parallel()

	fake := discordtest.New()
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = fake.Send(context.Background(), "123456789012345678", discord.Create("parallel"))
			_, _ = fake.GetPrivateChannel(context.Background(), "987654321098765432")
		}()
	}
	wg.Wait()
	fake.AssertSentTimes(t, 16)
}
