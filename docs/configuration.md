# Configuration

Configure bot tokens, custom REST and gateway endpoints, HTTP timeouts, and queue placement via environment variables or Go code callbacks.

## Environment variables

`laraveldiscord.New()` reads `DISCORD_*` variables from `app.Env()` using raw lookups so typed environment parsers never echo the bot token:

| Variable | Description | Default |
| --- | --- | --- |
| `DISCORD_BOT_TOKEN` | Discord Bot API token sent in `Authorization: Bot <token>` and Gateway v10 Identify. | none |
| `DISCORD_TOKEN` | Fallback bot token used when `DISCORD_BOT_TOKEN` is unset or blank. | none |
| `DISCORD_BASE_URI` | Discord REST API base URI (`https://`, or `http://` strictly on numeric loopback IP `127.0.0.0/8` or `::1`). | `https://discord.com/api` |
| `DISCORD_GATEWAY_URL` | Fallback Discord WebSocket gateway URI (`wss://`, or `ws://` strictly on numeric loopback IP). | `wss://gateway.discord.gg` |
| `DISCORD_TIMEOUT` | Per-request REST and gateway handshake timeout. Accepts Go durations (`30s`) or positive integer seconds (`30`). | `30s` |
| `DISCORD_CONNECT_TIMEOUT` | TCP and TLS connect timeout. Accepts Go durations (`10s`) or positive integer seconds (`10`). | `10s` |

## Code configuration

Pass one or more callbacks to `laraveldiscord.New(...)` to override values after environment loading:

```go
laraveldiscord.New(func(cfg *laraveldiscord.Config) {
	cfg.Timeout = 15 * time.Second
	cfg.ConnectTimeout = 5 * time.Second
	cfg.QueueConnection = "redis"
	cfg.Queue = "notifications"
})
```

To assign a token from code, prefer `cfg.SetToken(raw)` so validation errors are recorded cleanly without echoing the token value.

## Production startup checks

In `APP_ENV=production`, `Package.Register` fails application startup if:

- neither `DISCORD_BOT_TOKEN` nor `DISCORD_TOKEN` is configured (and no custom `Config.Sender` with a token is supplied);
- `Config.Sender` is a `*discordtest.Fake` or a tokenless `*discord.Client`;
- any `DISCORD_*` setting is malformed (invalid token characters, unsafe endpoint scheme, or non-positive timeout).

Outside `APP_ENV=production` (for example `local` or `testing`), booting without a token succeeds so tests can install `laraveldiscord.Fake(client)` without credentials; calling an authenticated send method without installing a fake returns `discord.ErrMissingToken`.

## Standalone client options

When using the root `discord` package without Laravel for Go, pass functional options to `discord.NewClient` or `discord.NewClientWithToken`:

```go
ep, err := discord.ParseEndpoint("https://discord.com/api")
if err != nil {
	return err
}
client, err := discord.NewClient(token,
	discord.WithEndpoint(ep),
	discord.WithTimeout(15*time.Second),
	discord.WithConnectTimeout(5*time.Second),
)
```

Available options:

- `discord.WithEndpoint(Endpoint)`
- `discord.WithDefaultGateway(GatewayEndpoint)`
- `discord.WithTimeout(time.Duration)`
- `discord.WithConnectTimeout(time.Duration)`
- `discord.WithHTTPClient(*http.Client)` (shallow-copied with redirects forced off)
- `discord.WithGatewayTransport(GatewayTransport)`
