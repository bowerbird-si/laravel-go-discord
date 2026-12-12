package discord

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultTimeout is the default per-request timeout for Discord API calls.
	DefaultTimeout = 30 * time.Second

	// DefaultConnectTimeout is the default TCP/TLS connection timeout.
	DefaultConnectTimeout = 10 * time.Second

	// maxParsedRetryAfterSecs caps accepted Retry-After delays (24 hours).
	maxParsedRetryAfterSecs = 86_400.0
)

// Sender is the minimal Discord API client interface implemented by [*Client]
// and by in-memory test fakes in package discordtest.
type Sender interface {
	Send(ctx context.Context, channelID string, message Message) (map[string]any, error)
	SendRaw(ctx context.Context, channelID string, payload map[string]any) (map[string]any, error)
	GetPrivateChannel(ctx context.Context, userID string) (Snowflake, error)
	GetGateway(ctx context.Context) (GatewayEndpoint, error)
	GetGatewayOrDefault(ctx context.Context) GatewayResolution
	IdentifyGateway(ctx context.Context, props GatewayIdentifyProperties) (GatewayResolution, error)
	IdentifyAt(ctx context.Context, endpoint GatewayEndpoint, props GatewayIdentifyProperties) error
	HasToken() bool
}

// ClientOption configures a [*Client].
type ClientOption func(*clientOptions) error

type clientOptions struct {
	endpoint           Endpoint
	hasEndpoint        bool
	defaultGateway     GatewayEndpoint
	hasGateway         bool
	httpClient         *http.Client
	gatewayTransport   GatewayTransport
	timeout            time.Duration
	hasExplicitTimeout bool
	connectTimeout     time.Duration
}

// WithEndpoint configures a custom validated REST API base [Endpoint].
func WithEndpoint(ep Endpoint) ClientOption {
	return func(o *clientOptions) error {
		o.endpoint = ep
		o.hasEndpoint = true
		return nil
	}
}

// WithDefaultGateway configures the fallback [GatewayEndpoint] used when
// GET /gateway discovery fails (defaults to wss://gateway.discord.gg).
func WithDefaultGateway(gw GatewayEndpoint) ClientOption {
	return func(o *clientOptions) error {
		o.defaultGateway = gw
		o.hasGateway = true
		return nil
	}
}

// WithHTTPClient supplies a custom [*http.Client] for REST requests. The client
// is shallow-copied with CheckRedirect forced to [http.ErrUseLastResponse] so
// 3xx redirects can never forward the Authorization header to another host.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(o *clientOptions) error {
		if hc != nil {
			o.httpClient = hc
		}
		return nil
	}
}

// WithGatewayTransport supplies a custom [GatewayTransport] for gateway
// identification (defaults to [NewWebSocketGatewayTransport]).
func WithGatewayTransport(gt GatewayTransport) ClientOption {
	return func(o *clientOptions) error {
		if gt != nil {
			o.gatewayTransport = gt
		}
		return nil
	}
}

// WithTimeout configures the per-request HTTP and gateway timeout (default 30s).
func WithTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) error {
		if d <= 0 {
			return &ValidationError{
				Sentinel: ErrInvalidEndpoint,
				Message:  "Discord timeout must be above zero.",
			}
		}
		o.timeout = d
		o.hasExplicitTimeout = true
		return nil
	}
}

// WithConnectTimeout configures the TCP/TLS connection timeout (default 10s).
func WithConnectTimeout(d time.Duration) ClientOption {
	return func(o *clientOptions) error {
		if d <= 0 {
			return &ValidationError{
				Sentinel: ErrInvalidEndpoint,
				Message:  "Discord connect timeout must be above zero.",
			}
		}
		o.connectTimeout = d
		return nil
	}
}

// Client is a framework-free Discord Bot REST API and Gateway v10 client.
//
// PHP equivalent: NotificationChannels\Discord\Discord.
//
// Client is safe for concurrent use by multiple goroutines. String, GoString,
// Format, and LogValue omit the bot token and custom endpoint paths.
type clientState struct {
	token            BotToken
	endpoint         Endpoint
	defaultGateway   GatewayEndpoint
	httpClient       *http.Client
	gatewayTransport GatewayTransport
}

type Client struct {
	// Heap-allocated state pointer ensures formatting a dereferenced Client
	// value prints only the pointer address (never unexported fields like
	// token), while pointer-receiver formatting methods remain safe on nil *Client.
	state *clientState
}

var _ Sender = (*Client)(nil)

