package discord_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
)

const synthToken = "SYNTHETIC-DISCORD-BOT-TOKEN"

type clientFixtureFile struct {
	Cases []struct {
		ID      string `json:"id"`
		Request struct {
			Method  string            `json:"method"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			JSON    json.RawMessage   `json:"json"`
		} `json:"request"`
		Outcome struct {
			OK        bool            `json:"ok"`
			Result    json.RawMessage `json:"result"`
			Exception string          `json:"exception"`
			Code      int64           `json:"code"`
			Message   string          `json:"message"`
		} `json:"outcome"`
	} `json:"cases"`
}

type setupFixtureFile struct {
	Cases []struct {
		ID      string `json:"id"`
		Request *struct {
			Method  string            `json:"method"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"request"`
		Gateway  string `json:"gateway"`
		Messages []struct {
			Level string `json:"level"`
			Text  string `json:"text"`
		} `json:"messages"`
	} `json:"cases"`
}

type capturedHTTPReq struct {
	Method  string
	Path    string
	Headers http.Header
	Body    []byte
}

func startMockREST(t *testing.T, handler http.HandlerFunc) (*httptest.Server, discord.Endpoint) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	ep, err := discord.ParseEndpoint(srv.URL + "/api")
	if err != nil {
		t.Fatalf("ParseEndpoint(%q): %v", srv.URL+"/api", err)
	}
	return srv, ep
}

func TestConformanceClientSendAndPrivateChannelMatchPHP(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", "client.json"))
	if err != nil {
		t.Fatalf("read client.json: %v", err)
	}
	var file clientFixtureFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("unmarshal client.json: %v", err)
	}

	byID := make(map[string]int, len(file.Cases))
	for i, c := range file.Cases {
		byID[c.ID] = i
	}

	// 1-3: client:send:*
	sendCases := []struct {
		id        string
		channelID string
		msg       discord.Message
	}{
		{
			id:        "client:send:basic",
			channelID: "123456789012345678",
			msg:       discord.Create("Hello, Discord!"),
		},
		{
			id:        "client:send:leading-zero-channel",
			channelID: "0123456789",
			msg:       discord.Create("Hello"),
		},
		{
			id:        "client:send:embed-and-components",
			channelID: "123456789012345678",
			msg: discord.Create("Hello, Discord!").
				Embed(map[string]any{"title": "Object Title", "url": "https://discord.com"}).
				Components([]map[string]any{
					{
						"type": 1,
						"components": []map[string]any{
							{"type": 2, "label": "Test", "style": 1, "custom_id": "primary"},
						},
					},
				}),
		},
	}

	for _, sc := range sendCases {
		t.Run(sc.id, func(t *testing.T) {
			tc := file.Cases[byID[sc.id]]
			var captured capturedHTTPReq
			_, ep := startMockREST(t, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				captured = capturedHTTPReq{
					Method:  r.Method,
					Path:    r.URL.Path,
					Headers: r.Header.Clone(),
					Body:    b,
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(tc.Outcome.Result)
			})

			client, err := discord.NewClient(synthToken, discord.WithEndpoint(ep))
			if err != nil {
				t.Fatalf("[%s] NewClient: %v", sc.id, err)
			}
			got, err := client.Send(context.Background(), sc.channelID, sc.msg)
			if err != nil {
				t.Fatalf("[%s] Send failed: %v", sc.id, err)
			}

			if captured.Method != tc.Request.Method {
				t.Errorf("[%s] method = %q, want %q", sc.id, captured.Method, tc.Request.Method)
			}
			wantPath := strings.TrimPrefix(tc.Request.URL, "https://discord.com")
			if captured.Path != wantPath {
				t.Errorf("[%s] path = %q, want %q", sc.id, captured.Path, wantPath)
			}
			if gotAuth := captured.Headers.Get("Authorization"); gotAuth != tc.Request.Headers["authorization"] {
				t.Errorf("[%s] Authorization = %q, want %q", sc.id, gotAuth, tc.Request.Headers["authorization"])
			}
			if gotCT := captured.Headers.Get("Content-Type"); gotCT != tc.Request.Headers["content-type"] {
				t.Errorf("[%s] Content-Type = %q, want %q", sc.id, gotCT, tc.Request.Headers["content-type"])
			}
			if !reflect.DeepEqual(normalizeJSONRaw(t, captured.Body), normalizeJSONRaw(t, tc.Request.JSON)) {
				t.Errorf("[%s] request body mismatch:\ngot:  %s\nwant: %s", sc.id, string(captured.Body), string(tc.Request.JSON))
			}
			if !reflect.DeepEqual(mustMarshalNormalize(t, got), normalizeJSONRaw(t, tc.Outcome.Result)) {
				t.Errorf("[%s] result mismatch", sc.id)
			}
		})
	}

	// 4: client:private-channel:create
	t.Run("client:private-channel:create", func(t *testing.T) {
		tc := file.Cases[byID["client:private-channel:create"]]
		var captured capturedHTTPReq
		_, ep := startMockREST(t, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			captured = capturedHTTPReq{
				Method:  r.Method,
				Path:    r.URL.Path,
				Headers: r.Header.Clone(),
				Body:    b,
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"111222333444555666","type":1}`))
		})

		client, err := discord.NewClient(synthToken, discord.WithEndpoint(ep))
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		chID, err := client.GetPrivateChannel(context.Background(), "987654321098765432")
		if err != nil {
			t.Fatalf("GetPrivateChannel: %v", err)
		}
		var wantID string
		_ = json.Unmarshal(tc.Outcome.Result, &wantID)
		if chID.String() != wantID {
			t.Errorf("channel id = %q, want %q", chID.String(), wantID)
		}
		if captured.Method != "POST" || captured.Path != "/api/users/@me/channels" {
			t.Errorf("unexpected request %s %s", captured.Method, captured.Path)
		}
		if !reflect.DeepEqual(normalizeJSONRaw(t, captured.Body), normalizeJSONRaw(t, tc.Request.JSON)) {
			t.Errorf("request body = %s, want %s", string(captured.Body), string(tc.Request.JSON))
		}
	})
}

