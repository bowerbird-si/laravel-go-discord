package discord_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/discordtest"
)

// TestGateRegressionClientValueFormattingRedactsToken verifies both *Client and
// dereferenced Client values redact the bot token across all fmt verbs and slog.
func TestGateRegressionClientValueFormattingRedactsToken(t *testing.T) {
	const canary = "CANARY-BOT-TOKEN-9988776655"
	client, err := discord.NewClient(canary)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	var nilClient *discord.Client
	val := *client
	for _, out := range []string{
		fmt.Sprintf("%v", client),
		fmt.Sprintf("%+v", client),
		fmt.Sprintf("%#v", client),
		fmt.Sprintf("%s", client),
		fmt.Sprintf("%v", val),
		fmt.Sprintf("%+v", val),
		fmt.Sprintf("%#v", val),
		client.String(),
		client.GoString(),
		nilClient.String(),
		nilClient.GoString(),
		nilClient.LogValue().String(),
		fmt.Sprintf("%v", nilClient),
	} {
		if strings.Contains(out, canary) {
			t.Fatalf("Client formatting leaked bot token: %q", out)
		}
	}
	if nilClient.String() != "Client(<nil>)" {
		t.Fatalf("nilClient.String() = %q, want Client(<nil>)", nilClient.String())
	}

	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("client", "ptr", client, "val", val, "nil", nilClient)
	if strings.Contains(buf.String(), canary) {
		t.Fatalf("slog leaked bot token: %q", buf.String())
	}
}

// TestGateRegressionNonASCIIHostAndIPv4MappedLoopbackRejected verifies that
// Unicode confusable hostnames (e.g. ideographic full stop "discord。com") and
// IPv4-mapped IPv6 loopback literals are rejected before host classification.
func TestGateRegressionNonASCIIHostAndIPv4MappedLoopbackRejected(t *testing.T) {
	for _, raw := range []string{
		"https://discord\u3002com/api",
		"https://discord\uFF0Ecom/api",
		"http://[::ffff:127.0.0.1]:8080/api",
	} {
		if _, err := discord.ParseEndpoint(raw); !errors.Is(err, discord.ErrInvalidEndpoint) {
			t.Errorf("ParseEndpoint(%q) = %v, want ErrInvalidEndpoint", raw, err)
		}
	}
	// MatchesRequestURL must validate original hostname before Unicode case folding (e.g. U+017F long s).
	ep := discord.DefaultEndpoint()
	if ep.MatchesRequestURL("https://di\u017Fcord.com/api/channels/123456789012345678/messages") {
		t.Errorf("MatchesRequestURL accepted Unicode case-folding host")
	}
	for _, raw := range []string{
		"wss://gateway\u3002discord\u3002gg",
		"ws://[::ffff:127.0.0.1]:8080",
	} {
		if _, err := discord.ParseGatewayEndpoint(raw); !errors.Is(err, discord.ErrInvalidGatewayEndpoint) {
			t.Errorf("ParseGatewayEndpoint(%q) = %v, want ErrInvalidGatewayEndpoint", raw, err)
		}
	}
}

