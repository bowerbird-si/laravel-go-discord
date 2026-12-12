# Setup command

Use the `discord:setup` console command to print a snowflake-validated OAuth2 bot invite link and run the one-time Discord Gateway v10 `Hello -> Identify -> READY` handshake.

## Why gateway identify exists

Discord requires new bot accounts to connect to the WebSocket gateway and complete an Identify handshake at least once before REST API calls succeed. `laraveldiscord.New()` registers `discord:setup` automatically, matching `php artisan discord:setup` in `laravel-notification-channels/discord` 1.8.0.

Unlike ports that rely on an optional third-party WebSocket dependency, `laravel-go-discord` ships a built-in, zero-logging RFC 6455 client (`discord.WebSocketGatewayTransport`) using only the Go standard library. No extra dependencies or build tags are needed.

## Running `discord:setup`

Set `DISCORD_BOT_TOKEN` and invoke the command through your application binary:

```shellscript
DISCORD_BOT_TOKEN="your-bot-token" go run . discord:setup
```

The command walks through four steps:

1. **Token check:** if no bot token is configured (and no testing fake is installed), it prints setup guidance to stderr and exits with status `1`.
2. **Server invite prompt:** asks `Is the bot already added to your server?` (default no). If you answer no, it asks `What is your Discord app client ID?`, validates the answer as a Discord `Snowflake`, prints `https://discord.com/oauth2/authorize?client_id=<id>&scope=bot&permissions=0`, and asks `Continue?` (default yes). Answering no exits with status `1`.
3. **Gateway discovery:** requests `GET {DISCORD_BASE_URI}/gateway` without sending the `Authorization` header. If discovery fails or omits `"url"`, it logs a warning and falls back to `DISCORD_GATEWAY_URL` (`wss://gateway.discord.gg`).
4. **Gateway v10 Identify handshake:** connects over TLS 1.2+ to `<gateway>?v=10&encoding=json`, reads OP 10 (`Hello`) and validates `d.heartbeat_interval` (`1..=600000` ms) before sending any credentials, sends a masked OP 2 (`Identify`) frame with `"intents": 0` and `"properties": {"os": ..., "browser": "laravel-go-discord", "device": "laravel-go-discord"}`, services OP 1 heartbeat requests and periodic heartbeat ticks, and requires OP 0 (`READY`). Authentication close codes (such as `4004`), OP 9 (`Invalid Session`), unexpected opcodes, or timeouts exit with status `1`.

## Programmatic gateway identify

You can run the same discovery and handshake from application code via `Service.IdentifyGateway` or `Client.IdentifyGateway`:

```go
svc := laraveldiscord.From(ctx)
res, err := svc.IdentifyGateway(ctx, discord.DefaultGatewayIdentifyProperties())
if err != nil {
	return err
}
slog.InfoContext(ctx, "Discord bot identified", "gateway", res.Endpoint.SafeSummary())
```

## Security checks during setup

- `WebSocketGatewayTransport` emits zero log records for inbound or outbound frames and wipes masked Identify byte slices with `clear(...)` immediately after writing.
- Application client IDs entered at the prompt are validated with `discord.ParseSnowflake`, preventing query-parameter injection in the OAuth2 invite URL.
- When `DISCORD_BASE_URI` targets `discord.com` or `discordapp.com` (including a single trailing DNS root dot), discovered gateway URLs must use `wss://` on `discord.gg` or `*.discord.gg`.
- Gateway upgrade responses reject 3xx redirects, unsolicited `Sec-WebSocket-Protocol` or `Sec-WebSocket-Extensions` headers, duplicate `Sec-WebSocket-Accept` headers, malformed header lines, and headers exceeding 8 KiB.
- Frame decoding rejects RSV bits, masked server frames, non-minimal 16-bit/64-bit length encodings, and frames or reassembled messages exceeding 64 KiB. Close frames report only the numeric 2-byte close code, never peer close reason text.
