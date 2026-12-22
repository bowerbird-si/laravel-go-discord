package laraveldiscord_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/discordtest"
	"github.com/bowerbird-si/laravel-go-discord/laraveldiscord"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notification"
	"go.laravel.com/notificationtest"
	"go.laravel.com/queuetest"
)

const synthBotToken = "SYNTHETIC-DISCORD-BOT-TOKEN"

type channelUser struct {
	route laraveldiscord.Route
}

func (u *channelUser) DiscordRoute() laraveldiscord.Route { return u.route }

type plainNotifiable struct{}

type msgNotification struct {
	msg discord.Message
}

func (n msgNotification) Messages(_ context.Context, _ any) (notification.Messages, error) {
	return notification.Messages{Channels: []any{n.msg}}, nil
}

type channelFixtureFile struct {
	Cases []struct {
		ID           string `json:"id"`
		RequestCount int    `json:"request_count"`
		Request      *struct {
			Method  string            `json:"method"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			JSON    json.RawMessage   `json:"json"`
		} `json:"request"`
		Outcome struct {
			OK     bool            `json:"ok"`
			Result json.RawMessage `json:"result"`
		} `json:"outcome"`
	} `json:"cases"`
}

func normalizeJSON(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return normalizeVal(t, v)
}

func normalizeVal(t *testing.T, v any) any {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeVal(t, val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = normalizeVal(t, elem)
		}
		return out
	case json.Number:
		s := x.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := x.Int64(); err == nil {
				return i
			}
		}
		f, _ := x.Float64()
		return f
	default:
		return x
	}
}

func newTestClient(t *testing.T, envMap map[string]string, configure ...func(*laraveldiscord.Config)) *laraveltest.Client {
	t.Helper()
	merged := map[string]string{
		"APP_ENV": "testing",
		"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
	}
	for k, v := range envMap {
		merged[k] = v
	}
	return laraveltest.New(t, laravel.Options{
		Env:      config.NewEnv(merged),
		Packages: []laravel.Package{laraveldiscord.New(configure...)},
	})
}

func TestChannelSendAndSkipMatchPHPFixtures(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "conformance", "channel.json"))
	if err != nil {
		t.Fatalf("read channel.json: %v", err)
	}
	var ff channelFixtureFile
	if err := json.Unmarshal(raw, &ff); err != nil {
		t.Fatalf("unmarshal channel.json: %v", err)
	}
	byID := make(map[string]int, len(ff.Cases))
	for i, c := range ff.Cases {
		byID[c.ID] = i
	}

	type captured struct {
		Method  string
		Path    string
		Auth    string
		CT      string
		BodyRaw []byte
	}

	for _, id := range []string{
		"channel:send:full-message",
		"channel:send:body-only",
		"channel:skip:null-route",
		"channel:skip:empty-string-route",
	} {
		t.Run(id, func(t *testing.T) {
			tc := ff.Cases[byID[id]]
			var mu sync.Mutex
			var reqs []captured
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				reqs = append(reqs, captured{
					Method:  r.Method,
					Path:    r.URL.Path,
					Auth:    r.Header.Get("Authorization"),
					CT:      r.Header.Get("Content-Type"),
					BodyRaw: b,
				})
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if len(tc.Outcome.Result) > 0 && string(tc.Outcome.Result) != "null" {
					_, _ = w.Write(tc.Outcome.Result)
				} else {
					_, _ = io.WriteString(w, `{"id":"1"}`)
				}
			}))
			defer srv.Close()

			client := newTestClient(t, map[string]string{
				"DISCORD_BOT_TOKEN": synthBotToken,
				"DISCORD_BASE_URI":  srv.URL + "/api",
			})

			var (
				recipient any
				notif     msgNotification
			)
			switch id {
			case "channel:send:full-message":
				recipient = &channelUser{route: laraveldiscord.ChannelRoute("0123456789")}
				notif = msgNotification{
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
				}
			case "channel:send:body-only":
				recipient = &channelUser{route: laraveldiscord.ChannelRoute("123456789012345678")}
				notif = msgNotification{msg: discord.Create("Plain body")}
			case "channel:skip:null-route":
				recipient = &plainNotifiable{}
				notif = msgNotification{msg: discord.Create("Never sent")}
			case "channel:skip:empty-string-route":
				recipient = &channelUser{route: laraveldiscord.ChannelRoute("")}
				notif = msgNotification{msg: discord.Create("Never sent")}
			}

			if err := notification.Send(client.Context(), notif, recipient); err != nil {
				t.Fatalf("[%s] notification.Send failed: %v", id, err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(reqs) != tc.RequestCount {
				t.Fatalf("[%s] request count = %d, want %d", id, len(reqs), tc.RequestCount)
			}
			if tc.Request != nil && len(reqs) == 1 {
				got := reqs[0]
				if got.Method != tc.Request.Method {
					t.Errorf("[%s] method = %q, want %q", id, got.Method, tc.Request.Method)
				}
				wantPath := strings.TrimPrefix(tc.Request.URL, "https://discord.com")
				if got.Path != wantPath {
					t.Errorf("[%s] path = %q, want %q", id, got.Path, wantPath)
				}
				if got.Auth != tc.Request.Headers["authorization"] {
					t.Errorf("[%s] auth = %q, want %q", id, got.Auth, tc.Request.Headers["authorization"])
				}
				if got.CT != tc.Request.Headers["content-type"] {
					t.Errorf("[%s] content-type = %q, want %q", id, got.CT, tc.Request.Headers["content-type"])
				}
				if !reflect.DeepEqual(normalizeJSON(t, got.BodyRaw), normalizeJSON(t, tc.Request.JSON)) {
					t.Errorf("[%s] body mismatch:\ngot:  %s\nwant: %s", id, string(got.BodyRaw), string(tc.Request.JSON))
				}
			}
		})
	}
}

func TestDirectMessageRoutingOnDemandAndQueuedDelivery(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/users/@me/channels":
			_, _ = io.WriteString(w, `{"id":"111222333444555666","type":1}`)
		case "/api/channels/111222333444555666/messages":
			_, _ = io.WriteString(w, `{"id":"100000000000000001","channel_id":"111222333444555666"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	client := newTestClient(t, map[string]string{
		"DISCORD_BOT_TOKEN": synthBotToken,
		"DISCORD_BASE_URI":  srv.URL + "/api",
	})

	// On-demand DM route via notification.Routes.
	routes := notification.Routes{
		laraveldiscord.ChannelName: laraveldiscord.DirectMessageRoute("987654321098765432"),
	}
	if err := notification.Send(client.Context(), msgNotification{msg: discord.Create("DM alert")}, any(routes)); err != nil {
		t.Fatalf("DM send failed: %v", err)
	}
	mu.Lock()
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	wantPaths := []string{
		"POST /api/users/@me/channels",
		"POST /api/channels/111222333444555666/messages",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Errorf("DM sequence = %v, want %v", gotPaths, wantPaths)
	}

	// Route round-trip through encoding/json/v2 (used by Laravel queued notifications).
	for _, r := range []laraveldiscord.Route{
		laraveldiscord.ChannelRoute("123456789012345678"),
		laraveldiscord.DirectMessageRoute("987654321098765432"),
		{},
	} {
		raw, err := jsonv2.Marshal(r)
		if err != nil {
			t.Fatalf("jsonv2.Marshal(%v): %v", r, err)
		}
		var out laraveldiscord.Route
		if err := jsonv2.Unmarshal(raw, &out); err != nil {
			t.Fatalf("jsonv2.Unmarshal(%s): %v", string(raw), err)
		}
		if out != r {
			t.Errorf("Route jsonv2 round-trip = %v, want %v", out, r)
		}
	}

	// Queued delivery + Laravel notificationtest.Fake compatibility.
	qFake := queuetest.New(client)
	if err := notification.Queue(client.Context(), msgNotification{msg: discord.Create("queued")}, any(&channelUser{route: laraveldiscord.ChannelRoute("123456789012345678")})); err != nil {
		t.Fatalf("notification.Queue: %v", err)
	}
	if len(qFake.Pushed[any]()) == 0 {
		t.Errorf("expected queued notification job")
	}

	nf := notificationtest.New(client)
	if err := notification.Send(client.Context(), msgNotification{msg: discord.Create("recorded")}, any(&channelUser{route: laraveldiscord.ChannelRoute("123456789012345678")})); err != nil {
		t.Fatalf("notificationtest send: %v", err)
	}
	sent := nf.Sent[msgNotification]()
	if len(sent) != 1 {
		t.Errorf("expected 1 recorded notification in notificationtest.Fake, got %d", len(sent))
	}
	if msg, ok := sent[0].Message[discord.Message](); !ok || msg.BodyText() != "recorded" {
		t.Errorf("recorded discord.Message = (%v, %v)", msg, ok)
	}
}

func TestProviderConfigValidationProductionGuardsAndRedaction(t *testing.T) {
	// Fallback env var DISCORD_TOKEN works when DISCORD_BOT_TOKEN is unset.
	client := newTestClient(t, map[string]string{
		"DISCORD_TOKEN":           synthBotToken,
		"DISCORD_TIMEOUT":         "15",
		"DISCORD_CONNECT_TIMEOUT": "5s",
	})
	svc := laraveldiscord.From(client.Context())
	if !svc.HasToken() || svc.ConfigError() != nil {
		t.Fatalf("expected token from DISCORD_TOKEN fallback")
	}

	// Redaction check across Config and Service formatting verbs, JSON, and slog.
	cfg := laraveldiscord.Config{
		BaseURI:    "https://proxy.example/secret-prefix",
		GatewayURL: "wss://gw.example/secret-gw",
		Timeout:    10 * time.Second,
	}
	cfg.SetToken(synthBotToken)
	for _, s := range []string{
		cfg.String(),
		cfg.GoString(),
		fmt.Sprintf("%v", cfg),
		fmt.Sprintf("%+v", cfg),
		fmt.Sprintf("%#v", cfg),
		svc.String(),
		fmt.Sprintf("%+v", svc),
	} {
		if strings.Contains(s, synthBotToken) || strings.Contains(s, "secret-prefix") || strings.Contains(s, "secret-gw") {
			t.Errorf("redacted output leaked secret/path: %q", s)
		}
	}
	rawCfgJSON, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(rawCfgJSON), synthBotToken) {
		t.Errorf("Config JSON leaked secret: %q (%v)", string(rawCfgJSON), err)
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("cfg", "config", cfg, "service", svc)
	if strings.Contains(logBuf.String(), synthBotToken) {
		t.Errorf("slog leaked secret: %q", logBuf.String())
	}

	// APP_ENV=production rejects missing token and rejects discordtest.Fake.
	_, err = laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "production",
			"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		}),
		Packages: []laravel.Package{laraveldiscord.New()},
	})
	if !errors.Is(err, discord.ErrMissingToken) {
		t.Errorf("production without token error = %v, want ErrMissingToken", err)
	}

	_, err = laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "production",
			"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		}),
		Packages: []laravel.Package{
			laraveldiscord.New(func(c *laraveldiscord.Config) {
				c.Sender = discordtest.New()
			}),
		},
	})
	if err == nil || !strings.Contains(err.Error(), "testing fake") {
		t.Errorf("production with fake error = %v, want rejection", err)
	}

	// Non-testing environment refuses Service.InstallFake().
	localApp, err := laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV":           "local",
			"APP_KEY":           "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			"DISCORD_BOT_TOKEN": synthBotToken,
		}),
		Packages: []laravel.Package{laraveldiscord.New()},
	})
	if err != nil {
		t.Fatalf("local app boot: %v", err)
	}
	defer localApp.Close()
	if _, err := laraveldiscord.From(localApp.Context(context.Background())).InstallFake(); err == nil {
		t.Errorf("InstallFake should fail in APP_ENV=local")
	}

	// Invalid DISCORD_BOT_TOKEN fails boot without echoing raw token.
	const badRaw = "bad\ntoken-SECRET-VALUE"
	_, err = laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV":           "testing",
			"APP_KEY":           "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			"DISCORD_BOT_TOKEN": badRaw,
		}),
		Packages: []laravel.Package{laraveldiscord.New()},
	})
	if !errors.Is(err, discord.ErrInvalidToken) {
		t.Errorf("invalid token boot error = %v, want ErrInvalidToken", err)
	}
	if err != nil && strings.Contains(err.Error(), "SECRET-VALUE") {
		t.Errorf("boot error echoed invalid token: %q", err.Error())
	}
}

