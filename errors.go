package discord

import (
	"errors"
	"fmt"
	"time"
)

// Sentinel errors returned directly or wrapped by typed errors in this package.
// Callers match them with [errors.Is].
var (
	// ErrMissingToken indicates that no Discord bot token was configured.
	ErrMissingToken = errors.New("discord: missing bot token")

	// ErrInvalidToken indicates that a bot token failed validation.
	ErrInvalidToken = errors.New("discord: invalid bot token")

	// ErrTokenNotSerializable indicates an attempt to marshal or unmarshal a BotToken as JSON.
	ErrTokenNotSerializable = errors.New("discord: bot token cannot be serialized to or from JSON")

	// ErrInvalidSnowflake indicates that a Discord channel, user, or application ID is not a valid snowflake.
	ErrInvalidSnowflake = errors.New("discord: invalid snowflake ID")

	// ErrInvalidEndpoint indicates that a Discord REST API base URI is invalid or uses an unsafe scheme or component.
	ErrInvalidEndpoint = errors.New("discord: invalid API endpoint")

	// ErrInvalidGatewayEndpoint indicates that a configured or discovered WebSocket gateway URI is invalid or disallowed.
	ErrInvalidGatewayEndpoint = errors.New("discord: invalid gateway endpoint")

	// ErrHTTP indicates that Discord returned a non-2xx HTTP status code.
	//
	// PHP equivalent: CouldNotSendNotification::serviceRespondedWithAnHttpError().
	ErrHTTP = errors.New("discord: HTTP error")

	// ErrAPI indicates that Discord returned a 2xx JSON response containing a positive error code.
	//
	// PHP equivalent: CouldNotSendNotification::serviceRespondedWithAnApiError().
	ErrAPI = errors.New("discord: API error")

	// ErrCommunication indicates a network, TLS, timeout, or redirect failure while communicating with Discord.
	//
	// PHP equivalent: CouldNotSendNotification::serviceCommunicationError().
	ErrCommunication = errors.New("discord: communication error")

	// ErrResponseTooLarge indicates that a Discord HTTP response exceeded MaxResponseBytes.
	ErrResponseTooLarge = errors.New("discord: response exceeded size limit")

	// ErrInvalidResponse indicates that Discord returned malformed JSON or an unexpected response structure.
	ErrInvalidResponse = errors.New("discord: invalid response")

	// ErrGateway indicates that the Discord WebSocket gateway handshake failed or rejected identification.
	ErrGateway = errors.New("discord: gateway error")

	// ErrSerialization indicates that encoding a Discord request payload failed.
	ErrSerialization = errors.New("discord: payload serialization error")
)

// ValidationError reports a local input validation failure before any network
// request is sent. It never echoes secret values or rejected URLs.
type ValidationError struct {
	Sentinel error
	Message  string
}

// Error returns the validation error message.
func (e *ValidationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Sentinel != nil {
		return e.Sentinel.Error()
	}
	return "discord: validation error"
}

// Unwrap returns the underlying sentinel error.
func (e *ValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Sentinel
}

// Permanent reports true so queued Laravel notifications do not retry local
// validation failures.
func (*ValidationError) Permanent() bool {
	return true
}

// EndpointError reports why a Discord REST API or gateway URI was rejected.
// It never echoes the rejected URI because a refused URI may contain userinfo
// or credentials.
type EndpointError struct {
	Sentinel error
	Reason   string
}

// Error returns the fixed validation reason without echoing the URI.
func (e *EndpointError) Error() string {
	if e == nil {
		return ""
	}
	prefix := "Invalid Discord API base URI"
	if errors.Is(e.Sentinel, ErrInvalidGatewayEndpoint) {
		prefix = "Invalid Discord gateway URI"
	}
	if e.Reason == "" {
		return prefix + "."
	}
	return fmt.Sprintf("%s: %s.", prefix, e.Reason)
}

// Unwrap returns the underlying sentinel error ([ErrInvalidEndpoint] or [ErrInvalidGatewayEndpoint]).
func (e *EndpointError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Sentinel != nil {
		return e.Sentinel
	}
	return ErrInvalidEndpoint
}

