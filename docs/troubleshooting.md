# Troubleshooting

Common Discord errors, sentinel matches with `errors.Is`, Gateway v10 setup failures, production startup guards, and 32-bit `GOARCH=386` builds.

## Sentinel and typed errors

Match sentinel errors with `errors.Is` and typed errors with `errors.As`:

| Sentinel / Type | Cause | Fix |
| --- | --- | --- |
| `discord.ErrMissingToken` | No bot token was configured on `*discord.Client` or in `DISCORD_BOT_TOKEN` / `DISCORD_TOKEN`. | Set `DISCORD_BOT_TOKEN`, call `cfg.SetToken(...)`, or install `laraveldiscord.Fake(client)` in tests. |
| `discord.ErrInvalidToken` | Token exceeds 256 bytes, contains `..`, whitespace, control characters, or disallowed characters. | Copy the raw Bot token from the Discord Developer Portal without surrounding quotes or whitespace. |
| `discord.ErrTokenNotSerializable` | Attempted to marshal or unmarshal a `discord.BotToken` as JSON. | Keep credentials out of queued payloads and JSON structs. |
| `discord.ErrInvalidSnowflake` | Channel ID, user ID, or OAuth client ID is empty, zero, > 20 digits, overflows `uint64`, or contains non-digits. | Pass a valid numeric Discord snowflake string such as `"123456789012345678"`. |
| `discord.ErrInvalidEndpoint` / `*discord.EndpointError` | `DISCORD_BASE_URI` uses non-loopback `http://` (including `http://localhost`), userinfo, query/fragment, or `.`/`..` path segments. | Use `https://...`, or `http://127.0.0.1:<port>/api` / `http://[::1]:<port>/api` for local tests. |
| `discord.ErrInvalidGatewayEndpoint` / `*discord.EndpointError` | `DISCORD_GATEWAY_URL` or discovered `GET /gateway` URL uses non-loopback `ws://`, disallowed query chars, or a non-`discord.gg` host for `discord.com`. | Point `DISCORD_GATEWAY_URL` at `wss://gateway.discord.gg` or a local loopback mock `ws://127.0.0.1:<port>`. |
| `discord.ErrHTTP` / `*discord.HTTPError` | Discord returned a 4xx or 5xx HTTP status. | Inspect `httpErr.Status`, `httpErr.Message`, `httpErr.APICode`, and `httpErr.RetryAfter`. Non-retryable 4xx errors report `Permanent() == true`. |
| `discord.ErrAPI` / `*discord.APIError` | Discord returned a 2xx JSON body with a positive `"code"`. | Inspect `apiErr.Code` and `apiErr.Message` (for example `10003` Unknown channel). |
| `discord.ErrCommunication` / `*discord.CommunicationError` | Network failure, TLS failure, timeout, HTTP 3xx redirect, or WebSocket upgrade/framing protocol violation. | Verify connectivity, `DISCORD_TIMEOUT` / `DISCORD_CONNECT_TIMEOUT`, and ensure endpoints do not redirect. |
| `discord.ErrResponseTooLarge` / `discord.ErrInvalidResponse` | HTTP body exceeded 1 MiB (`MaxResponseBytes`), was not a JSON object, or had a malformed/negative/fractional 2xx `"code"`. | Verify `DISCORD_BASE_URI` points at a Discord Bot API server. |
| `discord.ErrGateway` / `*discord.GatewayError` | Discord gateway rejected identification (close code `4004`, OP 9 Invalid Session, non-Hello initial frame, or non-READY dispatch). | Check `gwErr.CloseCode` (`4004` means invalid or revoked bot token) and re-run `discord:setup`. |
| `discord.ErrSerialization` | `Message` embed or component contains `NaN`, `Inf`, cyclic maps/slices, or an unmarshalable type. | Remove non-finite floats and cyclic references before sending or queueing. |

## `discord:setup` exits with code `4004`

Close code `4004` (`Authentication failed`) means Discord rejected the bot token during OP 2 Identify. Regenerate or re-copy the Bot token from the Discord Developer Portal (not the OAuth2 client secret or public key) and set `DISCORD_BOT_TOKEN`.

## Error message says `error description withheld`

`SanitizePeerMessage` preserves only an explicit allowlist of harmless Discord REST descriptions so a hostile peer cannot exfiltrate tokens through error messages. Check `httpErr.Status` and `httpErr.APICode` (or `apiErr.Code`) for programmatic handling.

## Application refuses to boot in production

In `APP_ENV=production`, `laraveldiscord.Package.Register` fails startup if:

- neither `DISCORD_BOT_TOKEN` nor `DISCORD_TOKEN` is set (and no tokenized custom `Config.Sender` is supplied);
- `Config.Sender` is a `*discordtest.Fake`.

Set `DISCORD_BOT_TOKEN` in production and keep `discordtest.Fake` strictly in tests.

## Building on 32-bit `GOARCH=386`

The root `discord` package and `discordtest` import only the Go standard library and build cleanly on `GOARCH=386`. `laraveldiscord` imports `go.laravel.com` v0.3.0, whose `pagination` package overflows 32-bit `int`; test core packages with `GOARCH=386 go test . ./discordtest`.
