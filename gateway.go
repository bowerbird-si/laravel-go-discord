package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime"
	"time"
)

const (
	// minHeartbeatIntervalMS is the smallest accepted Discord Gateway Hello heartbeat_interval.
	minHeartbeatIntervalMS = 1
	// maxHeartbeatIntervalMS is the largest accepted Discord Gateway Hello heartbeat_interval (10 minutes).
	maxHeartbeatIntervalMS = 600_000
)

// GatewayResolution is the result of resolving the Discord gateway URI via
// GET /gateway (with fallback to the configured default gateway endpoint).
//
// PHP equivalent: SetupCommand::getGateway().
type GatewayResolution struct {
	Endpoint     GatewayEndpoint
	UsedFallback bool
}

// String formats r with origin-only endpoint summary.
func (r GatewayResolution) String() string {
	return fmt.Sprintf("GatewayResolution{endpoint:%s, used_fallback:%t}", r.Endpoint.SafeSummary(), r.UsedFallback)
}

// GoString formats r safely.
func (r GatewayResolution) GoString() string { return r.String() }

// Format writes the safe summary for every fmt verb.
func (r GatewayResolution) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(r.String())) }

// LogValue implements [slog.LogValuer].
func (r GatewayResolution) LogValue() slog.Value { return slog.StringValue(r.String()) }

// GatewayIdentifyProperties holds the connection properties sent inside the
// Discord Gateway v10 OP 2 Identify payload (`os`, `browser`, `device`).
type GatewayIdentifyProperties struct {
	OS      string
	Browser string
	Device  string
}

// DefaultGatewayIdentifyProperties returns the default Gateway v10 identify
// properties identifying this Go module and runtime OS.
func DefaultGatewayIdentifyProperties() GatewayIdentifyProperties {
	return GatewayIdentifyProperties{
		OS:      runtime.GOOS,
		Browser: "laravel-go-discord",
		Device:  "laravel-go-discord",
	}
}

// GatewayExchange carries the raw Hello and post-Identify frames observed
// during a Discord Gateway v10 handshake.
//
// String, GoString, Format, and LogValue omit raw frame payloads so peer text
// cannot leak into logs or panic dumps.
type GatewayExchange struct {
	HelloFrame    string
	ResponseFrame string
	HasResponse   bool
}

// String formats e without exposing untrusted peer frame payloads.
func (e GatewayExchange) String() string {
	return fmt.Sprintf("GatewayExchange{hello_bytes:%d, has_response:%t, response_bytes:%d}",
		len(e.HelloFrame), e.HasResponse, len(e.ResponseFrame))
}

// GoString formats e safely.
func (e GatewayExchange) GoString() string { return e.String() }

// Format writes the redacted summary for every fmt verb.
func (e GatewayExchange) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(e.String())) }

// LogValue implements [slog.LogValuer] without exposing peer frame contents.
func (e GatewayExchange) LogValue() slog.Value { return slog.StringValue(e.String()) }

// GatewayTransport performs the Discord Gateway v10 WebSocket handshake
// (connecting to endpoint.V10ConnectURI(), reading OP 10 Hello before sending
// credentials, transmitting the OP 2 Identify JSON frame, servicing OP 1
// heartbeats, and returning the post-Identify response frame).
//
// Go equivalent of PHP's SetupCommand::getSocket($gateway) factory method.
// Implementations must never log identifyPayload or raw close reason strings.
type GatewayTransport interface {
	IdentifyHandshake(ctx context.Context, endpoint GatewayEndpoint, identifyPayload []byte) (GatewayExchange, error)
}

type identifyEnvelope struct {
	Op int          `json:"op"`
	D  identifyData `json:"d"`
}

type identifyData struct {
	Token      string             `json:"token"`
	Intents    int                `json:"intents"`
	Properties identifyProperties `json:"properties"`
}

type identifyProperties struct {
	OS      string `json:"os"`
	Browser string `json:"browser"`
	Device  string `json:"device"`
}