// Permanent reports true so queued notifications do not retry invalid endpoints.
func (*EndpointError) Permanent() bool {
	return true
}

// HTTPError reports a non-2xx HTTP status returned by the Discord REST API.
//
// PHP equivalent: CouldNotSendNotification::serviceRespondedWithAnHttpError().
type HTTPError struct {
	Status        int
	Message       string
	APICode       *int64
	RetryAfter    time.Duration
	HasRetryAfter bool
}

// Error formats the HTTP error matching PHP's CouldNotSendNotification message:
// "Discord responded with an HTTP error: <status>" or
// "Discord responded with an HTTP error: <status>: <message>".
func (e *HTTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("Discord responded with an HTTP error: %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("Discord responded with an HTTP error: %d", e.Status)
}

// Unwrap returns [ErrHTTP].
func (*HTTPError) Unwrap() error {
	return ErrHTTP
}

// Permanent reports true for non-retryable 4xx HTTP errors (all 4xx except
// 408 Request Timeout and 429 Too Many Requests).
func (e *HTTPError) Permanent() bool {
	if e == nil {
		return false
	}
	return e.Status >= 400 && e.Status < 500 && e.Status != 408 && e.Status != 429
}

// APIError reports a positive Discord error code returned inside a 2xx JSON body.
//
// PHP equivalent: CouldNotSendNotification::serviceRespondedWithAnApiError().
type APIError struct {
	Code    int64
	Message string
}

// Error formats the API error matching PHP's CouldNotSendNotification message:
// "Discord responded with an API error: <code>: <message>".
func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("Discord responded with an API error: %d: %s", e.Code, e.Message)
}

// Unwrap returns [ErrAPI].
func (*APIError) Unwrap() error {
	return ErrAPI
}

// Permanent reports true so queued notifications do not retry permanent Discord API errors.
func (*APIError) Permanent() bool {
	return true
}

// CommunicationError reports a transport, TLS, timeout, or redirect error while
// communicating with Discord. Its message never contains bot tokens or raw peer URLs.
//
// PHP equivalent: CouldNotSendNotification::serviceCommunicationError().
type CommunicationError struct {
	Message string
}

// Error formats the communication error without exposing secrets.
func (e *CommunicationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return "Communication with Discord failed: transport error (details withheld)"
	}
	return fmt.Sprintf("Communication with Discord failed: %s", e.Message)
}

// Unwrap returns [ErrCommunication].
func (*CommunicationError) Unwrap() error {
	return ErrCommunication
}

// ResponseError reports a malformed, non-object, or oversized reply from the
// Discord REST API peer. It never echoes raw untrusted response bytes.
type ResponseError struct {
	Sentinel error
	Message  string
	Limit    int
}

// Error returns a concise description of the unusable reply.
func (e *ResponseError) Error() string {
	if e == nil {
		return ""
	}
	if errors.Is(e.Sentinel, ErrResponseTooLarge) && e.Limit > 0 {
		return fmt.Sprintf("Discord response exceeded the %d-byte limit.", e.Limit)
	}
	if e.Message != "" {
		return fmt.Sprintf("Discord returned an invalid response: %s", e.Message)
	}
	if e.Sentinel != nil {
		return e.Sentinel.Error()
	}
	return "Discord returned an invalid response"
}

// Unwrap returns [ErrInvalidResponse] or [ErrResponseTooLarge].
func (e *ResponseError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Sentinel != nil {
		return e.Sentinel
	}
	return ErrInvalidResponse
}

// GatewayError reports a failed Discord WebSocket gateway handshake or rejection.
// It never echoes raw untrusted gateway frames or close reason strings.
type GatewayError struct {
	Message      string
	CloseCode    uint16
	HasCloseCode bool
}

// Error formats the gateway failure message without exposing secrets.
func (e *GatewayError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("Discord gateway identify failed: %s", e.Message)
	}
	if e.HasCloseCode {
		return fmt.Sprintf("Discord gateway identify failed: gateway closed connection with code %d", e.CloseCode)
	}
	return "Discord gateway identify failed"
}

// Unwrap returns [ErrGateway].
func (*GatewayError) Unwrap() error {
	return ErrGateway
}
