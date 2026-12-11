package discord

import (
	"bytes"
	"strings"
	"testing"
)

// FuzzParseIdentifiersAndEndpoints fuzzes Snowflake, BotToken, Endpoint,
// GatewayEndpoint, and ParseDiscoveredGateway to verify no panics and no
// secret/URL echoing in returned errors.
func FuzzParseIdentifiersAndEndpoints(f *testing.F) {
	f.Add("123456789012345678", "SYNTHETIC-DISCORD-BOT-TOKEN", "https://discord.com/api", "wss://gateway.discord.gg")
	f.Add("../users/@me", "bad\r\ntoken", "http://localhost/api", "ws://localhost:9000")
	f.Add("0123456789", "tok..en", "https://discord.com./api/%2e%2e", "wss://evil.example/gw?v=9")
	f.Add("18446744073709551616", "", "http://127.0.0.1:8080/api", "ws://127.0.0.1:8080/socket?compress=none")

	f.Fuzz(func(t *testing.T, sfRaw, tokRaw, epRaw, gwRaw string) {
		_, sfErr := ParseSnowflake(sfRaw)
		if sfErr != nil && len(sfRaw) >= 12 && strings.Contains(sfErr.Error(), sfRaw) {
			t.Fatalf("ParseSnowflake echoed raw input")
		}

		tok, tokErr := NewBotToken(tokRaw)
		if tokErr != nil && len(tokRaw) >= 12 && strings.Contains(tokErr.Error(), tokRaw) {
			t.Fatalf("NewBotToken echoed raw token")
		}
		if tokErr == nil && tok.String() != redactedTokenStr {
			t.Fatalf("BotToken.String returned unexpected value %q", tok.String())
		}

		ep, epErr := ParseEndpoint(epRaw)
		if epErr != nil && len(epRaw) >= 12 && strings.Contains(epErr.Error(), epRaw) {
			t.Fatalf("ParseEndpoint echoed raw URL")
		}
		if epErr == nil {
			_ = ep.MatchesRequestURL(ep.BaseURI() + "/channels/123456789012345678/messages")
			_, _ = ParseDiscoveredGateway(gwRaw, ep)
		}

		gw, gwErr := ParseGatewayEndpoint(gwRaw)
		if gwErr != nil && len(gwRaw) >= 12 && strings.Contains(gwErr.Error(), gwRaw) {
			t.Fatalf("ParseGatewayEndpoint echoed raw URL")
		}
		if gwErr == nil {
			_ = gw.V10ConnectURI()
		}
	})
}

// FuzzDecodeAndRedaction fuzzes HTTP/API response decoding, exact decimal
// "code" parsing, gateway frame decoding, and fail-closed redaction to ensure
// neither panics nor bot token leaks can occur on hostile peer bytes.
func FuzzDecodeAndRedaction(f *testing.F) {
	const fixedToken = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GhIjKl.MnOpQrStUvWxYz0123456789"
	f.Add(200, []byte(`{"id":"1","code":10003,"message":"Unknown channel"}`), fixedToken)
	f.Add(200, []byte(`{"code":1e-400,"message":"`+fixedToken+`"}`), fixedToken)
	f.Add(200, []byte(`{"code":"9223372036854775807"}`), fixedToken)
	f.Add(404, []byte(`{"message":"Unknown Channel"}`), fixedToken)
	f.Add(429, []byte(`{"message":"You are being rate limited.","retry_after":1.5}`), fixedToken)
	f.Add(500, []byte(`raw %4dTIz error `+fixedToken), fixedToken)

	f.Fuzz(func(t *testing.T, status int, body []byte, token string) {
		if len(body) > MaxResponseBytes+64 {
			body = body[:MaxResponseBytes+64]
		}
		if len(token) > 128 {
			token = token[:128]
		}
		// Use a realistic non-trivial secret for leak assertions.
		secret := fixedToken
		if len(token) >= 16 && validateToken(token) == nil {
			secret = token
		}

		_, err := DecodeResponse(status, nil, body, secret)
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Fatalf("DecodeResponse leaked secret token in error %q", err.Error())
		}
		httpErr := DecodeHTTPError(status, nil, body, secret)
		if strings.Contains(httpErr.Error(), secret) {
			t.Fatalf("DecodeHTTPError leaked secret token in error %q", httpErr.Error())
		}
		redacted := RedactToken(string(body), secret)
		if strings.Contains(strings.ToLower(redacted), strings.ToLower(secret)) {
			t.Fatalf("RedactToken failed to redact token")
		}
		sanitized := SanitizePeerMessage(string(body), secret)
		if strings.Contains(strings.ToLower(sanitized), strings.ToLower(secret)) {
			t.Fatalf("SanitizePeerMessage leaked token")
		}
		gwSan := SanitizeGatewayError(string(body), secret)
		if strings.Contains(strings.ToLower(gwSan), strings.ToLower(secret)) {
			t.Fatalf("SanitizeGatewayError leaked token")
		}

		tok, tokErr := NewBotToken(secret)
		if tokErr == nil {
			if _, helloErr := ParseGatewayHello(string(body), tok); helloErr != nil && strings.Contains(helloErr.Error(), secret) {
				t.Fatalf("ParseGatewayHello leaked token")
			}
			if readyErr := ParseGatewayReady(string(body), tok); readyErr != nil && strings.Contains(readyErr.Error(), secret) {
				t.Fatalf("ParseGatewayReady leaked token")
			}
		}
	})
}

// FuzzWebSocketUpgradeParser fuzzes the pure-stdlib RFC 6455 HTTP/1.1 upgrade
// response parser against arbitrary untrusted server bytes.
func FuzzWebSocketUpgradeParser(f *testing.F) {
	f.Add([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 302 Found\r\nLocation: https://evil.example\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Extensions: permessage-deflate\r\n\r\n"))
	f.Add([]byte("garbage\r\n\r\n"))

	f.Fuzz(func(_ *testing.T, raw []byte) {
		if len(raw) > MaxHandshakeHeaderBytes+64 {
			raw = raw[:MaxHandshakeHeaderBytes+64]
		}
		_ = validateHTTPUpgradeResponse(raw, "dGhlIHNhbXBsZSBub25jZQ==")
	})
}

// FuzzWebSocketFrameDecoder fuzzes the pure-stdlib RFC 6455 frame reader and
// text message reassembler against arbitrary untrusted server frame bytes.
func FuzzWebSocketFrameDecoder(f *testing.F) {
	f.Add([]byte{0x81, 0x05, 'h', 'e', 'l', 'l', 'o'})
	f.Add([]byte{0x81, 126, 0x00, 0x05, 'h', 'e', 'l', 'l', 'o'})
	f.Add([]byte{0x88, 0x02, 0x0F, 0xA4})
	f.Add([]byte{0x89, 0x02, 'h', 'i', 0x81, 0x02, '{', '}'})
	f.Add([]byte{0x01, 0x01, '{', 0x80, 0x01, '}'})

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > MaxGatewayFrameBytes+64 {
			raw = raw[:MaxGatewayFrameBytes+64]
		}
		text, err := readNextTextFrame(bytes.NewReader(raw), nil, nil)
		if err == nil && len(text) > MaxGatewayFrameBytes {
			t.Fatalf("readNextTextFrame returned %d bytes (> MaxGatewayFrameBytes)", len(text))
		}
	})
}