// NewClient validates rawToken and returns a configured [*Client].
func NewClient(rawToken string, opts ...ClientOption) (*Client, error) {
	tok, err := NewBotToken(rawToken)
	if err != nil {
		return nil, err
	}
	return NewClientWithToken(tok, opts...)
}

// NewClientWithToken returns a [*Client] using token (which may be the zero
// [BotToken] when only unauthenticated calls such as [Client.GetGateway] are
// needed; authenticated calls return [ErrMissingToken]).
func NewClientWithToken(token BotToken, opts ...ClientOption) (*Client, error) {
	cfg := clientOptions{
		endpoint:       DefaultEndpoint(),
		defaultGateway: DefaultGatewayEndpoint(),
		timeout:        DefaultTimeout,
		connectTimeout: DefaultConnectTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			if err := opt(&cfg); err != nil {
				return nil, err
			}
		}
	}

	hc := buildHardenedHTTPClient(cfg.httpClient, cfg.endpoint, cfg.timeout, cfg.hasExplicitTimeout, cfg.connectTimeout)
	gt := cfg.gatewayTransport
	if gt == nil {
		gt = NewWebSocketGatewayTransport(
			WithGatewayTimeout(cfg.timeout),
			WithGatewayConnectTimeout(cfg.connectTimeout),
		)
	}

	return &Client{
		state: &clientState{
			token:            token,
			endpoint:         cfg.endpoint,
			defaultGateway:   cfg.defaultGateway,
			httpClient:       hc,
			gatewayTransport: gt,
		},
	}, nil
}

func buildHardenedHTTPClient(custom *http.Client, ep Endpoint, timeout time.Duration, hasExplicitTimeout bool, connectTimeout time.Duration) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if custom != nil {
		cloned := *custom
		cloned.CheckRedirect = noRedirect
		if hasExplicitTimeout || cloned.Timeout <= 0 {
			cloned.Timeout = timeout
		}
		return &cloned
	}

	proxyFunc := http.ProxyFromEnvironment
	if ep.IsLoopbackHTTP() {
		// Prevent ambient HTTP_PROXY from intercepting local loopback mock servers.
		proxyFunc = nil
	}
	transport := &http.Transport{
		Proxy: proxyFunc,
		DialContext: (&net.Dialer{
			Timeout:   connectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   connectTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}

	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: noRedirect,
	}
}

// HasToken reports whether a non-zero [BotToken] is configured on c.
func (c *Client) HasToken() bool {
	return c != nil && c.state != nil && !c.state.token.IsZero()
}

// Endpoint returns the configured REST API [Endpoint].
func (c *Client) Endpoint() Endpoint {
	if c == nil || c.state == nil {
		return DefaultEndpoint()
	}
	return c.state.endpoint
}

// DefaultGateway returns the configured fallback [GatewayEndpoint].
func (c *Client) DefaultGateway() GatewayEndpoint {
	if c == nil || c.state == nil {
		return DefaultGatewayEndpoint()
	}
	return c.state.defaultGateway
}

// Send delivers message to a Discord channel (`POST /channels/{channelID}/messages`).
//
// PHP equivalent: Discord::send($channel, $data).
func (c *Client) Send(ctx context.Context, channelID string, message Message) (map[string]any, error) {
	if err := message.Validate(); err != nil {
		return nil, err
	}
	return c.SendRaw(ctx, channelID, message.ToPayload())
}

// SendRaw delivers a raw JSON payload map to a Discord channel
// (`POST /channels/{channelID}/messages`).
//
// PHP equivalent: Discord::send($channel, array $data).
func (c *Client) SendRaw(ctx context.Context, channelID string, payload map[string]any) (map[string]any, error) {
	sf, err := ParseSnowflake(channelID)
	if err != nil {
		return nil, err
	}
	return c.requestPost(ctx, "channels/"+sf.String()+"/messages", payload)
}

// GetPrivateChannel opens or retrieves a DM channel with a Discord user by
// their snowflake ID (`POST /users/@me/channels`) and returns the validated
// channel [Snowflake].
//
// PHP equivalent: Discord::getPrivateChannel($userId).
func (c *Client) GetPrivateChannel(ctx context.Context, userID string) (Snowflake, error) {
	user, err := ParseSnowflake(userID)
	if err != nil {
		return Snowflake{}, err
	}
	resp, err := c.requestPost(ctx, "users/@me/channels", map[string]any{
		"recipient_id": user.String(),
	})
	if err != nil {
		return Snowflake{}, err
	}
	rawID, ok := resp["id"].(string)
	if !ok || rawID == "" {
		return Snowflake{}, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord private channel response did not include a string `id`",
		}
	}
	ch, err := ParseSnowflake(rawID)
	if err != nil {
		return Snowflake{}, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord private channel response contained an invalid snowflake `id`",
		}
	}
	return ch, nil
}

