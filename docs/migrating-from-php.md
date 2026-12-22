# Migrating from PHP

Side-by-side mapping from `laravel-notification-channels/discord` 1.8.0 in PHP to `laravel-go-discord` on Laravel for Go v0.5.0, including every deliberate difference.

## Message and channel before/after

PHP:

```php
use NotificationChannels\Discord\DiscordChannel;
use NotificationChannels\Discord\DiscordMessage;

class DeployFinished extends Notification
{
    public function via($notifiable)
    {
        return [DiscordChannel::class];
    }

    public function toDiscord($notifiable)
    {
        return DiscordMessage::create('Deployed v1.0.0!')
            ->embed(['title' => 'Release v1.0.0', 'url' => 'https://example.com/releases/v1.0.0'])
            ->components([
                [
                    'type' => 1,
                    'components' => [
                        ['type' => 2, 'label' => 'View', 'style' => 5, 'url' => 'https://example.com/releases/v1.0.0'],
                    ],
                ],
            ]);
    }
}
```

Go:

```go
type DeployFinished struct{}

func (DeployFinished) Messages(_ context.Context, _ *DeployTeam) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create("Deployed v1.0.0!").
				Embed(map[string]any{
					"title": "Release v1.0.0",
					"url":   "https://example.com/releases/v1.0.0",
				}).
				Components([]map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{"type": 2, "label": "View", "style": 5, "url": "https://example.com/releases/v1.0.0"},
						},
					},
				}),
		},
	}, nil
}
```

## API and configuration mapping

| PHP (`laravel-notification-channels/discord` 1.8.0) | Go (`laravel-go-discord`) |
| --- | --- |
| `config('services.discord.token')` | `DISCORD_BOT_TOKEN` (fallback `DISCORD_TOKEN`) via `laraveldiscord.Config` |
| `DiscordServiceProvider` | `laraveldiscord.New()` in `laravel.Options.Packages` |
| `DiscordChannel::class` | `laraveldiscord.Channel` (channel name `"discord"`) |
| `routeNotificationForDiscord()` | `laraveldiscord.Notifiable` (`DiscordRoute() laraveldiscord.Route`) |
| `Notification::route('discord', $channelId)` | `notification.Routes{"discord": laraveldiscord.ChannelRoute(channelID)}` |
| `DiscordMessage::create($body, $embed, $components)` | `discord.Create(body).Embed(...).Components(...)` |
| `$message->body($body)` | `message.Body(body)` |
| `$message->embed($embed)` | `message.Embed(embed)` (plus `.AddEmbed(...)` and `.Embeds(...)`) |
| `$message->components($components)` | `message.Components(components)` (plus `.AddComponent(...)`) |
| `app(Discord::class)->send($channel, $data)` (raw array) | `laraveldiscord.SendRaw(ctx, channelID, payload)` |
| `app(Discord::class)->send($channel, $msgPayload)` (message) | `laraveldiscord.Send(ctx, channelID, msg)` |
| `app(Discord::class)->getPrivateChannel($userId)` | `laraveldiscord.GetPrivateChannel(ctx, userID)` |
| `CouldNotSendNotification::serviceRespondedWithAnHttpError` | `*discord.HTTPError` (`errors.Is(err, discord.ErrHTTP)`) |
| `CouldNotSendNotification::serviceRespondedWithAnApiError` | `*discord.APIError` (`errors.Is(err, discord.ErrAPI)`) |
| `CouldNotSendNotification::serviceCommunicationError` | `*discord.CommunicationError` (`errors.Is(err, discord.ErrCommunication)`) |
| `php artisan discord:setup` | `go run . discord:setup` (`laraveldiscord.SetupCommand`) |
| `SetupCommand::getSocket($gateway)` | `discord.GatewayTransport` (`discord.NewWebSocketGatewayTransport`) |

## Deliberate divergences (`parity.toml`)

Three abilities deliberately differ from PHP 1.8.0:

- **No-route message-building order (`channel.skip_without_route`):** PHP's `DiscordChannel::send()` inspects the recipient route before calling `toDiscord()`. In Laravel for Go v0.5.0, `notification.Notifier` invokes `Notification.Messages(ctx, notifiable)` once to collect payloads for all channels before checking each channel's route; returning a zero `Route` skips Discord delivery cleanly with zero HTTP requests.
- **WebSocket factory (`setup.get_socket`):** Instead of a subclassable `SetupCommand::getSocket($gateway)` method returning `WebSocket\Client`, Go injects the `discord.GatewayTransport` interface with a built-in, zero-logging pure-stdlib RFC 6455 `WebSocketGatewayTransport`.
- **Gateway v10 `Hello -> Identify -> READY` (`setup.gateway_identify`):** PHP sends a legacy OP 2 Identify frame (without `intents`, using `$`-prefixed properties) before reading and treats OP 10 `Hello` as success. Because Discord sends `Hello` before authenticating the token, PHP can exit `0` for a revoked token. Go connects with `?v=10&encoding=json`, reads OP 10 `Hello` and validates `d.heartbeat_interval` first, sends OP 2 `Identify` with `intents: 0` and `os`/`browser`/`device` properties, services OP 1 heartbeats, and requires OP 0 `READY` (failing on auth close code `4004`, OP 9 `Invalid Session`, or timeout).

## Additional Go and security differences

- **Immutable builders:** `discord.Message` is a value type; every builder method returns a modified copy rather than mutating in place.
- **Production boot guard:** `laraveldiscord.Package.Register` fails startup in `APP_ENV=production` when no usable bot token is configured or when a `*discordtest.Fake` is installed.
- **Direct-message route helper:** In addition to `ChannelRoute` and `GetPrivateChannel`, `laraveldiscord.DirectMessageRoute(userID)` opens the user's DM channel automatically before posting.
- **Snowflake validation:** Channel IDs, user IDs, DM response IDs, and `discord:setup` OAuth client IDs must be valid Discord snowflakes (`1..=20` ASCII digits, non-zero `uint64`).
- **Strict endpoint, redirect, and error redaction rules:** `ParseEndpoint` and `ParseGatewayEndpoint` reject non-HTTPS/non-WSS outside numeric loopback (`127.0.0.0/8`, `::1`), reject raw and percent-encoded `.`/`..` path segments, reject HTTP `3xx` redirects, enforce 1 MiB response limits, validate 2xx `"code"` fields with exact decimal integer parsing, and withhold unrecognized peer error text.
- **Setup UX details:** `BuildOAuthAuthorizeURL` omits PHP's stray `?&` query separator, `discord:setup` exits with POSIX status `1` on failure, and a `GET /gateway` response omitting `"url"` logs the same fallback warning as an HTTP gateway error.