func TestConformanceClientErrorsMatchPHP(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", "client.json"))
	if err != nil {
		t.Fatalf("read client.json: %v", err)
	}
	var file clientFixtureFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("unmarshal client.json: %v", err)
	}
	byID := make(map[string]int, len(file.Cases))
	for i, c := range file.Cases {
		byID[c.ID] = i
	}

	httpCases := []struct {
		id     string
		status int
		body   string
	}{
		{"client:error:http-404-with-message", 404, `{"code":10003,"message":"Unknown Channel"}`},
		{"client:error:http-401-unauthorized", 401, `{"code":0,"message":"401: Unauthorized"}`},
		{"client:error:http-429-rate-limited", 429, `{"message":"You are being rate limited.","retry_after":1.5}`},
		{"client:error:http-500-no-json", 500, `<html>500 Internal Server Error</html>`},
		{"client:error:http-400-empty-message", 400, `{"message":""}`},
	}

	for _, hc := range httpCases {
		t.Run(hc.id, func(t *testing.T) {
			tc := file.Cases[byID[hc.id]]
			_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(hc.status)
				_, _ = io.WriteString(w, hc.body)
			})
			client, err := discord.NewClient(synthToken, discord.WithEndpoint(ep))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			_, err = client.Send(context.Background(), "123456789012345678", discord.Create("a message"))
			var httpErr *discord.HTTPError
			if !errors.As(err, &httpErr) || !errors.Is(err, discord.ErrHTTP) {
				t.Fatalf("[%s] got err %v, want *HTTPError", hc.id, err)
			}
			if int64(httpErr.Status) != tc.Outcome.Code {
				t.Errorf("[%s] status = %d, want %d", hc.id, httpErr.Status, tc.Outcome.Code)
			}
			if httpErr.Error() != tc.Outcome.Message {
				t.Errorf("[%s] message = %q, want %q", hc.id, httpErr.Error(), tc.Outcome.Message)
			}
			if hc.status == 429 && (!httpErr.HasRetryAfter || httpErr.RetryAfter != 1500*time.Millisecond) {
				t.Errorf("[%s] expected RetryAfter 1.5s, got %v (%v)", hc.id, httpErr.RetryAfter, httpErr.HasRetryAfter)
			}
		})
	}

	apiErrorCases := []struct {
		id   string
		body string
	}{
		{"client:error:api-code-positive", `{"code":10003,"message":"Unknown channel"}`},
		{"client:error:api-code-string", `{"code":"10003","message":"Unknown channel"}`},
		{"client:error:api-code-float", `{"code":10003.0,"message":"Unknown channel"}`},
	}
	for _, ac := range apiErrorCases {
		t.Run(ac.id, func(t *testing.T) {
			tc := file.Cases[byID[ac.id]]
			_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, ac.body)
			})
			client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
			_, err := client.Send(context.Background(), "123456789012345678", discord.Create("a message"))
			var apiErr *discord.APIError
			if !errors.As(err, &apiErr) || !errors.Is(err, discord.ErrAPI) {
				t.Fatalf("[%s] got err %v, want *APIError", ac.id, err)
			}
			if apiErr.Code != tc.Outcome.Code {
				t.Errorf("[%s] code = %d, want %d", ac.id, apiErr.Code, tc.Outcome.Code)
			}
			if apiErr.Error() != tc.Outcome.Message {
				t.Errorf("[%s] message = %q, want %q", ac.id, apiErr.Error(), tc.Outcome.Message)
			}
		})
	}

	t.Run("client:error:api-code-zero-ok", func(t *testing.T) {
		tc := file.Cases[byID["client:error:api-code-zero-ok"]]
		_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(tc.Outcome.Result)
		})
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
		got, err := client.Send(context.Background(), "123456789012345678", discord.Create("a message"))
		if err != nil {
			t.Fatalf("unexpected error for code 0: %v", err)
		}
		if !reflect.DeepEqual(mustMarshalNormalize(t, got), normalizeJSONRaw(t, tc.Outcome.Result)) {
			t.Errorf("result mismatch")
		}
	})

	// Communication errors (connection refused & unexpected transport failure).
	t.Run("client:error:communication-connect", func(t *testing.T) {
		_ = file.Cases[byID["client:error:communication-connect"]]
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		ep, _ := discord.ParseEndpoint("http://" + addr + "/api")
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep), discord.WithConnectTimeout(2*time.Second))
		_, err = client.Send(context.Background(), "123456789012345678", discord.Create("a message"))
		if !errors.Is(err, discord.ErrCommunication) {
			t.Fatalf("expected ErrCommunication, got %v", err)
		}
		if strings.Contains(err.Error(), synthToken) {
			t.Errorf("communication error leaked token: %q", err.Error())
		}
	})

	t.Run("client:error:communication-unexpected", func(t *testing.T) {
		_ = file.Cases[byID["client:error:communication-unexpected"]]
		ep, _ := discord.ParseEndpoint("http://127.0.0.1:9999/api")
		hc := &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("unexpected transport error leaking %s", synthToken)
			}),
		}
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep), discord.WithHTTPClient(hc))
		_, err := client.Send(context.Background(), "123456789012345678", discord.Create("a message"))
		if !errors.Is(err, discord.ErrCommunication) {
			t.Fatalf("expected ErrCommunication, got %v", err)
		}
		if strings.Contains(err.Error(), synthToken) {
			t.Errorf("communication error leaked token: %q", err.Error())
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDecodeResponseExactDecimalCodesAndHardening(t *testing.T) {
	// Exact integral codes within int64 map to APIError.
	validCodes := []struct {
		body string
		want int64
	}{
		{`{"code":10003,"message":"Unknown channel"}`, 10003},
		{`{"code":"10003","message":"Unknown channel"}`, 10003},
		{`{"code":10003.0,"message":"Unknown channel"}`, 10003},
		{`{"code":1.0003e4,"message":"Unknown channel"}`, 10003},
		{`{"code":9007199254740992.0,"message":"Unknown channel"}`, 9007199254740992},
		{`{"code":9223372036854775807,"message":"Unknown channel"}`, 9223372036854775807},
	}
	for _, vc := range validCodes {
		_, err := discord.DecodeResponse(200, nil, []byte(vc.body), synthToken)
		var apiErr *discord.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != vc.want {
			t.Errorf("DecodeResponse(%s) = %v, want APIError(%d)", vc.body, err, vc.want)
		}
	}

	// Zero / null codes succeed.
	for _, okBody := range []string{
		`{"id":"1","code":0}`,
		`{"id":"1","code":0.0}`,
		`{"id":"1","code":-0}`,
		`{"id":"1","code":"0"}`,
		`{"id":"1","code":null}`,
		`{"id":"1","code":0e100}`,
	} {
		if _, err := discord.DecodeResponse(200, nil, []byte(okBody), synthToken); err != nil {
			t.Errorf("DecodeResponse(%s) unexpected error: %v", okBody, err)
		}
	}

	// Underflowing fractional, negative, out-of-range, and non-numeric codes fail closed.
	for _, badBody := range []string{
		`{"code":1e-400}`,
		`{"code":-1e-400}`,
		`{"code":10003.0000000000001}`,
		`{"code":10003.5}`,
		`{"code":-1}`,
		`{"code":9223372036854775808}`,
		`{"code":1e1000}`,
		`{"code":"-1"}`,
		`{"code":"10003.5"}`,
		`{"code":"abc"}`,
		`{"code":""}`,
		`{"code":true}`,
		`{"code":[]}`,
		`{"code":{}}`,
		`[]`,
		`not json`,
	} {
		_, err := discord.DecodeResponse(200, nil, []byte(badBody), synthToken)
		if !errors.Is(err, discord.ErrInvalidResponse) {
			t.Errorf("DecodeResponse(%s) = %v, want ErrInvalidResponse", badBody, err)
		}
	}

	// Redirect rejection + Authorization non-forwarding.
	var redirectTargetHit atomic.Bool
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHit.Store(true)
		w.WriteHeader(200)
	}))
	defer targetSrv.Close()

	_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", targetSrv.URL)
		w.WriteHeader(302)
	})
	client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
	if _, err := client.Send(context.Background(), "123456789012345678", discord.Create("hi")); !errors.Is(err, discord.ErrCommunication) {
		t.Errorf("redirect error = %v, want ErrCommunication", err)
	}
	if redirectTargetHit.Load() {
		t.Errorf("client followed HTTP redirect!")
	}

	// 1 MiB response body limit.
	_, bigEp := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"pad":"`)
		_, _ = w.Write(bytes.Repeat([]byte("a"), discord.MaxResponseBytes+10))
		_, _ = io.WriteString(w, `"}`)
	})
	bigClient, _ := discord.NewClient(synthToken, discord.WithEndpoint(bigEp))
	if _, err := bigClient.Send(context.Background(), "123456789012345678", discord.Create("hi")); !errors.Is(err, discord.ErrResponseTooLarge) {
		t.Errorf("oversized response error = %v, want ErrResponseTooLarge", err)
	}

	// Retry-After bounds.
	hdr := http.Header{}
	hdr.Set("Retry-After", "999999")
	if _, ok := discord.ParseRetryAfter(hdr, nil); ok {
		t.Errorf("Retry-After > 24h should be rejected")
	}
	hdr.Set("Retry-After", "-5")
	if _, ok := discord.ParseRetryAfter(hdr, nil); ok {
		t.Errorf("negative Retry-After should be rejected")
	}
	hdr.Set("Retry-After", "2.5")
	if d, ok := discord.ParseRetryAfter(hdr, nil); !ok || d != 2500*time.Millisecond {
		t.Errorf("Retry-After 2.5 = (%v, %v)", d, ok)
	}
}