func TestSetupCommandMissingTokenInviteDeclineAndFakeFlows(t *testing.T) {
	// 1. setup:missing-token -> exits 1 with guidance, zero requests.
	t.Run("setup:missing-token", func(t *testing.T) {
		client := newTestClient(t, map[string]string{})
		client.Command("discord:setup").
			AssertExitCode(1).
			AssertErrorOutputContains("DISCORD_BOT_TOKEN")
	})

	// 2. setup:invite-decline -> prompts server added=no, client ID, prints OAuth URL, Continue=no -> exit 1.
	t.Run("setup:invite-decline", func(t *testing.T) {
		client := newTestClient(t, map[string]string{
			"DISCORD_BOT_TOKEN": synthBotToken,
		})
		client.Command("discord:setup",
			laraveltest.Answer("Is the bot already added to your server?", "no"),
			laraveltest.Answer("What is your Discord app client ID?", "987654321098765432"),
			laraveltest.Answer("Continue?", "no"),
		).
			AssertExitCode(1).
			AssertErrorOutputContains("https://discord.com/oauth2/authorize?client_id=987654321098765432&scope=bot&permissions=0")
	})

	// 3. Invalid snowflake client ID rejected cleanly before printing OAuth URL.
	t.Run("setup:invalid-client-id", func(t *testing.T) {
		client := newTestClient(t, map[string]string{
			"DISCORD_BOT_TOKEN": synthBotToken,
		})
		client.Command("discord:setup",
			laraveltest.Answer("Is the bot already added to your server?", "no"),
			laraveltest.Answer("What is your Discord app client ID?", "123&permissions=8"),
		).
			AssertExitCode(1).
			AssertErrorOutputContains("Invalid Discord app client ID").
			AssertErrorOutputMissing("oauth2/authorize")
	})

	// 4. Credential-free discord:setup works when laraveldiscord.Fake(client) is installed.
	t.Run("setup:credential-free-fake", func(t *testing.T) {
		client := newTestClient(t, map[string]string{})
		fake := laraveldiscord.Fake(client)
		fake.FailGatewayDiscovery()

		client.Command("discord:setup",
			laraveltest.Answer("Is the bot already added to your server?", "yes"),
		).
			AssertSuccessful().
			AssertErrorOutputContains("Could not get a websocket gateway address, defaulting to 'wss://gateway.discord.gg'.").
			AssertErrorOutputContains("Your bot has been identified by Discord and can now send API requests!")

		fake.AssertGatewayIdentified(t, func(r discordtest.GatewayIdentifyRecord) bool {
			return r.EndpointSummary == "wss://gateway.discord.gg"
		})
	})
}

