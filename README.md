# laravel-go-discord

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-discord/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-discord/actions/workflows/ci.yml) [![status: pre-release](https://img.shields.io/badge/status-pre--release-orange?style=flat)](#status-and-licence) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://github.com/bowerbird-si/laravel-go-discord/blob/main/docs/index.md) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%2038%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE)
<!-- /kit:badges -->

Go port of [`laravel-notification-channels/discord`](https://github.com/laravel-notification-channels/discord): Discord Bot API notification channel for Go and Laravel for Go, with message builder, DM channel resolution, and gateway setup command.

It aims to produce the same output as the PHP package on Laravel for Go, and is tested against fixtures
that PHP itself generates.

**Status:** in development, not released yet.

## Quick start

```sh
go get github.com/bowerbird-si/laravel-go-discord
```

```go
package discord_test

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-discord"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
	fmt.Println(discord.Version != "")
	// Output: true
}
```

The same code is in [`example_test.go`](example_test.go); CI compiles it, and runs it when it has an `// Output:` line.

## PHP parity

<!-- kit:parity -->
Follows [laravel-notification-channels/discord](https://github.com/laravel-notification-channels/discord) 1.8.0 (commit `6f6febc0a63c`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 17 | 15 | 2 | 0 | 38 | 2026-12-11 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-discord/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

- **WebSocket factory (`setup.get_socket`):** Instead of a subclassable `SetupCommand::getSocket($gateway)` factory returning `WebSocket\Client`, Go injects the `discord.GatewayTransport` interface with a pure-stdlib, zero-logging RFC 6455 `WebSocketGatewayTransport`.
- **Gateway identify handshake (`setup.gateway_identify`):** PHP 1.8.0 sends a legacy OP 2 Identify frame before reading and treats OP 10 `Hello` as success. Because Discord sends `Hello` before authenticating the token, that check can report success for a revoked token. Go implements Discord Gateway v10 (`?v=10&encoding=json`): reads OP 10 `Hello` first, sends OP 2 `Identify` with `intents: 0` and `os`/`browser`/`device` properties, services OP 1 heartbeats, and requires OP 0 `READY` (failing on close code `4004`, OP 9 `Invalid Session`, or timeout).
## Installation and configuration

See the [guide](https://github.com/bowerbird-si/laravel-go-discord/blob/main/docs/index.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-discord` | `go.laravel.com` v0.3.0 | v0.3.0 | v0.3.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
22 tests · 38 PHP fixtures · 4 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-discord`](https://github.com/bowerbird-si/laravel-rust-discord): the Rust version of this package.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing test cases, docs fixes, new
features. Contributions written with AI coding agents are welcome too; please say what you checked. Run
`scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you aren't
sure, open an issue first.

## Credits

Based on [laravel-notification-channels/discord](https://github.com/laravel-notification-channels/discord). Its licence notice is in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active.

<!-- kit:licence -->
Licence: [MIT](LICENSE).
<!-- /kit:licence -->

Community package, not affiliated with Laravel.