func TestConformanceGatewayDiscoveryAndIdentifyV10Handshake(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "conformance", "setup.json"))
	if err != nil {
		t.Fatalf("read setup.json: %v", err)
	}
	var file setupFixtureFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("unmarshal setup.json: %v", err)
	}

	// Verify gateway discovery cases match PHP fixtures (no Authorization header sent).
	t.Run("setup:gateway:success", func(t *testing.T) {
		var gotAuth string
		var gotMethod, gotPath string
		_, ep := startMockREST(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"url":"ws://127.0.0.1:9001"}`)
		})
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
		res := client.GetGatewayOrDefault(context.Background())
		if gotMethod != "GET" || gotPath != "/api/gateway" {
			t.Errorf("gateway request = %s %s, want GET /api/gateway", gotMethod, gotPath)
		}
		if gotAuth != "" {
			t.Errorf("GET /gateway must not send Authorization header, got %q", gotAuth)
		}
		if res.UsedFallback || res.Endpoint.URI() != "ws://127.0.0.1:9001" {
			t.Errorf("unexpected gateway resolution: %+v", res)
		}
	})

	t.Run("setup:gateway:fallback-http-error", func(t *testing.T) {
		_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(503)
		})
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
		res := client.GetGatewayOrDefault(context.Background())
		if !res.UsedFallback || res.Endpoint.URI() != discord.DefaultGatewayURI {
			t.Errorf("expected fallback to default gateway, got %+v", res)
		}
	})

	t.Run("setup:gateway:fallback-missing-url", func(t *testing.T) {
		_, ep := startMockREST(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		})
		client, _ := discord.NewClient(synthToken, discord.WithEndpoint(ep))
		res := client.GetGatewayOrDefault(context.Background())
		if !res.UsedFallback || res.Endpoint.URI() != discord.DefaultGatewayURI {
			t.Errorf("expected fallback on missing url, got %+v", res)
		}
	})

	// Full live loopback RFC 6455 Gateway v10 tests.
	t.Run("v10-hello-ping-heartbeat-fragmented-ready", func(t *testing.T) {
		var (
			mu            sync.Mutex
			receivedURI   string
			receivedIdent map[string]any
			sawHeartbeat  bool
			sawPong       bool
		)
		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, reqLine string, headers map[string]string) {
			mu.Lock()
			receivedURI = reqLine
			mu.Unlock()
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")

			// 1. Send OP 10 Hello (short heartbeat interval 80ms so periodic tick also triggers!).
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":80}}`))

			// 2. Expect masked OP 2 Identify.
			op, identPayload, err := readClientMaskedFrame(br)
			if err != nil || op != 0x1 {
				return
			}
			var decoded map[string]any
			_ = json.Unmarshal(identPayload, &decoded)
			mu.Lock()
			receivedIdent = decoded
			mu.Unlock()

			// 3. Send Ping, expect Pong.
			writeServerWSFrame(conn, true, 0x9, []byte("ping-check"))
			op, pongPayload, err := readClientMaskedFrame(br)
			if err == nil && op == 0xA && string(pongPayload) == "ping-check" {
				mu.Lock()
				sawPong = true
				mu.Unlock()
			}

			// 4. Send OP 1 Heartbeat request, expect OP 1 heartbeat reply.
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":1,"s":42,"d":null}`))
			op, hbPayload, err := readClientMaskedFrame(br)
			if err == nil && op == 0x1 && strings.Contains(string(hbPayload), `"op":1`) {
				mu.Lock()
				sawHeartbeat = true
				mu.Unlock()
			}
			// Send OP 11 Heartbeat ACK.
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":11}`))

			// 5. Send fragmented OP 0 READY.
			writeServerWSFrame(conn, false, 0x1, []byte(`{"op":0,`))
			writeServerWSFrame(conn, true, 0x0, []byte(`"t":"READY","d":{"v":10}}`))
		})

		gwEP, err := discord.ParseGatewayEndpoint(gwURI)
		if err != nil {
			t.Fatalf("ParseGatewayEndpoint: %v", err)
		}
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(5*time.Second))
		if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); err != nil {
			t.Fatalf("IdentifyAt failed: %v", err)
		}

		mu.Lock()
		defer mu.Unlock()
		if !strings.Contains(receivedURI, "v=10&encoding=json") {
			t.Errorf("upgrade URI missing v10 query: %q", receivedURI)
		}
		if receivedIdent == nil || receivedIdent["op"] != float64(2) {
			t.Errorf("unexpected Identify frame: %#v", receivedIdent)
		}
		dMap := receivedIdent["d"].(map[string]any)
		if dMap["token"] != synthToken || dMap["intents"] != float64(0) {
			t.Errorf("unexpected Identify d: %#v", dMap)
		}
		props := dMap["properties"].(map[string]any)
		if props["browser"] != "laravel-go-discord" || props["device"] != "laravel-go-discord" || props["os"] == "" {
			t.Errorf("unexpected Identify properties: %#v", props)
		}
		if !sawPong {
			t.Errorf("expected client to reply to Ping with Pong")
		}
		if !sawHeartbeat {
			t.Errorf("expected client to reply to OP 1 Heartbeat")
		}
	})

	t.Run("v10-close-4004-redacts-close-reason", func(t *testing.T) {
		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			_, _, _ = readClientMaskedFrame(br)
			// Close 4004 with hostile close reason echoing token.
			closePayload := append([]byte{0x0F, 0xA4}, []byte("Authentication failed: "+synthToken)...)
			writeServerWSFrame(conn, true, 0x8, closePayload)
		})
		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(5*time.Second))
		err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties())
		var gwErr *discord.GatewayError
		if !errors.As(err, &gwErr) || !gwErr.HasCloseCode || gwErr.CloseCode != 4004 {
			t.Fatalf("expected GatewayError(4004), got %v", err)
		}
		if strings.Contains(err.Error(), synthToken) {
			t.Errorf("close error leaked secret: %q", err.Error())
		}
	})

	t.Run("v10-op9-invalid-session", func(t *testing.T) {
		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			_, _, _ = readClientMaskedFrame(br)
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":9,"d":false}`))
		})
		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(5*time.Second))
		err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties())
		if !errors.Is(err, discord.ErrGateway) || !strings.Contains(err.Error(), "OP 9") {
			t.Fatalf("expected OP 9 GatewayError, got %v", err)
		}
	})

	t.Run("v10-non-hello-never-transmits-token", func(t *testing.T) {
		var sawClientText atomic.Bool
		gwURI := startRawWSServer(t, func(conn net.Conn, br *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":4004}`))
			op, _, err := readClientMaskedFrame(br)
			if err == nil && op == 0x1 {
				sawClientText.Store(true)
			}
		})
		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(5*time.Second))
		err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties())
		if !errors.Is(err, discord.ErrGateway) {
			t.Fatalf("expected ErrGateway on non-Hello, got %v", err)
		}
		if sawClientText.Load() {
			t.Errorf("client transmitted OP 2 Identify before receiving valid OP 10 Hello!")
		}
	})

	t.Run("v10-rejects-unsolicited-extensions-and-non-minimal-lengths", func(t *testing.T) {
		badUpgrades := []struct {
			name    string
			headers string
		}{
			{"unsolicited-ext", "Sec-WebSocket-Extensions: permessage-deflate\r\n"},
			{"unsolicited-proto", "Sec-WebSocket-Protocol: chat\r\n"},
			{"duplicate-accept", "Sec-WebSocket-Accept: duplicate\r\n"},
			{"malformed-header", "NotAValidHeaderLine\r\n"},
		}
		for _, bu := range badUpgrades {
			t.Run(bu.name, func(t *testing.T) {
				gwURI := startRawWSServer(t, func(conn net.Conn, _ *bufio.Reader, _ string, headers map[string]string) {
					accept := computeWSAccept(headers["sec-websocket-key"])
					_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n"+bu.headers+"\r\n")
				})
				gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
				client, _ := discord.NewClient(synthToken, discord.WithTimeout(3*time.Second))
				if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); !errors.Is(err, discord.ErrCommunication) {
					t.Errorf("[%s] expected ErrCommunication, got %v", bu.name, err)
				}
			})
		}

		// Non-minimal 16-bit length encoding (< 126) rejected.
		gwURI := startRawWSServer(t, func(conn net.Conn, _ *bufio.Reader, _ string, headers map[string]string) {
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			// FIN=1, opcode=1, lenCode=126, extended length=5 (<126 -> invalid RFC 6455!)
			_, _ = conn.Write([]byte{0x81, 126, 0, 5, 'h', 'e', 'l', 'l', 'o'})
		})
		gwEP, _ := discord.ParseGatewayEndpoint(gwURI)
		client, _ := discord.NewClient(synthToken, discord.WithTimeout(3*time.Second))
		if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); !errors.Is(err, discord.ErrCommunication) {
			t.Errorf("non-minimal 16-bit frame expected ErrCommunication, got %v", err)
		}

		// 3xx upgrade redirect rejected.
		redirURI := startRawWSServer(t, func(conn net.Conn, _ *bufio.Reader, _ string, _ map[string]string) {
			_, _ = io.WriteString(conn, "HTTP/1.1 302 Found\r\nLocation: wss://evil.example\r\n\r\n")
		})
		redirEP, _ := discord.ParseGatewayEndpoint(redirURI)
		if err := client.IdentifyAt(context.Background(), redirEP, discord.DefaultGatewayIdentifyProperties()); !errors.Is(err, discord.ErrCommunication) {
			t.Errorf("3xx upgrade redirect expected ErrCommunication, got %v", err)
		}
	})

	// Verify wss:// TLS gateway works end to end against a local TLS test server.
	t.Run("v10-wss-tls-handshake", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		tlsCert := tlsSrv.TLS.Certificates[0]
		clientTLS := tlsSrv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		tlsSrv.Close()

		ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			Certificates: []tls.Certificate{tlsCert},
			MinVersion:   tls.VersionTLS12,
		})
		if err != nil {
			t.Fatalf("tls.Listen: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			br := bufio.NewReader(conn)
			_, headers, ok := readHTTPUpgradeRequest(br)
			if !ok {
				return
			}
			accept := computeWSAccept(headers["sec-websocket-key"])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			_, _, _ = readClientMaskedFrame(br)
			writeServerWSFrame(conn, true, 0x1, []byte(`{"op":0,"t":"READY","d":{"v":10}}`))
		}()

		gwEP, err := discord.ParseGatewayEndpoint("wss://" + ln.Addr().String())
		if err != nil {
			t.Fatalf("ParseGatewayEndpoint wss: %v", err)
		}
		gt := discord.NewWebSocketGatewayTransport(
			discord.WithGatewayTimeout(5*time.Second),
			discord.WithGatewayTLSConfig(clientTLS),
		)
		client, _ := discord.NewClient(synthToken, discord.WithGatewayTransport(gt))
		if err := client.IdentifyAt(context.Background(), gwEP, discord.DefaultGatewayIdentifyProperties()); err != nil {
			t.Fatalf("wss IdentifyAt failed: %v", err)
		}
	})
}