// GetGateway fetches and validates the Discord WebSocket gateway URI via
// `GET /gateway`. It intentionally omits the Authorization header.
//
// PHP equivalent: SetupCommand::getGateway().
func (c *Client) GetGateway(ctx context.Context) (GatewayEndpoint, error) {
	if c == nil || c.state == nil {
		return GatewayEndpoint{}, &CommunicationError{Message: "HTTP transport error"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqURL := c.state.endpoint.BaseURI() + "/gateway"
	if !c.state.endpoint.MatchesRequestURL(reqURL) {
		return GatewayEndpoint{}, &CommunicationError{Message: "request URL does not match the configured Discord endpoint"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return GatewayEndpoint{}, &CommunicationError{Message: "HTTP transport error"}
	}
	req.Header.Set("Accept", "application/json")

	status, headers, body, err := c.doHTTP(req)
	if err != nil {
		return GatewayEndpoint{}, err
	}
	decoded, err := DecodeResponse(status, headers, body, c.state.token.ExposeSecret())
	if err != nil {
		return GatewayEndpoint{}, err
	}
	return DecodeGatewayURL(decoded, c.state.endpoint)
}

// GetGatewayOrDefault calls [Client.GetGateway] and falls back to the
// configured default gateway endpoint (`wss://gateway.discord.gg`) on error.
//
// PHP equivalent: SetupCommand::getGateway().
func (c *Client) GetGatewayOrDefault(ctx context.Context) GatewayResolution {
	ep, err := c.GetGateway(ctx)
	if err != nil {
		return GatewayResolution{
			Endpoint:     c.DefaultGateway(),
			UsedFallback: true,
		}
	}
	return GatewayResolution{
		Endpoint:     ep,
		UsedFallback: false,
	}
}

// IdentifyGateway discovers the gateway URI (falling back to the default) and
// runs the Discord Gateway v10 `Hello -> Identify -> READY` handshake.
func (c *Client) IdentifyGateway(ctx context.Context, props GatewayIdentifyProperties) (GatewayResolution, error) {
	if !c.HasToken() {
		return GatewayResolution{}, &ValidationError{
			Sentinel: ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	res := c.GetGatewayOrDefault(ctx)
	if err := c.IdentifyAt(ctx, res.Endpoint, props); err != nil {
		return GatewayResolution{}, err
	}
	return res, nil
}

// IdentifyAt runs the Discord Gateway v10 `Hello -> Identify -> READY`
// handshake against a specific validated [GatewayEndpoint].
func (c *Client) IdentifyAt(ctx context.Context, endpoint GatewayEndpoint, props GatewayIdentifyProperties) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !c.HasToken() {
		return &ValidationError{
			Sentinel: ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	payload, err := BuildIdentifyPayload(c.state.token, props)
	if err != nil {
		return err
	}
	defer clear(payload)

	exchange, err := c.state.gatewayTransport.IdentifyHandshake(ctx, endpoint, payload)
	if err != nil {
		return sanitizeReturnedGatewayError(err, c.state.token.ExposeSecret())
	}
	if _, err := ParseGatewayHello(exchange.HelloFrame, c.state.token); err != nil {
		return err
	}
	if !exchange.HasResponse {
		return &GatewayError{Message: "gateway closed before confirming READY"}
	}
	return ParseGatewayReady(exchange.ResponseFrame, c.state.token)
}

func (c *Client) requestPost(ctx context.Context, relativePath string, payload map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !c.HasToken() {
		return nil, &ValidationError{
			Sentinel: ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if err := validateJSONValue(payload, 0); err != nil {
		return nil, &ValidationError{
			Sentinel: ErrSerialization,
			Message:  fmt.Sprintf("Failed to serialize Discord payload: %s", err.Error()),
		}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, &ValidationError{
			Sentinel: ErrSerialization,
			Message:  "Failed to serialize Discord payload.",
		}
	}

	reqURL := c.state.endpoint.BaseURI() + "/" + strings.TrimLeft(relativePath, "/")
	if !c.state.endpoint.MatchesRequestURL(reqURL) {
		return nil, &CommunicationError{Message: "request URL does not match the configured Discord endpoint"}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, &CommunicationError{Message: "HTTP transport error"}
	}
	req.Header.Set("Authorization", "Bot "+c.state.token.ExposeSecret())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	status, headers, respBody, err := c.doHTTP(req)
	if err != nil {
		return nil, err
	}
	return DecodeResponse(status, headers, respBody, c.state.token.ExposeSecret())
}

func (c *Client) doHTTP(req *http.Request) (int, http.Header, []byte, error) {
	resp, err := c.state.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, mapHTTPTransportError(err)
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, MaxResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return 0, nil, nil, &CommunicationError{Message: "failed reading Discord response body"}
	}
	if len(body) > MaxResponseBytes {
		return 0, nil, nil, &ResponseError{
			Sentinel: ErrResponseTooLarge,
			Limit:    MaxResponseBytes,
		}
	}
	return resp.StatusCode, resp.Header, body, nil
}

func sanitizeReturnedGatewayError(err error, token string) error {
	var gwErr *GatewayError
	if errors.As(err, &gwErr) && gwErr != nil {
		if gwErr.HasCloseCode {
			if code, ok := SanitizeGatewayCloseCode(gwErr.CloseCode, token); ok {
				return &GatewayError{
					Message:      fmt.Sprintf("gateway closed connection with code %d", code),
					CloseCode:    code,
					HasCloseCode: true,
				}
			}
			return &GatewayError{Message: "unexpected gateway response (details withheld)"}
		}
		return &GatewayError{Message: "gateway closed connection before READY"}
	}
	var commErr *CommunicationError
	if errors.As(err, &commErr) && commErr != nil {
		return &CommunicationError{Message: SanitizeTransportMessage(commErr.Message, token)}
	}
	return &CommunicationError{Message: SanitizeTransportMessage(err.Error(), token)}
}

// String formats c without exposing the bot token or custom endpoint paths.
// Safe to call directly on a nil *Client, while dereferenced Client values
// hide fields behind an unexported state pointer.
func (c *Client) String() string {
	if c == nil || c.state == nil {
		return "Client(<nil>)"
	}
	return fmt.Sprintf("Client{endpoint:%s, default_gateway:%s, has_token:%t}",
		c.state.endpoint.SafeSummary(), c.state.defaultGateway.SafeSummary(), !c.state.token.IsZero())
}

// GoString formats c safely.
func (c *Client) GoString() string { return c.String() }

// Format writes the redacted client summary for every fmt verb on *Client.
func (c *Client) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.String())) }

// LogValue implements [slog.LogValuer] without exposing secrets.
func (c *Client) LogValue() slog.Value { return slog.StringValue(c.String()) }

func mapHTTPTransportError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err) {
		return &CommunicationError{Message: "request timed out"}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &CommunicationError{Message: "Connection refused"}
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return &CommunicationError{Message: "connection to Discord failed"}
	}
	return &CommunicationError{Message: "HTTP transport error"}
}

// DecodeResponse decodes a Discord REST API HTTP response fail-closed,
// redacting token from peer error descriptions.
//
//   - Rejects bodies larger than [MaxResponseBytes] with [ErrResponseTooLarge].
//   - Rejects 3xx redirect responses with [ErrCommunication].
//   - Maps non-2xx statuses through [DecodeHTTPError].
//   - Requires 2xx responses to be valid JSON objects.
//   - Inspects "code" when present using exact decimal arithmetic (never lossy
//     float64): 0, "0", 0.0, or null succeeds; positive integers, integral
//     decimals, and decimal integer strings within int64 map to [*APIError];
//     negative, fractional, non-numeric, or out-of-range values fail closed
//     with [ErrInvalidResponse].
func DecodeResponse(status int, headers http.Header, body []byte, token string) (map[string]any, error) {
	if len(body) > MaxResponseBytes {
		return nil, &ResponseError{
			Sentinel: ErrResponseTooLarge,
			Limit:    MaxResponseBytes,
		}
	}
	if status >= 300 && status < 400 {
		return nil, &CommunicationError{Message: "unexpected redirect response rejected"}
	}
	if status < 200 || status >= 300 {
		return nil, DecodeHTTPError(status, headers, body, token)
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		// Check whether body is valid JSON at all for distinct diagnostics.
		var anyVal any
		if err := json.Unmarshal(body, &anyVal); err != nil {
			return nil, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "response body was not valid JSON",
			}
		}
		return nil, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "response body was not a JSON object",
		}
	}

	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawObj); err != nil {
		return nil, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "response body was not valid JSON",
		}
	}

	parsed, err := decodeJSONObjectExact(body)
	if err != nil || parsed == nil {
		return nil, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "response body was not a JSON object",
		}
	}
	if rawCode, exists := rawObj["code"]; exists {
		code, hasErrCode, err := parseRawAPIErrorCode(rawCode)
		if err != nil {
			return nil, err
		}
		if hasErrCode {
			msg := WithheldDescription
			if rawMsg, ok := parsed["message"].(string); ok && rawMsg != "" {
				msg = SanitizePeerMessage(rawMsg, token)
			}
			return nil, &APIError{
				Code:    code,
				Message: msg,
			}
		}
	}

	return parsed, nil
}