// TestGateRegressionGatewayCancellationAndHeartbeatBudget verifies that:
// 1. Cancelling ctx before Hello aborts promptly and NEVER transmits Identify.
// 2. Local periodic heartbeat ticks do not exhaust the peer intermediate-frame budget.
// 3. Malformed HTTP upgrade status lines and header names/CTL bytes are rejected.
func TestGateRegressionGatewayCancellationAndHeartbeatBudget(t *testing.T) {
	t.Run("cancel-before-hello-never-sends-identify", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var sawIdentify atomic.Bool

		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			cancel()
			time.Sleep(25 * time.Millisecond)
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			if op, _, err := readClientMaskedFrame(br); err == nil && op == 0x1 {
				sawIdentify.Store(true)
			}
		})

		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(2*time.Second))
		start := time.Now()
		err := client.IdentifyAt(ctx, gwEP, discord.DefaultGatewayIdentifyProperties())
		elapsed := time.Since(start)
		if !errors.Is(err, discord.ErrCommunication) {
			t.Fatalf("expected ErrCommunication on cancel, got %v", err)
		}
		if elapsed > 500*time.Millisecond {
			t.Errorf("canceled handshake took %v, expected prompt abort", elapsed)
		}
		if sawIdentify.Load() {
			t.Fatalf("Identify frame was sent after context cancellation!")
		}
	})

	t.Run("local-heartbeat-ticks-do-not-exhaust-peer-frame-budget", func(t *testing.T) {
		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":10}}`))
			// Drain Identify + subsequent local heartbeats for ~140ms, then reply READY.
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					if _, _, err := readClientMaskedFrame(br); err != nil {
						return
					}
				}
			}()
			time.Sleep(140 * time.Millisecond)
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":0,"t":"READY","d":{"v":10}}`))
			<-done
		})

		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(1*time.Second))
		if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); err != nil {
			t.Fatalf("handshake with 10ms heartbeat interval failed before READY: %v", err)
		}
	})

	t.Run("malformed-http-upgrade-rejected", func(t *testing.T) {
		cases := []struct {
			name string
			resp func(accept string) string
		}{
			{
				name: "signed-101-status",
				resp: func(accept string) string {
					return "HTTP/1.1 +101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
				},
			},
			{
				name: "status-missing-trailing-space",
				resp: func(accept string) string {
					return "HTTP/1.1 101\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
				},
			},
			{
				name: "nonnumeric-http-minor",
				resp: func(accept string) string {
					return "HTTP/1.x 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
				},
			},
			{
				name: "unicode-upgrade-protocol",
				resp: func(accept string) string {
					return "HTTP/1.1 101 Switching Protocols\r\nUpgrade: web\u017Focket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
				},
			},
			{
				name: "invalid-header-name-char",
				resp: func(accept string) string {
					return "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nBad(Name): ok\r\n\r\n"
				},
			},
			{
				name: "ctl-byte-in-ignored-header",
				resp: func(accept string) string {
					return "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nX-Ignored: ok\x00bad\r\n\r\n"
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var sawIdentify atomic.Bool
				gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
					accept := computeWSAccept(headers["sec-websocket-key"])
					_, _ = io.WriteString(conn, tc.resp(accept))
					// Keep connection open and send valid Hello so an erroneously accepted upgrade would send Identify.
					writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
					if op, _, err := readClientMaskedFrame(br); err == nil && op == 0x1 {
						sawIdentify.Store(true)
					}
				})
				gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
				client, _ := discord.NewClient(synthToken, discord.WithTimeout(2*time.Second))
				if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); !errors.Is(err, discord.ErrCommunication) {
					t.Errorf("[%s] expected ErrCommunication, got %v", tc.name, err)
				}
				if sawIdentify.Load() {
					t.Errorf("[%s] client transmitted Identify after malformed HTTP upgrade!", tc.name)
				}
			})
		}
	})
}

