package discord_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
)

type messageFixtureFile struct {
	Cases []struct {
		ID  string `json:"id"`
		Out struct {
			Body       string          `json:"body"`
			Embed      json.RawMessage `json:"embed"`
			Components json.RawMessage `json:"components"`
			Payload    json.RawMessage `json:"payload"`
		} `json:"out"`
	} `json:"cases"`
}

func normalizeJSONRaw(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode JSON %s: %v", string(raw), err)
	}
	return normalizeJSONValue(t, v)
}

func normalizeJSONValue(t *testing.T, v any) any {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeJSONValue(t, val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = normalizeJSONValue(t, elem)
		}
		return out
	case json.Number:
		s := x.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := x.Int64(); err == nil {
				return i
			}
		}
		f, err := x.Float64()
		if err != nil {
			t.Fatalf("parse json.Number %q: %v", s, err)
		}
		return f
	default:
		return x
	}
}

func mustMarshalNormalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return normalizeJSONRaw(t, b)
}

func TestConformanceMessagesMatchPHP(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", "message.json"))
	if err != nil {
		t.Fatalf("read message.json: %v", err)
	}
	var file messageFixtureFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("unmarshal message.json: %v", err)
	}
	if len(file.Cases) != 12 {
		t.Fatalf("expected 12 message cases, got %d", len(file.Cases))
	}

	buildForCase := func(id string) discord.Message {
		switch id {
		case "message:create:default":
			return discord.NewMessage()
		case "message:create:args":
			return discord.Create("Hello, Discord!").
				Embed(map[string]any{
					"title": "Object Title",
					"url":   "https://discord.com",
				}).
				Components([]map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{
								"type":      2,
								"label":     "Test",
								"style":     1,
								"custom_id": "primary",
							},
						},
					},
				})
		case "message:body:plain":
			return discord.NewMessage().Body("Hello, Discord!")
		case "message:body:markdown-and-unicode":
			return discord.NewMessage().Body("Deployed **v1.0** — 日本語 🚀\nLine 2")
		case "message:body:overwrite":
			return discord.Create("first").Body("second")
		case "message:embed:single":
			return discord.Create("Alert").Embed(map[string]any{
				"title":       "Deployment Complete",
				"description": "Release `v1.0.0` is live.",
				"url":         "https://example.com/releases/v1.0.0",
				"color":       5814783,
				"fields": []map[string]any{
					{"name": "Environment", "value": "staging", "inline": true},
					{"name": "Commit", "value": "abc1234", "inline": true},
				},
			})
		case "message:embed:only-empty-body":
			return discord.NewMessage().Embed(map[string]any{"title": "Embed only"})
		case "message:embed:empty-omitted":
			return discord.Create("Plain").Embed(map[string]any{})
		case "message:embed:overwrite":
			return discord.Create("Updated").
				Embed(map[string]any{"title": "First"}).
				Embed(map[string]any{"title": "Second"})
		case "message:components:action-row-button":
			return discord.Create("Choose").Components([]map[string]any{
				{
					"type": 1,
					"components": []map[string]any{
						{
							"type":      2,
							"label":     "Test",
							"style":     1,
							"custom_id": "primary",
						},
					},
				},
			})
		case "message:components:empty-omitted":
			return discord.Create("Plain").Components([]map[string]any{})
		case "message:full:body-embed-components":
			return discord.NewMessage().
				Body("Hello, Discord!").
				Embed(map[string]any{
					"title": "Object Title",
					"url":   "https://discord.com",
				}).
				Components([]map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{
								"type":      2,
								"label":     "Test",
								"style":     1,
								"custom_id": "primary",
							},
						},
					},
				})
		default:
			t.Fatalf("unhandled fixture case %q", id)
			return discord.Message{}
		}
	}

	for _, tc := range file.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			msg := buildForCase(tc.ID)
			if err := msg.Validate(); err != nil {
				t.Fatalf("[%s] Validate failed: %v", tc.ID, err)
			}
			if msg.BodyText() != tc.Out.Body {
				t.Errorf("[%s] body = %q, want %q", tc.ID, msg.BodyText(), tc.Out.Body)
			}

			gotPayload := mustMarshalNormalize(t, msg.ToPayload())
			wantPayload := normalizeJSONRaw(t, tc.Out.Payload)
			if !reflect.DeepEqual(gotPayload, wantPayload) {
				t.Errorf("[%s] payload mismatch:\ngot:  %#v\nwant: %#v", tc.ID, gotPayload, wantPayload)
			}

			// Verify JSON round-trip with both encoding/json and encoding/json/v2.
			encodedV1, err := json.Marshal(msg)
			if err != nil {
				t.Fatalf("[%s] json v1 marshal: %v", tc.ID, err)
			}
			var decodedV1 discord.Message
			if err := json.Unmarshal(encodedV1, &decodedV1); err != nil {
				t.Fatalf("[%s] json v1 unmarshal: %v", tc.ID, err)
			}
			if !reflect.DeepEqual(mustMarshalNormalize(t, decodedV1.ToPayload()), wantPayload) {
				t.Errorf("[%s] json v1 round-trip changed payload", tc.ID)
			}

			encodedV2, err := jsonv2.Marshal(msg)
			if err != nil {
				t.Fatalf("[%s] json v2 marshal: %v", tc.ID, err)
			}
			var decodedV2 discord.Message
			if err := jsonv2.Unmarshal(encodedV2, &decodedV2); err != nil {
				t.Fatalf("[%s] json v2 unmarshal: %v", tc.ID, err)
			}
			if !reflect.DeepEqual(mustMarshalNormalize(t, decodedV2.ToPayload()), wantPayload) {
				t.Errorf("[%s] json v2 round-trip changed payload", tc.ID)
			}
		})
	}
}