// DecodeHTTPError constructs a sanitized [*HTTPError] from a non-2xx Discord
// HTTP response, enforcing [MaxResponseBytes] before JSON parsing.
//
// PHP equivalent: CouldNotSendNotification::serviceRespondedWithAnHttpError().
func DecodeHTTPError(status int, headers http.Header, body []byte, token string) *HTTPError {
	if len(body) > MaxResponseBytes {
		retryAfter, hasRetry := ParseRetryAfter(headers, nil)
		return &HTTPError{
			Status:        status,
			RetryAfter:    retryAfter,
			HasRetryAfter: hasRetry,
		}
	}

	var rawObj map[string]json.RawMessage
	parsed, err := decodeJSONObjectExact(body)
	if err != nil {
		parsed = nil
	} else {
		_ = json.Unmarshal(body, &rawObj)
	}

	var msg string
	if parsed != nil {
		if rawMsg, ok := parsed["message"].(string); ok && rawMsg != "" {
			msg = SanitizePeerMessage(rawMsg, token)
		}
	}

	var apiCode *int64
	if rawObj != nil {
		if rawCode, ok := rawObj["code"]; ok {
			if codeVal, ok := parseStrictInt64(rawCode); ok {
				c := codeVal
				apiCode = &c
			}
		}
	}

	retryAfter, hasRetry := ParseRetryAfter(headers, parsed)
	return &HTTPError{
		Status:        status,
		Message:       msg,
		APICode:       apiCode,
		RetryAfter:    retryAfter,
		HasRetryAfter: hasRetry,
	}
}

