# Discord threat model

This module sends notifications through the Discord Bot REST API (`https://discord.com/api/...`)
and performs a one-time Discord Gateway v10 `Hello -> Identify -> READY` handshake
(`wss://gateway.discord.gg/?v=10&encoding=json`) via the `discord:setup` console command using a
pure-stdlib, zero-logging RFC 6455 client (`WebSocketGatewayTransport`). Its primary secret is the
Discord bot token, sent in the `Authorization: Bot <token>` HTTP header and in the OP 2 Identify
WebSocket frame. Its untrusted inputs are HTTP and WebSocket replies from network peers,
user-supplied message content and snowflake identifiers, and environment configuration values.

## Trust boundaries

- **The bot token** comes from `DISCORD_BOT_TOKEN` (fallback `DISCORD_TOKEN`) or `NewBotToken`.
  Anyone holding the token can send messages and open DM channels as the bot.
- **The REST API endpoint** (`https://discord.com/api` by default) is a network peer reached over
  HTTPS (TLS 1.2+), or plain HTTP strictly on numeric loopback (`127.0.0.0/8` or `::1`, no IPv6
  zone) for local mock servers. Its responses (status codes, headers, JSON and non-JSON bodies)
  are untrusted bytes.
- **The WebSocket gateway endpoint** (`wss://gateway.discord.gg` by default) is a network peer
  reached over WSS (TLS 1.2+), or plain WS strictly on numeric loopback (`127.0.0.0/8` or `::1`,
  no IPv6 zone) for local mock servers. Discovered URLs returned by `GET /gateway` are untrusted
  peer output.
- **Application inputs** supply channel IDs, user IDs, OAuth client IDs, message body text, embeds,
  and components.
- **The environment** supplies `DISCORD_BOT_TOKEN`, `DISCORD_TOKEN`, `DISCORD_BASE_URI`,
  `DISCORD_GATEWAY_URL`, `DISCORD_TIMEOUT`, `DISCORD_CONNECT_TIMEOUT`, and ambient proxy variables.

## Assets

| Asset | Who may see it |
| --- | --- |
| Bot token | Only the validated Discord REST API endpoint over TLS (or numeric loopback `http://` without proxies), the validated Discord WebSocket gateway during `discord:setup` after OP 10 `Hello`, and a caller-supplied custom `http.Client` or `GatewayTransport`. Never logs, errors, `fmt` verbs (`%v`, `%+v`, `%#v`, `%s`), `slog`, JSON serialization, or `discordtest.Fake` records. |
| Channel IDs, user IDs, and message payloads | Discord and the application's notification pipeline (serialized as JSON when queued by Laravel for Go). |

## Controls

### Bot token handling and redaction

- `NewBotToken` validates length (`1..=256` bytes) and allowed characters (ASCII letters, digits,
  `.`, `_`, `-`, `:`, `=`; rejects whitespace, control characters, slashes, quotes, and `..`)
  without echoing rejected input.
- `BotToken` redacts itself across `String`, `GoString`, `Format`, `LogValue`, and `MarshalText`
  (`BotToken([redacted])`), refuses `MarshalJSON` and `UnmarshalJSON` with
  `ErrTokenNotSerializable`, and compares equal-length token bytes with
  `crypto/subtle.ConstantTimeCompare` (`Equal`).
- `laraveldiscord.Config` reads `DISCORD_BOT_TOKEN` and `DISCORD_TOKEN` via raw string env reads
  so parse errors never echo the token. `Config`, `Service`, `Client` (both pointer and value
  forms), `Endpoint`, `GatewayEndpoint`, `GatewayExchange`, and
  `discordtest.GatewayIdentifyRecord` redact tokens, custom URL paths, query strings, headers,
  and bodies across `String`, `GoString`, `Format`, and `LogValue`.
- `WebSocketGatewayTransport` performs zero logging of frame payloads or close reasons and wipes
  masked Identify buffers with `clear(...)` immediately after writing.
- Lower-level HTTP and network errors are mapped to fixed local diagnostics so raw peer text or
  URLs never surface in `CommunicationError`.
- `SanitizePeerMessage` preserves only an explicit case-insensitive allowlist of recognized
  harmless Discord REST descriptions (rejecting oversized text, control characters, `%`, URLs,
  `authorization`, three-segment token shapes, and token fragment overlap), returning
  `WithheldDescription` otherwise. `SanitizeTransportMessage` similarly preserves only fixed local
  diagnostics. `RedactToken` redacts exact/case-insensitive token occurrences and three-segment
  Discord token shapes (including adjacent sentence punctuation) and fails closed to `[redacted]`
  when percent-bearing input decodes to credential text.
- `SanitizeGatewayError` enforces `MaxGatewayFrameBytes` before JSON parsing, parses `"op"` with
  strict integer validation (rejecting JSON `null` and out-of-range values outside `0..=4999`),
  checks token overlap, and emits only the safe opcode or a fixed withheld message.
