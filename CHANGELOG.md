# Changelog

All notable changes to this package. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the package standards'
versioning rules: while the version is `0.x`, a minor release may break, a patch never does.

## [Unreleased]

## [0.2.0] - 2026-12-17

Requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Migration from 0.1

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-discord v0.1.0
    go.laravel.com v0.3.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.4.0 github.com/bowerbird-si/laravel-go-discord@v0.2.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-discord v0.2.0
    go.laravel.com v0.4.0
)
```

No package API changes are needed.

## [0.1.0] - 2026-12-12

Requires Go 1.27; `laraveldiscord` requires `go.laravel.com` v0.3.0.

### Added

- Standard-library-only root package `discord`: immutable `Message` builder (`content`, `embeds`, `components`) with lossless `encoding/json` and `encoding/json/v2` serialization, validated `Snowflake` identifiers, `BotToken` secret wrapper with constant-time equality and fail-closed redaction, ASCII-only `Endpoint` and `GatewayEndpoint` validation, hardened REST API `Client` (`Send`, `SendRaw`, `GetPrivateChannel`, `GetGateway`, `GetGatewayOrDefault`, `IdentifyGateway`, `IdentifyAt`) with exact decimal 2xx `"code"` parsing, and a pure-stdlib zero-logging RFC 6455 Discord Gateway v10 transport (`WebSocketGatewayTransport`).
- Laravel for Go v0.3.0 adapter package `laraveldiscord`: `Package` (`laraveldiscord.New()`), `Config` (`DISCORD_BOT_TOKEN`, `DISCORD_TOKEN`, `DISCORD_BASE_URI`, `DISCORD_GATEWAY_URL`, `DISCORD_TIMEOUT`, `DISCORD_CONNECT_TIMEOUT`) with production boot guards, `"discord"` notification `Channel` with comparable JSON-serializable `Route` (`ChannelRoute`, `DirectMessageRoute`), `Service`, and the `discord:setup` console command (`SetupCommand`).
- Framework-free testing fake package `discordtest`: concurrency-safe `Fake` implementing `discord.Sender` with defensive deep cloning, scripted HTTP/rate-limit/API/gateway failures, and `testing.TB` assertions.
- PHP 8.5 conformance test suite verified against 38 shared fixtures from `laravel-notification-channels/discord` 1.8.0 (`full` parity: 14 covered, 3 diverged, 0 planned), threat model (`design/threat-model.md`), 6 fuzz targets, and user documentation (`docs/`).