func TestSetupCommandLiveV10GatewayHandshakeAndFallback(t *testing.T) {
	// Live loopback WS gateway returning OP 10 Hello -> expects OP 2 Identify -> replies OP 0 READY.
	startWS := func(t *testing.T, onAfterHello func(conn net.Conn, br *bufio.Reader)) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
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
			_, _ = br.ReadString('\n')
			var wsKey string
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")
				if line == "" {
					break
				}
				if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "sec-websocket-key") {
					wsKey = strings.TrimSpace(v)
				}
			}
			sum := sha1.Sum([]byte(wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			accept := base64.StdEncoding.EncodeToString(sum[:])
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept+"\r\n\r\n")
			onAfterHello(conn, br)
		}()
		return "ws://" + ln.Addr().String()
	}

	writeFrame := func(w io.Writer, opcode byte, payload []byte) {
		hdr := []byte{0x80 | opcode, byte(len(payload))}
		_, _ = w.Write(hdr)
		_, _ = w.Write(payload)
	}

	readMasked := func(br *bufio.Reader) {
		var hdr [2]byte
		_, _ = io.ReadFull(br, hdr[:])
		n := int(hdr[1] & 0x7F)
		if n == 126 {
			var ext [2]byte
			_, _ = io.ReadFull(br, ext[:])
			n = int(binary.BigEndian.Uint16(ext[:]))
		}
		var mask [4]byte
		_, _ = io.ReadFull(br, mask[:])
		_, _ = io.CopyN(io.Discard, br, int64(n))
	}

	t.Run("live-v10-success", func(t *testing.T) {
		gwURI := startWS(t, func(conn net.Conn, br *bufio.Reader) {
			writeFrame(conn, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			readMasked(br)
			writeFrame(conn, 0x1, []byte(`{"op":0,"t":"READY","d":{"v":10}}`))
		})
		restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/gateway" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"url":%q}`, gwURI)
				return
			}
			w.WriteHeader(404)
		}))
		defer restSrv.Close()

		client := newTestClient(t, map[string]string{
			"DISCORD_BOT_TOKEN": synthBotToken,
			"DISCORD_BASE_URI":  restSrv.URL + "/api",
		})
		res := client.Command("discord:setup",
			laraveltest.Answer("Is the bot already added to your server?", "yes"),
		).
			AssertSuccessful().
			AssertErrorOutputContains("Your bot has been identified by Discord and can now send API requests!")
		if strings.Contains(res.Stdout, synthBotToken) || strings.Contains(res.Stderr, synthBotToken) {
			t.Errorf("setup output leaked bot token")
		}
	})

	t.Run("live-v10-auth-rejected-4004", func(t *testing.T) {
		gwURI := startWS(t, func(conn net.Conn, br *bufio.Reader) {
			writeFrame(conn, 0x1, []byte(`{"op":10,"d":{"heartbeat_interval":41250}}`))
			readMasked(br)
			writeFrame(conn, 0x8, append([]byte{0x0F, 0xA4}, []byte("secret "+synthBotToken)...))
		})
		restSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500) // triggers fallback warning to DISCORD_GATEWAY_URL
		}))
		defer restSrv.Close()

		client := newTestClient(t, map[string]string{
			"DISCORD_BOT_TOKEN":   synthBotToken,
			"DISCORD_BASE_URI":    restSrv.URL + "/api",
			"DISCORD_GATEWAY_URL": gwURI,
		})
		res := client.Command("discord:setup",
			laraveltest.Answer("Is the bot already added to your server?", "yes"),
		).
			AssertExitCode(1).
			AssertErrorOutputContains("Could not get a websocket gateway address").
			AssertErrorOutputContains("4004")
		if strings.Contains(res.Stderr, synthBotToken) {
			t.Errorf("setup error output leaked bot token: %q", res.Stderr)
		}
	})
}