func startRawWSServer(t *testing.T, handler func(net.Conn, *bufio.Reader, string, map[string]string)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		br := bufio.NewReader(conn)
		reqLine, headers, ok := readHTTPUpgradeRequest(br)
		if !ok {
			return
		}
		handler(conn, br, reqLine, headers)
	}()
	return "ws://" + ln.Addr().String()
}

func readHTTPUpgradeRequest(br *bufio.Reader) (string, map[string]string, bool) {
	reqLine, err := br.ReadString('\n')
	if err != nil {
		return "", nil, false
	}
	headers := make(map[string]string)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return "", nil, false
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return strings.TrimRight(reqLine, "\r\n"), headers, true
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
}

func computeWSAccept(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func writeServerWSFrame(w io.Writer, fin bool, opcode byte, payload []byte) {
	var hdr []byte
	b0 := opcode & 0x0F
	if fin {
		b0 |= 0x80
	}
	hdr = append(hdr, b0)
	n := len(payload)
	switch {
	case n <= 125:
		hdr = append(hdr, byte(n))
	case n <= 65535:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 127)
		hdr = append(hdr, ext[:]...)
	}
	_, _ = w.Write(hdr)
	_, _ = w.Write(payload)
}

func readClientMaskedFrame(br *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	n := int(hdr[1] & 0x7F)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	} else if n == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = int(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return opcode, payload, nil
}