// TestGateRegressionDeepCloneSliceViewsAndTypedContainers verifies slice views
// sharing backing arrays keep independent lengths and nested typed slices/maps
// are deep-cloned in both Message and discordtest.Fake.
func TestGateRegressionDeepCloneSliceViewsAndTypedContainers(t *testing.T) {
	backing := []any{"a", "b", "c"}
	tags := []string{"release", "prod"}
	meta := map[string]string{"env": "prod"}

	msg := discord.Create("hello").Embed(map[string]any{
		"short": backing[:1],
		"long":  backing[:2],
		"tags":  tags,
		"meta":  meta,
	})
	tags[0] = "MUTATED"
	meta["env"] = "MUTATED"

	embed := msg.EmbedList()[0]
	if got := len(embed["short"].([]any)); got != 1 {
		t.Fatalf("short slice len = %d, want 1", got)
	}
	if got := len(embed["long"].([]any)); got != 2 {
		t.Fatalf("long slice len = %d, want 2", got)
	}
	if got := embed["tags"].([]string)[0]; got != "release" {
		t.Fatalf("nested []string mutated through alias: %q", got)
	}
	if got := embed["meta"].(map[string]string)["env"]; got != "prod" {
		t.Fatalf("nested map[string]string mutated through alias: %q", got)
	}

	// Same check on zero-value discordtest.Fake!
	var zeroFake discordtest.Fake
	ch, err := zeroFake.GetPrivateChannel(context.Background(), "987654321098765432")
	if err != nil || ch.IsZero() {
		t.Fatalf("zero-value Fake.GetPrivateChannel failed: (%v, %v)", ch, err)
	}
	tags2 := []string{"orig"}
	if _, err := zeroFake.SendRaw(context.Background(), "123456789012345678", map[string]any{
		"content": "hi",
		"short":   backing[:1],
		"long":    backing[:2],
		"tags":    tags2,
	}); err != nil {
		t.Fatalf("zero-value Fake.SendRaw: %v", err)
	}
	tags2[0] = "MUTATED"
	sent := zeroFake.Sent()
	sent[0].Payload["tags"].([]string)[0] = "MUTATED_AFTER_SENT"

	again := zeroFake.Sent()[0].Payload
	if len(again["short"].([]any)) != 1 || len(again["long"].([]any)) != 2 {
		t.Fatalf("Fake slice views corrupted: short=%d long=%d", len(again["short"].([]any)), len(again["long"].([]any)))
	}
	if again["tags"].([]string)[0] != "orig" {
		t.Fatalf("Fake stored nested []string was mutated: %q", again["tags"].([]string)[0])
	}

	// Structs containing exported slices and map[any]string{nil: ...} must deep-clone without aliasing or panicking.
	type taggedItem struct {
		Tags []string
	}
	items := []taggedItem{{Tags: []string{"alpha"}}}
	nilKeyMap := map[any]string{nil: "ok"}
	structMsg := discord.Create("struct").Embed(map[string]any{
		"items": items,
		"weird": nilKeyMap,
	})
	items[0].Tags[0] = "MUTATED_STRUCT"
	if got := structMsg.EmbedList()[0]["items"].([]taggedItem)[0].Tags[0]; got != "alpha" {
		t.Fatalf("Message struct slice aliased caller: got %q", got)
	}
	if _, err := zeroFake.SendRaw(context.Background(), "123456789012345678", map[string]any{
		"content": "struct",
		"items":   []taggedItem{{Tags: []string{"beta"}}},
		"weird":   nilKeyMap,
	}); err != nil {
		t.Fatalf("Fake.SendRaw with struct and nil-key map failed: %v", err)
	}
	fakeSent := zeroFake.Sent()
	fakeSent[len(fakeSent)-1].Payload["items"].([]taggedItem)[0].Tags[0] = "MUTATED_FAKE_STRUCT"
	if got := zeroFake.Sent()[len(fakeSent)-1].Payload["items"].([]taggedItem)[0].Tags[0]; got != "beta" {
		t.Fatalf("Fake.Sent struct slice aliased stored record: got %q", got)
	}
}

// TestGateRegressionExactInt64Preservation verifies large 64-bit integers do
// not round through float64 in Message JSON/v2 round-trips or DecodeResponse
// across plain, decimal ".0", and exponent "e0" notation.
func TestGateRegressionExactInt64Preservation(t *testing.T) {
	const bigInt int64 = 9007199254740993 // 2^53 + 1

	msg := discord.Create("hi").Embed(map[string]any{"nonce": bigInt})
	rawV2, err := jsonv2.Marshal(msg)
	if err != nil {
		t.Fatalf("jsonv2.Marshal: %v", err)
	}
	var outMsg discord.Message
	if err := jsonv2.Unmarshal(rawV2, &outMsg); err != nil {
		t.Fatalf("jsonv2.Unmarshal: %v", err)
	}
	if gotNonce := outMsg.EmbedList()[0]["nonce"]; gotNonce != bigInt {
		t.Fatalf("Message round-trip rounded nonce: got %T(%v), want int64(%d)", gotNonce, gotNonce, bigInt)
	}

	// Scientific and decimal ".0" representations must also stay exact.
	var expMsg discord.Message
	if err := jsonv2.Unmarshal([]byte(`{"body":"hi","embeds":[{"nonce":9007199254740993e0,"dec":9007199254740993.0}]}`), &expMsg); err != nil {
		t.Fatalf("jsonv2.Unmarshal exponent/decimal: %v", err)
	}
	if got := expMsg.EmbedList()[0]["nonce"]; got != bigInt {
		t.Fatalf("Message exponent rounded nonce: got %T(%v), want int64(%d)", got, got, bigInt)
	}
	if got := expMsg.EmbedList()[0]["dec"]; got != bigInt {
		t.Fatalf("Message decimal .0 rounded nonce: got %T(%v), want int64(%d)", got, got, bigInt)
	}

	for _, rawBody := range []string{
		`{"id":"1","nonce":9007199254740993}`,
		`{"id":"1","nonce":9007199254740993.0}`,
		`{"id":"1","nonce":9007199254740993e0}`,
	} {
		resp, err := discord.DecodeResponse(200, nil, []byte(rawBody), synthToken)
		if err != nil {
			t.Fatalf("DecodeResponse(%s): %v", rawBody, err)
		}
		if resp["nonce"] != bigInt {
			t.Fatalf("DecodeResponse(%s) rounded nonce: got %T(%v), want int64(%d)", rawBody, resp["nonce"], resp["nonce"], bigInt)
		}
		re, _ := json.Marshal(resp)
		if !strings.Contains(string(re), "9007199254740993") {
			t.Fatalf("re-marshaled response lost precision: %s", string(re))
		}
	}
}