type tokenlessWrapperSender struct {
	*discord.Client
}

type leakyIdentifySender struct {
	*discord.Client
	err error
}

func (s leakyIdentifySender) IdentifyAt(context.Context, discord.GatewayEndpoint, discord.GatewayIdentifyProperties) error {
	return s.err
}

func (s leakyIdentifySender) IdentifyGateway(context.Context, discord.GatewayIdentifyProperties) (discord.GatewayResolution, error) {
	return discord.GatewayResolution{}, s.err
}

// TestGateRegressionAdapterProductionGuardAndSetupErrorRedaction verifies:
// 1. Production rejects ANY custom Config.Sender whose HasToken() is false.
// 2. Custom Config.Sender errors returned during discord:setup are sanitized fail-closed.
func TestGateRegressionAdapterProductionGuardAndSetupErrorRedaction(t *testing.T) {
	tokenlessClient, err := discord.NewClientWithToken(discord.BotToken{})
	if err != nil {
		t.Fatalf("NewClientWithToken: %v", err)
	}

	_, err = laravel.New(laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_ENV": "production",
			"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		}),
		Packages: []laravel.Package{
			laraveldiscord.New(func(c *laraveldiscord.Config) {
				c.Sender = tokenlessWrapperSender{Client: tokenlessClient}
			}),
		},
	})
	if !errors.Is(err, discord.ErrMissingToken) {
		t.Fatalf("production accepted tokenless custom sender wrapper: got %v, want ErrMissingToken", err)
	}

	const secretCanary = "CANARY-SETUP-SECRET-112233"
	tokenizedClient, err := discord.NewClient(secretCanary)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	leaky := leakyIdentifySender{
		Client: tokenizedClient,
		err:    fmt.Errorf("raw peer error containing %s and extra details", secretCanary),
	}
	client := newTestClient(t, map[string]string{
		"DISCORD_BOT_TOKEN": secretCanary,
	}, func(c *laraveldiscord.Config) {
		c.Sender = leaky
	})

	// Service.IdentifyAt must sanitize untrusted sender error.
	if idErr := laraveldiscord.From(client.Context()).IdentifyAt(client.Context(), discord.DefaultGatewayEndpoint(), discord.DefaultGatewayIdentifyProperties()); idErr == nil || strings.Contains(idErr.Error(), secretCanary) {
		t.Fatalf("Service.IdentifyAt leaked custom sender error: %v", idErr)
	}

	// discord:setup console stderr/stdout must never contain secretCanary or raw peer text.
	res := client.Command("discord:setup",
		laraveltest.Answer("Is the bot already added to your server?", "yes"),
	).AssertExitCode(1)
	if strings.Contains(res.Stderr, secretCanary) || strings.Contains(res.Stderr, "raw peer error") {
		t.Fatalf("discord:setup console leaked custom sender error: %q", res.Stderr)
	}

	// Overlapping close code and typed-nil *GatewayError/*CommunicationError must not leak or panic.
	numericTokClient, _ := discord.NewClient("4004")
	overlapClient := newTestClient(t, map[string]string{"DISCORD_BOT_TOKEN": "4004"}, func(c *laraveldiscord.Config) {
		c.Sender = leakyIdentifySender{
			Client: numericTokClient,
			err:    &discord.GatewayError{CloseCode: 4004, HasCloseCode: true},
		}
	})
	overlapRes := overlapClient.Command("discord:setup",
		laraveltest.Answer("Is the bot already added to your server?", "yes"),
	).AssertExitCode(1)
	if strings.Contains(overlapRes.Stderr, "4004") {
		t.Fatalf("discord:setup leaked overlapping numeric token via close code: %q", overlapRes.Stderr)
	}

	var typedNilGW *discord.GatewayError
	nilErrClient := newTestClient(t, map[string]string{"DISCORD_BOT_TOKEN": synthBotToken}, func(c *laraveldiscord.Config) {
		c.Sender = leakyIdentifySender{
			Client: tokenizedClient,
			err:    fmt.Errorf("wrapped typed nil: %w", typedNilGW),
		}
	})
	nilErrClient.Command("discord:setup",
		laraveltest.Answer("Is the bot already added to your server?", "yes"),
	).AssertExitCode(1)
}
