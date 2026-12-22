# Cookbook

End-to-end recipes for shipping Discord channel notifications, automatic direct messages, explicit DM channel caching, queued delivery, and error handling in Laravel for Go.

Every recipe below is compiled and tested in `laraveldiscord/cookbook_test.go`.

## Send a deployment alert to a channel

**Goal:** Deliver a release announcement with an embed and a link button to a fixed Discord channel using an on-demand route.

**Setup:** Register `laraveldiscord.New()` in `bootstrap/app.go` and set `DISCORD_BOT_TOKEN`.

```go
type DeployAlert struct {
	Version string
	URL     string
}

func (a DeployAlert) Messages(_ context.Context, _ notification.Routes) (notification.Messages, error) {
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

func sendDeployAlert(ctx context.Context, channelID, version, releaseURL string) error {
	routes := notification.Routes{
		laraveldiscord.ChannelName: laraveldiscord.ChannelRoute(channelID),
	}
	return notification.Send(ctx, DeployAlert{Version: version, URL: releaseURL}, routes)
}
```

**How it works and pitfalls:** `laraveldiscord.ChannelRoute("")` returns the zero `Route` and skips delivery without an error. Non-empty invalid IDs fail with `discord.ErrInvalidSnowflake` before any HTTP request is issued.

## Send a direct message to a user automatically

**Goal:** Route a user model directly to their Discord DM channel without calling `GetPrivateChannel` manually at every call site.

```go
type AccountUser struct {
	DiscordUserID string
}

func (u *AccountUser) DiscordRoute() laraveldiscord.Route {
	return laraveldiscord.DirectMessageRoute(u.DiscordUserID)
}

type ExportReady struct {
	FileName string
}

func (n ExportReady) Messages(_ context.Context, _ *AccountUser) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create(fmt.Sprintf("Your export **%s** is ready to download.", n.FileName)),
		},
	}, nil
}

func notifyExportReady(ctx context.Context, user *AccountUser, fileName string) error {
	return notification.Send(ctx, ExportReady{FileName: fileName}, user)
}
```

**How it works and pitfalls:** When `Channel` receives a `DirectMessageRoute`, it calls `POST /users/@me/channels` with `recipient_id` and then posts the message to the returned DM channel snowflake. Users who have blocked DMs from server bots return `*discord.HTTPError` with status `403` (`Permanent() == true`).

## Open and cache a user's DM channel once

**Goal:** Avoid repeating `POST /users/@me/channels` on every notification by resolving the DM channel ID once during account linking and storing the channel snowflake on the user record.

```go
func linkUserDMChannel(ctx context.Context, discordUserID string) (string, error) {
	dmChannel, err := laraveldiscord.GetPrivateChannel(ctx, discordUserID)
	if err != nil {
		return "", err
	}
	// Persist dmChannel.String() on the user model and return ChannelRoute(user.DiscordChannelID).
	return dmChannel.String(), nil
}
```

**How it works and pitfalls:** `GetPrivateChannel` validates both the input `discordUserID` and the `"id"` field returned by Discord as snowflakes, failing with `discord.ErrInvalidResponse` if Discord omits or returns a malformed `"id"`.

## Queue Discord notifications

**Goal:** Enqueue Discord deliveries onto a dedicated queue so web handlers return immediately and transient failures retry while permanent 4xx errors stop retrying.

```go
opts := laravel.Options{
	Packages: []laravel.Package{
		laraveldiscord.New(func(cfg *laraveldiscord.Config) {
			cfg.Queue = "notifications"
		}),
	},
}

func queueExportReady(ctx context.Context, user *AccountUser, fileName string) error {
	return notification.Queue(ctx, ExportReady{FileName: fileName}, user)
}
```

**How it works and pitfalls:** Both `laraveldiscord.Route` and `discord.Message` implement JSON marshaling compatible with `encoding/json/v2`. `Message.Validate()` runs before enqueueing so unserializable embeds fail early. Permanent failures (`ValidationError`, `APIError`, and 4xx `HTTPError` other than 408/429) implement `Permanent() bool` returning `true`.

## Handle Discord HTTP, rate-limit, and API errors

**Goal:** Inspect typed Discord errors to honor `RetryAfter` on HTTP 429 and distinguish permanent channel failures from transient transport failures.

```go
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
```

**How it works and pitfalls:** Error messages never include the bot token or unrecognized peer strings; peer error descriptions outside the allowlist appear as `error description withheld`.