// DecodeGatewayURL extracts and validates the "url" field from a GET /gateway
// JSON object against apiEndpoint.
func DecodeGatewayURL(obj map[string]any, apiEndpoint Endpoint) (GatewayEndpoint, error) {
	raw, ok := obj["url"].(string)
	if !ok || raw == "" {
		return GatewayEndpoint{}, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "gateway response did not include a string `url`",
		}
	}
	return ParseDiscoveredGateway(raw, apiEndpoint)
}

// ParseRetryAfter extracts an optional rate-limit delay from a JSON body's
// "retry_after" field or an HTTP "Retry-After" header (seconds as integer or
// float). Rejects NaN, infinity, negative numbers, and delays exceeding 24h.
func ParseRetryAfter(headers http.Header, body map[string]any) (time.Duration, bool) {
	if body != nil {
		if raw, ok := body["retry_after"]; ok {
			switch v := raw.(type) {
			case float64:
				if d, ok := boundedSecsToDuration(v); ok {
					return d, true
				}
			case int64:
				if d, ok := boundedSecsToDuration(float64(v)); ok {
					return d, true
				}
			case uint64:
				if d, ok := boundedSecsToDuration(float64(v)); ok {
					return d, true
				}
			case json.Number:
				if f, err := v.Float64(); err == nil {
					if d, ok := boundedSecsToDuration(f); ok {
						return d, true
					}
				}
			}
		}
	}
	if headers != nil {
		for _, val := range headers.Values("Retry-After") {
			if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				if d, ok := boundedSecsToDuration(f); ok {
					return d, true
				}
			}
		}
	}
	return 0, false
}

func decodeJSONObjectExact(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing data in JSON object")
	}
	if obj == nil {
		return nil, errors.New("JSON value is not an object")
	}
	return normalizeJSONNumbers(obj).(map[string]any), nil
}