func TestMessageImmutabilityAndValidation(t *testing.T) {
	embed := map[string]any{"title": "Original"}
	comp := map[string]any{"type": 1}

	base := discord.Create("hello").AddEmbed(embed).AddComponent(comp)
	embed["title"] = "MutatedOutside"
	comp["type"] = 99

	if got := base.EmbedList()[0]["title"]; got != "Original" {
		t.Fatalf("caller mutation leaked into Message embed: got %v", got)
	}
	if got := base.ComponentList()[0]["type"]; got != 1 {
		t.Fatalf("caller mutation leaked into Message component: got %v", got)
	}

	derived := base.AddEmbed(map[string]any{"title": "Second"})
	if len(base.EmbedList()) != 1 || len(derived.EmbedList()) != 2 {
		t.Fatalf("builder mutated base: base=%d derived=%d", len(base.EmbedList()), len(derived.EmbedList()))
	}

	badFloat := discord.Create("x").Embed(map[string]any{"val": math.NaN()})
	if err := badFloat.Validate(); !errors.Is(err, discord.ErrSerialization) {
		t.Errorf("NaN embed error = %v, want ErrSerialization", err)
	}

	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	badCycle := discord.Create("x").Embed(cyclic)
	if err := badCycle.Validate(); !errors.Is(err, discord.ErrSerialization) {
		t.Errorf("cyclic embed error = %v, want ErrSerialization", err)
	}
}

func TestSnowflakeValidation(t *testing.T) {
	valid := []string{"1", "0123456789", "123456789012345678", "18446744073709551615"}
	for _, raw := range valid {
		sf, err := discord.ParseSnowflake(raw)
		if err != nil {
			t.Errorf("ParseSnowflake(%q) unexpected error: %v", raw, err)
			continue
		}
		if sf.String() != raw {
			t.Errorf("Snowflake.String() = %q, want %q", sf.String(), raw)
		}
		b, err := json.Marshal(sf)
		if err != nil {
			t.Errorf("MarshalJSON(%q): %v", raw, err)
			continue
		}
		var out discord.Snowflake
		if err := json.Unmarshal(b, &out); err != nil || out != sf {
			t.Errorf("UnmarshalJSON(%s) = (%v, %v), want %v", string(b), out, err, sf)
		}
	}

	invalid := []string{
		"",
		"0",
		"00000",
		"-123",
		"+123",
		"123abc",
		"../users/@me",
		"123?foo=bar",
		"123#frag",
		"18446744073709551616",
		"123456789012345678901",
		" 12345 ",
	}
	for _, raw := range invalid {
		_, err := discord.ParseSnowflake(raw)
		if !errors.Is(err, discord.ErrInvalidSnowflake) {
			t.Errorf("ParseSnowflake(%q) = %v, want ErrInvalidSnowflake", raw, err)
		}
		if err != nil && len(raw) > 2 && strings.Contains(err.Error(), raw) {
			t.Errorf("ParseSnowflake(%q) echoed raw input in error %q", raw, err.Error())
		}
		var out discord.Snowflake
		if uerr := json.Unmarshal([]byte(fmt.Sprintf("%q", raw)), &out); !errors.Is(uerr, discord.ErrInvalidSnowflake) {
			t.Errorf("UnmarshalJSON(%q) = %v, want ErrInvalidSnowflake", raw, uerr)
		}
	}

	if _, err := discord.SnowflakeFromUint64(0); !errors.Is(err, discord.ErrInvalidSnowflake) {
		t.Errorf("SnowflakeFromUint64(0) = %v, want ErrInvalidSnowflake", err)
	}
	sf, err := discord.SnowflakeFromUint64(42)
	if err != nil || sf.Uint64() != 42 || sf.String() != "42" {
		t.Errorf("SnowflakeFromUint64(42) = (%v, %v)", sf, err)
	}
}

