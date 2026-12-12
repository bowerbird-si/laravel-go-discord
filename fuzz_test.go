package discord

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/http"
	"strings"
	"testing"
	"time"
)

// FuzzParseIdentifiersAndEndpoints fuzzes Snowflake, BotToken, Endpoint,
// GatewayEndpoint, and ParseDiscoveredGateway to verify trust decisions,
// absence of panics, and no secret/URL echoing in returned errors.
func FuzzParseIdentifiersAndEndpoints(f *testing.F) {
	f.Add("123456789012345678", "SYNTHETIC-DISCORD-BOT-TOKEN", "https://discord.com/api", "wss://gateway.discord.gg")
	f.Add("../users/@me", "bad\r\ntoken", "http://localhost/api", "ws://localhost:9000")
	f.Add("0123456789", "tok..en", "https://discord.com./api/%2e%2e", "wss://evil.example/gw?v=9")
	f.Add("18446744073709551616", "", "http://127.0.0.1:8080/api", "ws://127.0.0.1:8080/socket?compress=none")
	f.Add("1", "4004", "https://discord\u3002com/api", "ws://[::ffff:127.0.0.1]:8080")

	f.Fuzz(func(t *testing.T, sfRaw, tokRaw, epRaw, gwRaw string) {
		sf, sfErr := ParseSnowflake(sfRaw)
		if sfErr != nil && len(sfRaw) >= 12 && strings.Contains(sfErr.Error(), sfRaw) {
			t.Fatalf("ParseSnowflake echoed raw input")
		}
		if sfErr == nil && (sf.IsZero() || sf.Uint64() == 0 || len(sf.String()) > maxSnowflakeLen) {
			t.Fatalf("ParseSnowflake accepted invalid snowflake %q", sf.String())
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
			if !isValidASCIIHostname(ep.host) {
				t.Fatalf("ParseEndpoint accepted non-ASCII/invalid host %q", ep.host)
			}
			if ep.scheme == "http" && !ep.IsLoopbackHTTP() {
				t.Fatalf("ParseEndpoint accepted non-loopback http %q", ep.SafeSummary())
			}
			if ep.MatchesRequestURL(ep.BaseURI() + "/channels/../messages") {
				t.Fatalf("MatchesRequestURL accepted dot segment")
			}
			if !ep.MatchesRequestURL(ep.BaseURI() + "/channels/123456789012345678/messages") {
				t.Fatalf("MatchesRequestURL rejected canonical channel URL for %q", ep.SafeSummary())
			}
			disc, discErr := ParseDiscoveredGateway(gwRaw, ep)
			if discErr == nil {
				if ep.IsDefaultDiscordHost() && (disc.scheme != "wss" || !isDiscordGGDomain(disc.host)) {
					t.Fatalf("ParseDiscoveredGateway allowed %q for Discord REST host %q", disc.SafeSummary(), ep.SafeSummary())
				}
				if ep.IsLoopbackHTTP() && !isNumericLoopbackHost(disc.host) {
					t.Fatalf("ParseDiscoveredGateway allowed non-loopback %q for loopback API", disc.SafeSummary())
				}
			}
		}

		gw, gwErr := ParseGatewayEndpoint(gwRaw)
		if gwErr != nil && len(gwRaw) >= 12 && strings.Contains(gwErr.Error(), gwRaw) {
			t.Fatalf("ParseGatewayEndpoint echoed raw URL")
		}
		if gwErr == nil {
			if !isValidASCIIHostname(gw.host) {
				t.Fatalf("ParseGatewayEndpoint accepted invalid host %q", gw.host)
			}
			v10 := gw.V10ConnectURI()
			if !strings.Contains(v10, "v=10") || !strings.Contains(v10, "encoding=json") {
				t.Fatalf("V10ConnectURI missing v=10&encoding=json: %q", v10)
			}
		}
	})
}