// TestGateRegressionDefaultTransportAndTimeouts verifies:
// 1. NewClient does not panic when http.DefaultTransport is a custom RoundTripper.
// 2. WithConnectTimeout enforces TLSHandshakeTimeout on stalled TLS handshakes.
// 3. WithTimeout applies even when WithHTTPClient has Timeout == 0.
func TestGateRegressionDefaultTransportAndTimeouts(t *testing.T) {
	orig := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("custom default transport")
	})
	t.Cleanup(func() { http.DefaultTransport = orig })

	if _, err := discord.NewClient(synthToken); err != nil {
		t.Fatalf("NewClient failed/panicked with custom http.DefaultTransport: %v", err)
	}

	// Stalled TLS handshake must honor WithConnectTimeout, not overall WithTimeout.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(1 * time.Second) // stall TLS handshake
	}()
	tlsEp, _ := discord.ParseEndpoint("https://" + ln.Addr().String() + "/api")
	tlsClient, _ := discord.NewClient(synthToken,
		discord.WithEndpoint(tlsEp),
		discord.WithConnectTimeout(40*time.Millisecond),
		discord.WithTimeout(800*time.Millisecond),
	)
	start := time.Now()
	_, err = tlsClient.Send(context.Background(), "123456789012345678", discord.Create("hi"))
	elapsed := time.Since(start)
	if !errors.Is(err, discord.ErrCommunication) {
		t.Fatalf("stalled TLS err = %v, want ErrCommunication", err)
	}
	if elapsed >= 450*time.Millisecond {
		t.Errorf("stalled TLS took %v; WithConnectTimeout(40ms) was not enforced", elapsed)
	}

	// Custom zero-timeout http.Client must still honor WithTimeout.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(600 * time.Millisecond):
			w.WriteHeader(200)
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	slowEp, _ := discord.ParseEndpoint(slowSrv.URL + "/api")
	zeroHC := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		Timeout:   0,
	}
	customClient, _ := discord.NewClient(synthToken,
		discord.WithEndpoint(slowEp),
		discord.WithHTTPClient(zeroHC),
		discord.WithTimeout(50*time.Millisecond),
	)
	start = time.Now()
	_, err = customClient.Send(context.Background(), "123456789012345678", discord.Create("hi"))
	elapsed = time.Since(start)
	if !errors.Is(err, discord.ErrCommunication) {
		t.Fatalf("custom client timeout err = %v, want ErrCommunication", err)
	}
	if elapsed >= 400*time.Millisecond {
		t.Errorf("custom zero-timeout client took %v; WithTimeout(50ms) was ignored", elapsed)
	}
}

// TestGateRegressionSanitizeGatewayErrorNullAndNumericToken verifies JSON null
// op does not invent "opcode 0" and decimal tokens reflected in op are withheld.
func TestGateRegressionSanitizeGatewayErrorNullAndNumericToken(t *testing.T) {
	if got := discord.SanitizeGatewayError(`{"op":null}`, synthToken); got != "unexpected gateway response (details withheld)" {
		t.Errorf("null op got %q, want withheld", got)
	}
	if got := discord.SanitizeGatewayError(`{"op":4004}`, "4004"); got != "unexpected gateway response (details withheld)" {
		t.Errorf("numeric token in op leaked: %q", got)
	}
	if got := discord.SanitizeGatewayError(`{"op":999999999}`, "999999999"); got != "unexpected gateway response (details withheld)" {
		t.Errorf("large numeric token in op leaked: %q", got)
	}
}
