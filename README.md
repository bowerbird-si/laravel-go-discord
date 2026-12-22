# laravel-go-discord

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-discord/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-discord/actions/workflows/ci.yml) [![status: alpha](https://img.shields.io/badge/status-alpha-orange?style=flat)](#status-and-licence) [![Go reference](https://img.shields.io/badge/pkg.go.dev-reference-blue?style=flat&logo=go)](https://pkg.go.dev/github.com/bowerbird-si/laravel-go-discord) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://oss.bowerbird.si/go-discord/) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%2038%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE) [![Discord](https://img.shields.io/badge/community-Discord-5865F2?style=flat&logo=discord)](https://bowerbird.si/community)
<!-- /kit:badges -->

Go port of [`laravel-notification-channels/discord`](https://github.com/laravel-notification-channels/discord) 1.8.0: Discord Bot API notification channel for Go and Laravel for Go, with fluent message builder, DM channel resolution, and Gateway v10 `discord:setup` command.

The module has three packages. The root `discord` package imports only the Go standard library: it builds PHP-compatible JSON payloads (`content`, `embeds`, `components`), validates snowflakes and endpoints, sends REST requests (`POST /channels/{channel}/messages`, `POST /users/@me/channels`, `GET /gateway`), redacts bot tokens fail-closed, and implements a zero-logging RFC 6455 Discord Gateway v10 handshake. `laraveldiscord` adds the `"discord"` Laravel for Go v0.5.0 notification channel, `DISCORD_*` configuration, `Service`, and the `discord:setup` console command. `discordtest` provides an in-memory fake for tests.

## Quick start

```shellscript
go get github.com/bowerbird-si/laravel-go-discord
```

```go
package main

import (
	"encoding/json"
	"fmt"

	"github.com/bowerbird-si/laravel-go-discord"
)

func main() {
	message := discord.Create("Deployment **v1.0.0** is live!").
		Embed(map[string]any{
			"title": "Release v1.0.0",
			"url":   "https://example.com/releases/v1.0.0",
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
						"url":   "https://example.com/releases/v1.0.0",
					},
				},
			},
		})

	raw, err := json.Marshal(message.ToPayload())
	if err != nil {
		panic(err)
	}
	fmt.Println(string(raw))
}
```

This matches [`example_test.go`](example_test.go); CI compiles and runs it.

In a Laravel for Go application, register `laraveldiscord.New()`, implement `laraveldiscord.Notifiable` on your recipient model, and return a `discord.Message` from `Messages`:

```go
type deployTeam struct {
	ChannelID string
}

func (t *deployTeam) DiscordRoute() laraveldiscord.Route {
	return laraveldiscord.ChannelRoute(t.ChannelID)
}

type deployFinished struct {
	Version string
}

func (n deployFinished) Messages(_ context.Context, _ *deployTeam) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create(fmt.Sprintf("Deployment **%s** is live!", n.Version)).
				Embed(map[string]any{
					"title": "Release " + n.Version,
					"url":   "https://example.com/releases/" + n.Version,
				}),
		},
	}, nil
}

// In bootstrap/app.go:
opts := laravel.Options{
	Packages: []laravel.Package{
		laraveldiscord.New(),
	},
}
```

This matches [`laraveldiscord/example_test.go`](laraveldiscord/example_test.go). Set `DISCORD_BOT_TOKEN` to send real notifications.

## PHP parity

<!-- kit:parity -->
Follows [laravel-notification-channels/discord](https://github.com/laravel-notification-channels/discord) 1.8.0 (commit `6f6febc0a63c`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 17 | 14 | 3 | 0 | 38 | 2026-12-11 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-discord/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

Every deliberate difference is recorded in [`parity.toml`](parity.toml) and detailed in [Migrating from PHP](docs/migrating-from-php.md):

- **No-route message-building order (`channel.skip_without_route`):** PHP's `DiscordChannel::send()` checks the recipient route before calling `toDiscord()`. In Laravel for Go v0.5.0, `notification.Notifier` calls `Notification.Messages(ctx, notifiable)` once to gather payloads for all channels before evaluating each channel's route; when `DiscordRoute()` returns a zero `Route`, the `"discord"` channel skips delivery cleanly with zero HTTP requests.
- **WebSocket factory (`setup.get_socket`):** Instead of a subclassable `SetupCommand::getSocket($gateway)` factory returning `WebSocket\Client`, Go injects the `discord.GatewayTransport` interface with a built-in, zero-logging pure-stdlib RFC 6455 `WebSocketGatewayTransport`.
- **Gateway identify handshake (`setup.gateway_identify`):** PHP 1.8.0 sends a legacy OP 2 Identify frame (without `intents`, using `$`-prefixed properties) before reading and treats OP 10 `Hello` as success. Because Discord sends `Hello` before authenticating the token, that check can report success for a revoked token. Go implements Discord Gateway v10 (`?v=10&encoding=json`): reads OP 10 `Hello` and validates `d.heartbeat_interval` first, sends OP 2 `Identify` with `intents: 0` and `os`/`browser`/`device` properties, services OP 1 heartbeats, and requires OP 0 `READY` (failing on close code `4004`, OP 9 `Invalid Session`, or timeout).
- **Snowflake ID validation:** Channel IDs, user IDs, DM channel response IDs, and `discord:setup` OAuth client IDs are validated as Discord snowflakes (`1..=20` ASCII digits, non-zero `uint64`) before reaching URL paths or OAuth links.
- **Token, URL, and error redaction:** `BotToken` redacts itself across `String`, `GoString`, `Format`, `LogValue`, and `MarshalText`, compares equal-length tokens in constant time, and refuses JSON marshaling. `Client` stores internal fields behind an unexported pointer with nil-safe pointer-receiver formatters so formatting `*Client`, `Client`, and `(*Client)(nil)` never panics or leaks credentials. Peer HTTP/API error descriptions preserve only an explicit allowlist of recognized harmless Discord descriptions (`error description withheld` otherwise). `ParseEndpoint` and `ParseGatewayEndpoint` require ASCII hostnames and `https://` / `wss://` outside numeric loopback (`127.0.0.0/8`, `::1`), reject raw and percent-encoded `.`/`..` path segments, and reject HTTP `3xx` redirects.
- **Strict 2xx JSON validation and setup UX:** 2xx replies must be valid JSON objects within 1 MiB (`MaxResponseBytes`) and parse `"code"` with exact decimal arithmetic, failing closed on negative, fractional, or out-of-range values. `BuildOAuthAuthorizeURL` omits PHP's stray `?&` separator, `discord:setup` exits with status `1` on failure, and missing gateway URLs emit a fallback warning just like HTTP gateway errors.
- **Direct-message route helper:** In addition to `ChannelRoute` and `GetPrivateChannel`, `laraveldiscord.DirectMessageRoute(userID)` opens the user's DM channel automatically before posting.

## Installation and configuration

Install the module, register `laraveldiscord.New()` in `bootstrap/app.go`, and configure:

| Variable | What | Default |
| --- | --- | --- |
| `DISCORD_BOT_TOKEN` | Discord Bot API token (`Authorization: Bot <token>`). | none |
| `DISCORD_TOKEN` | Fallback bot token when `DISCORD_BOT_TOKEN` is unset or blank. | none |
| `DISCORD_BASE_URI` | REST API base URL (`https://`, or `http://` on a numeric loopback IP). | `https://discord.com/api` |
| `DISCORD_GATEWAY_URL` | Fallback WebSocket gateway URL (`wss://`, or `ws://` on a numeric loopback IP). | `wss://gateway.discord.gg` |
| `DISCORD_TIMEOUT` | Per-request REST and gateway timeout (duration such as `30s`, or positive integer seconds `30`). | `30s` |
| `DISCORD_CONNECT_TIMEOUT` | TCP/TLS connection timeout (duration or positive integer seconds). | `10s` |

In `APP_ENV=production`, the application refuses to start without a usable bot token or with a `*discordtest.Fake` installed. See [Configuration](docs/configuration.md), [Setup command](docs/setup-command.md), and [Security](docs/security.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-discord` | `go.laravel.com` v0.5.0 | v0.5.0 | v0.5.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
31 tests · 38 PHP fixtures · 6 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-discord`](https://github.com/bowerbird-si/laravel-rust-discord): the Rust version of this package.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing tests, parity cases, docs fixes, and features. Contributions written with AI coding agents are welcome too; please say what you checked. Run `scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you are unsure, open an issue first.

## Credits

Based on [`laravel-notification-channels/discord`](https://github.com/laravel-notification-channels/discord) 1.8.0 (MIT). Its licence notice is kept in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active.

<!-- kit:licence -->
Licence: [MIT](LICENSE).
<!-- /kit:licence -->

Community package, not affiliated with Laravel.