// BuildIdentifyPayload encodes a Discord Gateway v10 OP 2 Identify JSON frame.
//
// Emits op: 2, d.token, d.intents: 0 (no privileged intents required to
// identify a notification bot), and d.properties (os, browser, device).
// Callers should wipe the returned byte slice with clear(...) after sending.
func BuildIdentifyPayload(token BotToken, props GatewayIdentifyProperties) ([]byte, error) {
	if token.IsZero() {
		return nil, &ValidationError{
			Sentinel: ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	if props.OS == "" {
		props.OS = runtime.GOOS
	}
	if props.Browser == "" {
		props.Browser = "laravel-go-discord"
	}
	if props.Device == "" {
		props.Device = "laravel-go-discord"
	}

	env := identifyEnvelope{
		Op: 2,
		D: identifyData{
			Token:   token.ExposeSecret(),
			Intents: 0,
			Properties: identifyProperties{
				OS:      props.OS,
				Browser: props.Browser,
				Device:  props.Device,
			},
		},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(env); err != nil {
		clear(buf.Bytes())
		return nil, &ValidationError{
			Sentinel: ErrSerialization,
			Message:  "Failed to serialize Discord gateway identify payload.",
		}
	}
	raw := buf.Bytes()
	if len(raw) > 0 && raw[len(raw)-1] == '\n' {
		raw = raw[:len(raw)-1]
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	clear(buf.Bytes())
	return out, nil
}

// ParseGatewayHello validates an initial Discord Gateway v10 frame, succeeding
// only on OP 10 ("Hello") carrying an integer d.heartbeat_interval within
// 1..=600,000 ms.
//
// Fails closed if the frame exceeds [MaxGatewayFrameBytes], is not valid JSON,
// carries an opcode other than 10, or lacks a valid heartbeat_interval. Error
// diagnostics never echo raw untrusted peer text.
func ParseGatewayHello(rawFrame string, token BotToken) (time.Duration, error) {
	if len(rawFrame) > MaxGatewayFrameBytes {
		return 0, &GatewayError{Message: "gateway hello frame exceeded size limit"}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawFrame), &obj); err != nil {
		return 0, &GatewayError{Message: SanitizeGatewayError(rawFrame, token.ExposeSecret())}
	}
	op, ok := parseStrictInt64(obj["op"])
	if !ok || op != 10 {
		return 0, &GatewayError{Message: SanitizeGatewayError(rawFrame, token.ExposeSecret())}
	}
	var d map[string]json.RawMessage
	if err := json.Unmarshal(obj["d"], &d); err != nil {
		return 0, &GatewayError{Message: "gateway Hello frame missing valid heartbeat_interval"}
	}
	intervalMS, ok := parseStrictInt64(d["heartbeat_interval"])
	if !ok || intervalMS < minHeartbeatIntervalMS || intervalMS > maxHeartbeatIntervalMS {
		return 0, &GatewayError{Message: "gateway Hello frame missing valid heartbeat_interval"}
	}
	return time.Duration(intervalMS) * time.Millisecond, nil
}

// ParseGatewayReady validates a post-Identify Discord Gateway v10 dispatch
// frame, succeeding only on OP 0 with event name "READY".
//
// Fails closed if the frame exceeds [MaxGatewayFrameBytes], is not valid JSON,
// carries OP 9 (Invalid Session), or is any frame other than op: 0, t: "READY".
// Error diagnostics never echo raw untrusted peer text.
func ParseGatewayReady(rawFrame string, token BotToken) error {
	if len(rawFrame) > MaxGatewayFrameBytes {
		return &GatewayError{Message: "gateway response frame exceeded size limit"}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawFrame), &obj); err != nil {
		return &GatewayError{Message: SanitizeGatewayError(rawFrame, token.ExposeSecret())}
	}
	op, ok := parseStrictInt64(obj["op"])
	if !ok {
		return &GatewayError{Message: SanitizeGatewayError(rawFrame, token.ExposeSecret())}
	}
	if op == 9 {
		return &GatewayError{Message: "gateway rejected session (OP 9 Invalid Session)"}
	}
	if op == 0 {
		var eventName string
		if rawT, exists := obj["t"]; exists && json.Unmarshal(rawT, &eventName) == nil && eventName == "READY" {
			return nil
		}
		return &GatewayError{Message: "gateway dispatched unexpected event instead of READY"}
	}
	return &GatewayError{Message: SanitizeGatewayError(rawFrame, token.ExposeSecret())}
}

func parseStrictInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	start := 0
	if trimmed[0] == '-' {
		start = 1
		if len(trimmed) == 1 {
			return 0, false
		}
	}
	for i := start; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return 0, false
	}
	return v, true
}