func boundedSecsToDuration(secs float64) (time.Duration, bool) {
	if math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 || secs > maxParsedRetryAfterSecs {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}

// parseRawAPIErrorCode parses the raw JSON token of the optional "code" field
// of a 2xx Discord JSON object using exact decimal arithmetic (no float64).
func parseRawAPIErrorCode(raw json.RawMessage) (int64, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return 0, false, nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal([]byte(trimmed), &s); err != nil {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an invalid string `code` field",
			}
		}
		inner := strings.TrimSpace(s)
		if inner == "" {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained a non-integer string `code` field",
			}
		}
		for i := range len(inner) {
			if inner[i] < '0' || inner[i] > '9' {
				return 0, false, &ResponseError{
					Sentinel: ErrInvalidResponse,
					Message:  "Discord response contained a non-integer string `code` field",
				}
			}
		}
		parsed, err := strconv.ParseInt(inner, 10, 64)
		if err != nil {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an out-of-range string `code` field",
			}
		}
		if parsed > 0 {
			return parsed, true, nil
		}
		return 0, false, nil
	}
	if len(trimmed) > 0 && (trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9')) {
		return parseExactJSONNumberCode(trimmed)
	}
	return 0, false, &ResponseError{
		Sentinel: ErrInvalidResponse,
		Message:  "Discord response contained an invalid `code` field",
	}
}

func parseExactJSONNumberCode(raw string) (int64, bool, error) {
	negative := false
	rest := raw
	if strings.HasPrefix(rest, "-") {
		negative = true
		rest = rest[1:]
	}

	mantissa := rest
	expPart := ""
	hasExp := false
	if idx := strings.IndexAny(rest, "eE"); idx >= 0 {
		mantissa = rest[:idx]
		expPart = rest[idx+1:]
		hasExp = true
	}

	intPart := mantissa
	fracPart := ""
	if i, f, hasDot := strings.Cut(mantissa, "."); hasDot {
		intPart = i
		fracPart = f
	}

	if intPart == "" || !allASCIIDigits(intPart) || !allASCIIDigits(fracPart) {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained an invalid numeric `code` field",
		}
	}

	allDigits := intPart + fracPart
	trimmedLeading := strings.TrimLeft(allDigits, "0")
	if trimmedLeading == "" {
		// Exact zero (0, 0.0, -0, 0e100, etc.) is not an error.
		return 0, false, nil
	}
	if negative {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained a negative `code` field",
		}
	}

	sigDigits := strings.TrimRight(trimmedLeading, "0")
	trailingZeros := int64(len(trimmedLeading) - len(sigDigits))
	fracLen := int64(len(fracPart))

	var exp int64
	if hasExp {
		expNeg := false
		expDigits := expPart
		if strings.HasPrefix(expDigits, "-") {
			expNeg = true
			expDigits = expDigits[1:]
		} else if strings.HasPrefix(expDigits, "+") {
			expDigits = expDigits[1:]
		}
		if expDigits == "" || !allASCIIDigits(expDigits) {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an invalid numeric `code` field",
			}
		}
		// Cap magnitude safely so huge exponents like 1e99999999999999999999 fail cleanly.
		val, err := strconv.ParseInt(expDigits, 10, 64)
		if err != nil {
			if expNeg {
				return 0, false, &ResponseError{
					Sentinel: ErrInvalidResponse,
					Message:  "Discord response contained a fractional `code` field",
				}
			}
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an out-of-range `code` field",
			}
		}
		if expNeg {
			exp = -val
		} else {
			exp = val
		}
	}

	// Avoid int64 overflow when computing shift = exp - fracLen + trailingZeros.
	// Since fracLen >= 0 and trailingZeros >= 0 and both <= MaxResponseBytes (1 MiB):
	if exp < -(maxShiftMargin) {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained a fractional `code` field",
		}
	}
	if exp > maxShiftMargin {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained an out-of-range `code` field",
		}
	}

	shift := exp - fracLen + trailingZeros
	if shift < 0 {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained a fractional `code` field",
		}
	}
	if int64(len(sigDigits))+shift > 19 {
		return 0, false, &ResponseError{
			Sentinel: ErrInvalidResponse,
			Message:  "Discord response contained an out-of-range `code` field",
		}
	}

	var acc int64
	for i := range len(sigDigits) {
		d := int64(sigDigits[i] - '0')
		if acc > (math.MaxInt64-d)/10 {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an out-of-range `code` field",
			}
		}
		acc = acc*10 + d
	}
	for range shift {
		if acc > math.MaxInt64/10 {
			return 0, false, &ResponseError{
				Sentinel: ErrInvalidResponse,
				Message:  "Discord response contained an out-of-range `code` field",
			}
		}
		acc *= 10
	}

	return acc, true, nil
}

const maxShiftMargin = 1_000_000_000

func allASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