func TestBotTokenValidationAndRedaction(t *testing.T) {
	const rawTok = "SYNTHETIC-DISCORD-BOT-TOKEN"
	tok, err := discord.NewBotToken(rawTok)
	if err != nil {
		t.Fatalf("NewBotToken valid: %v", err)
	}
	if tok.IsZero() || tok.ExposeSecret() != rawTok {
		t.Fatalf("unexpected token state")
	}

	other, _ := discord.NewBotToken(rawTok)
	diff, _ := discord.NewBotToken("DIFFERENT-SYNTHETIC-TOKEN")
	if !tok.Equal(other) || tok.Equal(diff) {
		t.Fatalf("Equal failed")
	}

	// Ensure no formatting verb, slog, or text marshaler leaks the token.
	for _, formatted := range []string{
		tok.String(),
		tok.GoString(),
		fmt.Sprintf("%s", tok),
		fmt.Sprintf("%v", tok),
		fmt.Sprintf("%+v", tok),
		fmt.Sprintf("%#v", tok),
		fmt.Sprintf("%q", tok),
	} {
		if strings.Contains(formatted, rawTok) {
			t.Errorf("formatted token leaked secret: %q", formatted)
		}
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	logger.Info("check", "token", tok)
	if strings.Contains(logBuf.String(), rawTok) {
		t.Errorf("slog leaked secret: %q", logBuf.String())
	}

	textBytes, err := tok.MarshalText()
	if err != nil || strings.Contains(string(textBytes), rawTok) {
		t.Errorf("MarshalText leaked or failed: (%q, %v)", string(textBytes), err)
	}
	if _, err := json.Marshal(tok); !errors.Is(err, discord.ErrTokenNotSerializable) {
		t.Errorf("MarshalJSON error = %v, want ErrTokenNotSerializable", err)
	}
	var dst discord.BotToken
	if err := json.Unmarshal([]byte(`"abc"`), &dst); !errors.Is(err, discord.ErrTokenNotSerializable) {
		t.Errorf("UnmarshalJSON error = %v, want ErrTokenNotSerializable", err)
	}

	// Empty / whitespace -> ErrMissingToken
	for _, blank := range []string{"", "   ", "\t\n"} {
		if _, err := discord.NewBotToken(blank); !errors.Is(err, discord.ErrMissingToken) {
			t.Errorf("NewBotToken(%q) = %v, want ErrMissingToken", blank, err)
		}
	}

	// Malformed -> ErrInvalidToken without echoing input
	badTokens := []string{
		"bad\r\ntoken",
		"bad token",
		"bad/token",
		"bad..token",
		strings.Repeat("a", 257),
		"tok\"quote",
	}
	for _, bad := range badTokens {
		_, err := discord.NewBotToken(bad)
		if !errors.Is(err, discord.ErrInvalidToken) {
			t.Errorf("NewBotToken(%q) = %v, want ErrInvalidToken", bad, err)
		}
		if err != nil && strings.Contains(err.Error(), bad) {
			t.Errorf("NewBotToken echoed invalid secret in error")
		}
	}
}

func TestRedactTokenAndSanitizers(t *testing.T) {
	const synthShape = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GhIjKl.MnOpQrStUvWxYz0123456789"

	// Exact + sentence-adjacent punctuation + extra dot segments.
	if got := discord.RedactToken("failed: "+synthShape+".", ""); strings.Contains(got, "MTIzNDU2") || !strings.HasSuffix(got, ".") {
		t.Errorf("sentence-adjacent shape redaction got %q", got)
	}
	if got := discord.RedactToken("prefix."+synthShape+".suffix", ""); strings.Contains(got, "MTIzNDU2") {
		t.Errorf("multi-dot shape redaction got %q", got)
	}
	// Percent-encoded token fails closed.
	if got := discord.RedactToken("err %53YNTHETIC-TOKEN", "SYNTHETIC-TOKEN"); got != discord.Redacted {
		t.Errorf("percent-encoded redaction = %q, want %q", got, discord.Redacted)
	}

	// SanitizePeerMessage allowlist vs withhold.
	if got := discord.SanitizePeerMessage("Unknown Channel", "SYNTHETIC-TOKEN"); got != "Unknown Channel" {
		t.Errorf("allowed peer message got %q", got)
	}
	if got := discord.SanitizePeerMessage("You are being rate limited.", "SYNTHETIC-TOKEN"); got != "You are being rate limited." {
		t.Errorf("allowed rate limit message got %q", got)
	}
	for _, hostile := range []string{
		"Arbitrary reflection of SYNTHETIC-TOKEN",
		"Unknown Channel\nInjected",
		"Unknown%20Channel",
		"See https://evil.example",
		"Authorization failed",
		synthShape,
	} {
		if got := discord.SanitizePeerMessage(hostile, "SYNTHETIC-TOKEN"); got != discord.WithheldDescription {
			t.Errorf("hostile peer message %q got %q, want withheld", hostile, got)
		}
	}

	// SanitizeGatewayError
	if got := discord.SanitizeGatewayError(`{"op":4004,"d":"secret"}`, "secret"); got != "unexpected gateway opcode 4004" {
		t.Errorf("SanitizeGatewayError op 4004 = %q", got)
	}
	if got := discord.SanitizeGatewayError("not json secret", "secret"); got != "unexpected gateway response (details withheld)" {
		t.Errorf("SanitizeGatewayError non-json = %q", got)
	}
	oversized := strings.Repeat("a", discord.MaxGatewayFrameBytes+1)
	if got := discord.SanitizeGatewayError(oversized, ""); got != "unexpected gateway response (details withheld)" {
		t.Errorf("SanitizeGatewayError oversized = %q", got)
	}
}

func TestEndpointsAndGatewayDiscovery(t *testing.T) {
	def := discord.DefaultEndpoint()
	if def.BaseURI() != discord.DefaultBaseURI || !def.IsDefaultDiscordHost() || def.IsLoopbackHTTP() {
		t.Fatalf("unexpected default endpoint: %+v", def)
	}
	if def.SafeSummary() != "https://discord.com" || def.String() != "https://discord.com" {
		t.Fatalf("unexpected SafeSummary: %q", def.SafeSummary())
	}

	// Trailing root dot normalization for Discord REST domains.
	dotEp, err := discord.ParseEndpoint("https://discord.com./api")
	if err != nil || !dotEp.IsDefaultDiscordHost() {
		t.Fatalf("trailing dot discord.com. failed: (%v, %v)", dotEp, err)
	}

	// Loopback numeric IPs permitted over HTTP, localhost rejected.
	lo4, err := discord.ParseEndpoint("http://127.0.0.1:8080/api/")
	if err != nil || !lo4.IsLoopbackHTTP() || lo4.BaseURI() != "http://127.0.0.1:8080/api" {
		t.Fatalf("IPv4 loopback failed: (%v, %v)", lo4, err)
	}
	lo6, err := discord.ParseEndpoint("http://[::1]:8080/api")
	if err != nil || !lo6.IsLoopbackHTTP() || lo6.SafeSummary() != "http://[::1]:8080" {
		t.Fatalf("IPv6 loopback failed: (%v, %v)", lo6, err)
	}
	if !lo4.MatchesRequestURL("http://127.0.0.1:8080/api/channels/123456789012345678/messages") {
		t.Errorf("MatchesRequestURL rejected valid channel URL")
	}
	if !lo4.MatchesRequestURL("http://127.0.0.1:8080/api/users/@me/channels") {
		t.Errorf("MatchesRequestURL rejected valid DM URL")
	}
	if !lo4.MatchesRequestURL("http://127.0.0.1:8080/api/gateway") {
		t.Errorf("MatchesRequestURL rejected valid gateway URL")
	}
	if lo4.MatchesRequestURL("http://127.0.0.1:8080/api/channels/../users/@me/messages") {
		t.Errorf("MatchesRequestURL allowed dot segment")
	}
	if lo4.MatchesRequestURL("http://127.0.0.1:8080/api/channels/%2e%2e/messages") {
		t.Errorf("MatchesRequestURL allowed percent-encoded dot segment")
	}

	badEndpoints := []string{
		"",
		"http://localhost:8080/api",
		"http://discord.com/api",
		"ftp://discord.com/api",
		"https://user:pass@discord.com/api",
		"https://discord.com/api?foo=bar",
		"https://discord.com/api#frag",
		"https://discord.com/api/../other",
		"https://discord.com/api/%2e%2e/other",
		"http://[::1%25eth0]:8080/api",
		"https://discord.com/api\n",
	}
	for _, raw := range badEndpoints {
		_, err := discord.ParseEndpoint(raw)
		if !errors.Is(err, discord.ErrInvalidEndpoint) {
			t.Errorf("ParseEndpoint(%q) = %v, want ErrInvalidEndpoint", raw, err)
		}
		if err != nil && len(raw) > 4 && strings.Contains(err.Error(), raw) {
			t.Errorf("ParseEndpoint(%q) echoed raw URL in error %q", raw, err.Error())
		}
	}

	// Gateway discovery policy + V10ConnectURI path/query preservation.
	gw, err := discord.ParseDiscoveredGateway("wss://test-gateway.discord.gg/socket?compress=none&v=9&encoding=etf", dotEp)
	if err != nil {
		t.Fatalf("ParseDiscoveredGateway valid: %v", err)
	}
	if got := gw.V10ConnectURI(); got != "wss://test-gateway.discord.gg/socket?compress=none&v=10&encoding=json" {
		t.Errorf("V10ConnectURI = %q", got)
	}
	if gw.SafeSummary() != "wss://test-gateway.discord.gg" {
		t.Errorf("GatewayEndpoint.SafeSummary = %q", gw.SafeSummary())
	}
	if _, err := discord.ParseDiscoveredGateway("wss://evil.example/gateway", dotEp); !errors.Is(err, discord.ErrInvalidGatewayEndpoint) {
		t.Errorf("ParseDiscoveredGateway allowed non-discord.gg for discord.com.: %v", err)
	}
	if _, err := discord.ParseDiscoveredGateway("ws://localhost:9000", lo4); !errors.Is(err, discord.ErrInvalidGatewayEndpoint) {
		t.Errorf("ParseDiscoveredGateway allowed localhost ws: %v", err)
	}
	if _, err := discord.ParseDiscoveredGateway("wss://remote.example", lo4); !errors.Is(err, discord.ErrInvalidGatewayEndpoint) {
		t.Errorf("ParseDiscoveredGateway allowed non-loopback for loopback API: %v", err)
	}
	loGW, err := discord.ParseDiscoveredGateway("ws://127.0.0.1:9999/gw", lo4)
	if err != nil || !loGW.IsLoopbackWS() {
		t.Fatalf("ParseDiscoveredGateway loopback ws failed: (%v, %v)", loGW, err)
	}
	if got := discord.DefaultGatewayEndpoint().V10ConnectURI(); got != "wss://gateway.discord.gg/?v=10&encoding=json" {
		t.Errorf("default V10ConnectURI = %q", got)
	}

	clientID, _ := discord.ParseSnowflake("987654321098765432")
	wantOAuth := "https://discord.com/oauth2/authorize?client_id=987654321098765432&scope=bot&permissions=0"
	if got := discord.BuildOAuthAuthorizeURL(clientID); got != wantOAuth {
		t.Errorf("BuildOAuthAuthorizeURL = %q, want %q", got, wantOAuth)
	}
}

func TestErrorTypesAndPermanent(t *testing.T) {
	http404 := &discord.HTTPError{Status: 404, Message: "Unknown Channel"}
	if !errors.Is(http404, discord.ErrHTTP) || !http404.Permanent() {
		t.Errorf("HTTPError 404 flags wrong")
	}
	if http404.Error() != "Discord responded with an HTTP error: 404: Unknown Channel" {
		t.Errorf("HTTPError 404 string = %q", http404.Error())
	}

	http429 := &discord.HTTPError{Status: 429, Message: "You are being rate limited.", RetryAfter: 2 * time.Second, HasRetryAfter: true}
	if http429.Permanent() {
		t.Errorf("HTTPError 429 should be retryable (Permanent=false)")
	}
	http500 := &discord.HTTPError{Status: 500}
	if http500.Permanent() || http500.Error() != "Discord responded with an HTTP error: 500" {
		t.Errorf("HTTPError 500 wrong: %q permanent=%v", http500.Error(), http500.Permanent())
	}

	apiErr := &discord.APIError{Code: 10003, Message: "Unknown channel"}
	if !errors.Is(apiErr, discord.ErrAPI) || !apiErr.Permanent() {
		t.Errorf("APIError flags wrong")
	}
	if apiErr.Error() != "Discord responded with an API error: 10003: Unknown channel" {
		t.Errorf("APIError string = %q", apiErr.Error())
	}
}