// FuzzDecodeAndRedaction fuzzes HTTP/API response decoding, exact decimal
// "code" parsing, Retry-After header/body parsing, gateway frame decoding, and
// fail-closed redaction to ensure neither panics nor bot token leaks can occur.
func FuzzDecodeAndRedaction(f *testing.F) {
	const fixedToken = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GhIjKl.MnOpQrStUvWxYz0123456789"
	f.Add(200, []byte(`{"id":"1","code":10003,"message":"Unknown channel"}`), fixedToken, "1.5")
	f.Add(200, []byte(`{"code":1e-400,"message":"`+fixedToken+`"}`), fixedToken, "-5")
	f.Add(200, []byte(`{"code":"9223372036854775807"}`), fixedToken, "NaN")
	f.Add(404, []byte(`{"message":"Unknown Channel"}`), fixedToken, "999999")
	f.Add(429, []byte(`{"message":"You are being rate limited.","retry_after":1.5}`), fixedToken, "2")
	f.Add(500, []byte(`raw %4dTIz error `+fixedToken), fixedToken, "Inf")
	f.Add(200, []byte(`{"op":null}`), "4004", "0")

	f.Fuzz(func(t *testing.T, status int, body []byte, token, retryHeader string) {
		if len(body) > MaxResponseBytes+64 {
			body = body[:MaxResponseBytes+64]
		}
		if len(token) > 128 {
			token = token[:128]
		}
		if len(retryHeader) > 128 {
			retryHeader = retryHeader[:128]
		}
		secret := fixedToken
		if len(token) >= 16 && validateToken(token) == nil {
			secret = token
		}

		hdr := http.Header{}
		if retryHeader != "" {
			hdr.Set("Retry-After", retryHeader)
		}

		if d, ok := ParseRetryAfter(hdr, nil); ok {
			if d < 0 || d > time.Duration(maxParsedRetryAfterSecs)*time.Second {
				t.Fatalf("ParseRetryAfter returned out-of-bounds duration %v", d)
			}
		}

		_, err := DecodeResponse(status, hdr, body, secret)
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Fatalf("DecodeResponse leaked secret token in error %q", err.Error())
		}
		httpErr := DecodeHTTPError(status, hdr, body, secret)
		if strings.Contains(httpErr.Error(), secret) {
			t.Fatalf("DecodeHTTPError leaked secret token in error %q", httpErr.Error())
		}
		if httpErr.HasRetryAfter && (httpErr.RetryAfter < 0 || httpErr.RetryAfter > time.Duration(maxParsedRetryAfterSecs)*time.Second) {
			t.Fatalf("DecodeHTTPError returned out-of-bounds RetryAfter %v", httpErr.RetryAfter)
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
// response parser against arbitrary untrusted server bytes and asserts trust invariants.
func FuzzWebSocketUpgradeParser(f *testing.F) {
	const testKey = "dGhlIHNhbXBsZSBub25jZQ=="
	const goodResp = "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n"

	f.Add([]byte(goodResp))
	f.Add([]byte("HTTP/1.1 302 Found\r\nLocation: https://evil.example\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Extensions: permessage-deflate\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n"))
	f.Add([]byte("HTTP/1.1 +101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n"))
	f.Add([]byte("garbage\r\n\r\n"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > MaxHandshakeHeaderBytes+64 {
			raw = raw[:MaxHandshakeHeaderBytes+64]
		}
		err := validateHTTPUpgradeResponse(raw, testKey)
		if string(raw) == goodResp && err != nil {
			t.Fatalf("validateHTTPUpgradeResponse rejected valid RFC 6455 seed: %v", err)
		}
		if err == nil {
			s := string(raw)
			if !strings.HasPrefix(s, "HTTP/1.1 101 ") && !strings.HasPrefix(s, "HTTP/1.0 101 ") {
				t.Fatalf("validateHTTPUpgradeResponse accepted non-101/invalid status line: %q", s)
			}
			trimmed := strings.TrimSuffix(s, "\r\n\r\n")
			for _, line := range strings.Split(trimmed, "\r\n")[1:] {
				name, _, _ := strings.Cut(line, ":")
				lowerName := asciiLower(name)
				if lowerName == "sec-websocket-extensions" || lowerName == "sec-websocket-protocol" {
					t.Fatalf("validateHTTPUpgradeResponse accepted unsolicited %q header", name)
				}
			}
		}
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

// FuzzMessageUnmarshalJSON fuzzes JSON and JSON v2 decoding of queued Message
// payloads against untrusted bytes.
func FuzzMessageUnmarshalJSON(f *testing.F) {
	f.Add([]byte(`{"body":"Hello","embeds":[{"title":"T","nonce":9007199254740993}],"components":[{"type":1}]}`))
	f.Add([]byte(`{"body":""}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"body":"x"} trailing`))
	f.Add([]byte(`not json`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > MaxResponseBytes {
			raw = raw[:MaxResponseBytes]
		}
		var m1 Message
		if err := json.Unmarshal(raw, &m1); err == nil {
			_ = m1.ToPayload()
			if err := m1.Validate(); err != nil {
				t.Fatalf("decoded Message failed Validate: %v", err)
			}
		}
		var m2 Message
		if err := jsonv2.Unmarshal(raw, &m2); err == nil {
			_ = m2.ToPayload()
		}
	})
}