- `laraveldiscord.Service.IdentifyAt` / `IdentifyGateway` and `SetupCommand` sanitize errors
  returned by custom `Config.Sender` implementations fail-closed before returning or printing to
  the console.
### Snowflake, endpoint, and gateway handshake validation

- `ParseSnowflake` enforces `1..=20` ASCII decimal digits parsing to a non-zero `uint64` on
  construction and JSON/text unmarshaling. Every channel ID (`POST /channels/{id}/messages`), user
  ID (`POST /users/@me/channels`), DM channel response `id`, and `discord:setup` OAuth client ID
  is validated as a `Snowflake`.
- `ParseEndpoint`, `Endpoint.MatchesRequestURL`, and `ParseGatewayEndpoint` require ASCII
  hostnames (rejecting Unicode IDNA confusables), reject non-HTTPS / non-WSS schemes outside
  numeric loopback IPs (`127.0.0.0/8` or `::1` with no IPv6 zone and no IPv4-mapped IPv6
  literals; hostnames such as `localhost` are rejected on cleartext), userinfo, fragments, raw
  and percent-encoded `.`/`..` path segments before URL normalization, whitespace, and control
  characters.
  allowing only `channels/<snowflake>/messages`, `users/@me/channels`, and `gateway`.
- HTTP redirects are disabled (`CheckRedirect` returns `http.ErrUseLastResponse`) and `3xx`
  responses fail with `CommunicationError` so `Authorization: Bot <token>` is never forwarded to
  another host.
- Requests to `http://` numeric loopback endpoints use a transport with `Proxy: nil` so ambient
  `HTTP_PROXY` variables cannot intercept cleartext local mock servers.
- `GET /gateway` omits the `Authorization` header. `Endpoint.IsDefaultDiscordHost` normalizes a
  single trailing DNS root dot on `discord.com`, `*.discord.com`, `discordapp.com`, and
  `*.discordapp.com`, and `ParseDiscoveredGateway` restricts discovered gateways for those
  endpoints to `wss://` on `discord.gg` or `*.discord.gg`.
- `WebSocketGatewayTransport` binds caller context cancellation directly to the socket lifetime
  (`context.AfterFunc`), checks cancellation immediately before writing credentials, reads OP 10
  (`Hello`) and validates `d.heartbeat_interval` (`1..=600000` ms) before sending OP 2
  (`Identify`, with `intents: 0` and Gateway v10 properties), services OP 1 heartbeat requests
  and periodic heartbeat ticks (counting peer intermediate frames separately from local timer
  ticks), and `Client` requires OP 0 (`READY`), rejecting close codes such as `4004`, OP 9
  (`Invalid Session`), unexpected opcodes, and timeouts.
### Response and frame bounds

- `Client` reads HTTP bodies through `io.LimitReader(body, MaxResponseBytes+1)` and returns
  `ResponseError` wrapping `ErrResponseTooLarge` as soon as `MaxResponseBytes` (1 MiB) is
  exceeded. Both `DecodeResponse` and `DecodeHTTPError` enforce `MaxResponseBytes` before JSON
  parsing.
- `DecodeResponse` parses 2xx `"code"` fields from `json.RawMessage` using exact decimal integer
  arithmetic (no `float64` conversion) and rejects negative, fractional, non-numeric, or
  out-of-range values with `ErrInvalidResponse`.
- `WebSocketGatewayTransport` caps upgrade headers at `MaxHandshakeHeaderBytes` (8 KiB), enforces
  strict `HTTP/1.0` / `HTTP/1.1` 3-digit status lines, RFC 9110 header field-name tokens, and
  control-byte rejection across all header lines, rejects unsolicited
  `Sec-WebSocket-Protocol`/`Sec-WebSocket-Extensions`, duplicate `Sec-WebSocket-Accept`, RSV
  bits, masked server frames, and non-minimal 16-bit/64-bit frame lengths, caps frames and
  reassembled messages at `MaxGatewayFrameBytes` (64 KiB) and inbound peer control frames at 8,
  enforces TLS 1.2+, and honors context cancellation, deadlines, and connect/overall timeouts.
- `ParseRetryAfter` rejects NaN, infinity, negative numbers, and delays above 24 hours.

### Testing fake guard

- `Service.InstallFake` refuses unless `APP_ENV=testing`.
- `laraveldiscord.Package.Register` refuses to boot in `APP_ENV=production` without a usable bot
  token, with any custom `Config.Sender` whose `HasToken()` returns `false`, or with a
  `*discordtest.Fake` configured.
## Residual risks and application responsibilities

- **Markdown and mention injection:** Applications interpolating untrusted text into
  `Message.Body` should sanitize mentions or restrict mention permissions on the bot.
- **Secrets in payloads:** Message content, embeds, and components are delivered to Discord and
  stored in `discordtest.Fake`; applications should not place secrets inside notification text.
- **Custom transports:** Callers supplying a custom `*http.Client` or `GatewayTransport` receive
  the outbound `Authorization` header and OP 2 Identify JSON and must not log them.
