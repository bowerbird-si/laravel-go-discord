package discord

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxTokenLen = 256

	// Redacted is the placeholder substituted whenever a bot token is redacted from a string.
	Redacted = "[redacted]"

	// WithheldDescription is the safe diagnostic used when a peer-supplied error
	// description is unrecognized or contains credential-like text.
	WithheldDescription = "error description withheld"

	withheldTransportDescription = "transport error (details withheld)"
	withheldGatewayDescription   = "unexpected gateway response (details withheld)"

	redactedTokenStr = "BotToken([redacted])"
	redactedEmptyStr = "BotToken(<empty>)"
)

// allowedPeerMessages is the explicit allowlist of recognized harmless Discord
// REST API error descriptions preserved in HTTPError and APIError when no
// token overlap or control characters are present.
//
// Any peer message outside this allowlist fails closed to WithheldDescription
// so a hostile peer cannot exfiltrate split or encoded credentials through
// error diagnostics.
var allowedPeerMessages = map[string]struct{}{
	"401: unauthorized":                         {},
	"404: not found":                            {},
	"405: method not allowed":                   {},
	"bad gateway":                               {},
	"bad request":                               {},
	"cannot execute action on a dm channel":     {},
	"cannot execute action on a system message": {},
	"cannot send an empty message":              {},
	"cannot send messages to this user":         {},
	"forbidden":                                 {},
	"gateway timeout":                           {},
	"internal server error":                     {},
	"invalid form body":                         {},
	"invalid oauth2 access token":               {},
	"maximum number of components reached":      {},
	"maximum number of embeds reached":          {},
	"message content is too long":               {},
	"missing access":                            {},
	"missing permissions":                       {},
	"not found":                                 {},
	"service unavailable":                       {},
	"the resource is being rate limited.":       {},
	"too many requests":                         {},
	"unauthorized":                              {},
	"unknown account":                           {},
	"unknown application":                       {},
	"unknown channel":                           {},
	"unknown guild":                             {},
	"unknown integration":                       {},
	"unknown member":                            {},
	"unknown message":                           {},
	"unknown role":                              {},
	"unknown user":                              {},
	"unknown webhook":                           {},
	"you are being rate limited.":               {},
}

// allowedTransportMessages is the explicit allowlist of recognized fixed local
// transport diagnostics preserved by SanitizeTransportMessage.
var allowedTransportMessages = map[string]struct{}{
	"connection refused":                                         {},
	"connection to discord failed":                               {},
	"connection to discord gateway failed":                       {},
	"disallowed discord gateway scheme":                          {},
	"discord gateway closed the connection before replying":      {},
	"discord gateway closed the connection without replying":     {},
	"discord gateway sent an unexpected non-text frame":          {},
	"discord gateway websocket error":                            {},
	"failed configuring tls for gateway":                         {},
	"failed reading discord response body":                       {},
	"gateway frame exceeded size limit":                          {},
	"gateway identify canceled":                                  {},
	"gateway identify timed out":                                 {},
	"gateway sent too many control frames before replying":       {},
	"gateway tls handshake timed out":                            {},
	"gateway url missing host":                                   {},
	"gateway url missing port":                                   {},
	"http transport error":                                       {},
	"invalid discord gateway url":                                {},
	"invalid gateway tls server name":                            {},
	"no no-proxy http client configured for loopback endpoint":   {},
	"request timed out":                                          {},
	"request url does not match the configured discord endpoint": {},
	"unexpected gateway redirect rejected":                       {},
	"unexpected redirect rejected":                               {},
	"unexpected transport failure":                               {},
	"unsupported http method for discord api":                    {},
}

// BotToken wraps a validated Discord bot token and prevents accidental leakage
// in logs, fmt verbs (%v, %+v, %#v, %s, %q), slog records, text marshaling,
// and JSON serialization.
//
// Call [BotToken.ExposeSecret] only when constructing an outbound HTTP
// Authorization header or Discord Gateway OP 2 Identify frame.
type BotToken struct {
	secret string
}

// NewBotToken validates raw and returns a [BotToken].
//
// Accepts non-empty ASCII tokens up to 256 bytes consisting only of letters,
// digits, '.', '_', '-', ':', and '='. Rejects empty/whitespace-only values
// (with [ErrMissingToken]), oversized tokens, control characters, whitespace,
// slashes, quotes, and ".." (with [ErrInvalidToken]). Validation errors never
// echo raw.
func NewBotToken(raw string) (BotToken, error) {
	if err := validateToken(raw); err != nil {
		return BotToken{}, err
	}
	return BotToken{secret: raw}, nil
}

func validateToken(token string) error {
	if strings.TrimSpace(token) == "" {
		return &ValidationError{
			Sentinel: ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	if len(token) > maxTokenLen {
		return &ValidationError{
			Sentinel: ErrInvalidToken,
			Message:  "Invalid Discord bot token: token exceeds 256 bytes.",
		}
	}
	for i := range len(token) {
		b := token[i]
		valid := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '.' || b == '_' || b == '-' || b == ':' || b == '='
		if !valid {
			return &ValidationError{
				Sentinel: ErrInvalidToken,
				Message:  "Invalid Discord bot token: token may only contain ASCII letters, digits, '.', '_', '-', ':' and '='.",
			}
		}
	}
	if strings.Contains(token, "..") {
		return &ValidationError{
			Sentinel: ErrInvalidToken,
			Message:  "Invalid Discord bot token: token must not contain '..'.",
		}
	}
	return nil
}

// IsZero reports whether t holds no bot token.
func (t BotToken) IsZero() bool {
	return t.secret == ""
}

// ExposeSecret returns the raw bot token string for outbound request
// construction. Callers must never log or include the returned value in errors.
func (t BotToken) ExposeSecret() string {
	return t.secret
}

// Equal compares two BotToken values using constant-time byte comparison when
// their lengths match (tokens of different lengths return false immediately).
func (t BotToken) Equal(other BotToken) bool {
	if len(t.secret) != len(other.secret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(t.secret), []byte(other.secret)) == 1
}

// String returns a redacted placeholder instead of the token.
func (t BotToken) String() string {
	if t.secret == "" {
		return redactedEmptyStr
	}
	return redactedTokenStr
}

// GoString returns a redacted placeholder for %#v formatting.
func (t BotToken) GoString() string {
	return t.String()
}

// Format writes the redacted placeholder for every fmt verb (%v, %+v, %#v, %s, %q).
func (t BotToken) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(t.String()))
}

// LogValue implements [slog.LogValuer] with the token redacted.
func (t BotToken) LogValue() slog.Value {
	return slog.StringValue(t.String())
}

// MarshalText implements [encoding.TextMarshaler] with the token redacted.
func (t BotToken) MarshalText() ([]byte, error) {
	return []byte(t.String()), nil
}

// MarshalJSON refuses to serialize a [BotToken] into JSON so credentials
// cannot leak into queued notification payloads or structured logs.
func (BotToken) MarshalJSON() ([]byte, error) {
	return nil, ErrTokenNotSerializable
}

// UnmarshalJSON refuses to deserialize a [BotToken] from JSON.
func (*BotToken) UnmarshalJSON([]byte) error {
	return ErrTokenNotSerializable
}

// RedactToken replaces exact occurrences of token and any three-segment Discord
// bot token shape in text with [Redacted].
//
// Fails closed to [Redacted] whenever percent-bearing input decodes to text
// containing token (case-insensitively) or a three-segment Discord token shape,
// or when a case-insensitive copy of token remains after exact replacement.
func RedactToken(text, token string) string {
	if strings.ContainsRune(text, '%') {
		decoded := percentDecodeLossy(text)
		if (token != "" && (strings.Contains(decoded, token) || strings.Contains(strings.ToLower(decoded), strings.ToLower(token)))) ||
			containsDiscordTokenShape(decoded) {
			return Redacted
		}
	}

	out := redactDiscordTokenShapes(text)
	if token == "" {
		return out
	}

	out = strings.ReplaceAll(out, token, Redacted)
	if strings.Contains(strings.ToLower(out), strings.ToLower(token)) {
		return Redacted
	}
	return out
}

// SanitizePeerMessage sanitizes an untrusted peer-supplied Discord REST API
// error description fail-closed.
//
// Preserves only recognized harmless Discord REST descriptions (matched
// case-insensitively against an explicit allowlist after checking length
// bounds, absence of control characters, '%', URLs, "authorization", Discord
// token shapes, and overlap with token). Every unrecognized or suspicious
// string returns [WithheldDescription].
func SanitizePeerMessage(raw, token string) string {
	if raw == "" || len(raw) > 256 || hasControlRune(raw) || strings.ContainsRune(raw, '%') {
		return WithheldDescription
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "ws://") ||
		strings.Contains(lower, "wss://") ||
		strings.Contains(lower, "authorization") ||
		containsDiscordTokenShape(raw) ||
		containsTokenFragment(raw, token) {
		return WithheldDescription
	}
	if _, ok := allowedPeerMessages[lower]; ok {
		return raw
	}
	return WithheldDescription
}

// SanitizeTransportMessage sanitizes transport error text fail-closed.
//
// Preserves only recognized fixed local transport diagnostics (without
// credential overlap) and replaces any other string with
// "transport error (details withheld)".
func SanitizeTransportMessage(raw, token string) string {
	if raw == "" || len(raw) > 256 || hasControlRune(raw) || strings.ContainsRune(raw, '%') {
		return withheldTransportDescription
	}
	lower := strings.ToLower(raw)
	if containsTokenFragment(raw, token) || containsDiscordTokenShape(raw) {
		return withheldTransportDescription
	}
	if _, ok := allowedTransportMessages[lower]; ok {
		return raw
	}
	return withheldTransportDescription
}

// SanitizeGatewayError produces a safe diagnostic for an unexpected Discord
// WebSocket gateway frame.
//
// Enforces [MaxGatewayFrameBytes] before JSON parsing and never echoes raw
// untrusted WebSocket payload text so a hostile or misconfigured gateway cannot
// reflect the bot token or inject terminal escape sequences into console output.
func SanitizeGatewayError(raw, token string) string {
	if len(raw) > MaxGatewayFrameBytes {
		return withheldGatewayDescription
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return withheldGatewayDescription
	}
	rawOp, ok := obj["op"]
	if !ok {
		return withheldGatewayDescription
	}
	op, ok := parseStrictInt64(rawOp)
	if !ok || op < 0 || op > 4999 {
		return withheldGatewayDescription
	}
	opStr := strconv.FormatInt(op, 10)
	if tokenOverlapsCode(opStr, token) {
		return withheldGatewayDescription
	}
	return fmt.Sprintf("unexpected gateway opcode %d", op)
}

// SanitizeGatewayCloseCode validates that a gateway close code does not overlap
// the active bot token before callers include it in diagnostics or structured
// errors.
func SanitizeGatewayCloseCode(code uint16, token string) (uint16, bool) {
	codeStr := strconv.Itoa(int(code))
	if tokenOverlapsCode(codeStr, token) {
		return 0, false
	}
	return code, true
}

func tokenOverlapsCode(codeStr, token string) bool {
	if token == "" {
		return false
	}
	tLower := strings.ToLower(token)
	if strings.EqualFold(codeStr, token) {
		return true
	}
	if len(codeStr) >= 4 && strings.Contains(tLower, codeStr) {
		return true
	}
	return containsTokenFragment(codeStr, token)
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func hasWhitespaceOrControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// containsDotSegment reports whether raw contains any raw or percent-encoded
// "." or ".." path segment (splitting on '/' and '\') in its path portion
// before URL normalization.
func containsDotSegment(raw string) bool {
	afterScheme := raw
	if idx := strings.Index(raw, "://"); idx >= 0 {
		afterScheme = raw[idx+3:]
	}
	beforeQF := afterScheme
	if idx := strings.IndexAny(afterScheme, "?#"); idx >= 0 {
		beforeQF = afterScheme[:idx]
	}
	pathIdx := strings.IndexAny(beforeQF, `/\`)
	if pathIdx < 0 {
		return false
	}
	pathPart := beforeQF[pathIdx+1:]
	for _, seg := range strings.FieldsFunc(pathPart, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return true
		}
		decoded := percentDecodeLossy(seg)
		if decoded == "." || decoded == ".." {
			return true
		}
		for _, sub := range strings.FieldsFunc(decoded, func(r rune) bool { return r == '/' || r == '\\' }) {
			if sub == "." || sub == ".." {
				return true
			}
		}
	}
	return false
}

func containsTokenFragment(haystack, token string) bool {
	if token == "" {
		return false
	}
	hLower := strings.ToLower(haystack)
	tLower := strings.ToLower(token)
	if strings.Contains(hLower, tLower) {
		return true
	}
	for _, part := range strings.Split(tLower, ".") {
		if len(part) >= 6 && strings.Contains(hLower, part) {
			return true
		}
	}
	for _, part := range strings.Split(tLower, ":") {
		if len(part) >= 6 && strings.Contains(hLower, part) {
			return true
		}
	}
	if len(tLower) >= 8 {
		for start := 0; start+8 <= len(tLower); start += 4 {
			if strings.Contains(hLower, tLower[start:start+8]) {
				return true
			}
		}
	}
	return false
}

func containsDiscordTokenShape(text string) bool {
	i := 0
	for i < len(text) {
		if isTokenByte(text[i]) {
			start := i
			for i < len(text) && isTokenByte(text[i]) {
				i++
			}
			if hasDiscordTokenTriplet(text[start:i]) {
				return true
			}
		} else {
			i++
		}
	}
	return false
}

func redactDiscordTokenShapes(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	i := 0
	for i < len(text) {
		if isTokenByte(text[i]) {
			start := i
			for i < len(text) && isTokenByte(text[i]) {
				i++
			}
			redactTokenRun(text[start:i], &out)
		} else {
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String()
}

func isTokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '-'
}

func hasDiscordTokenTriplet(run string) bool {
	parts := strings.Split(run, ".")
	if len(parts) < 3 {
		return false
	}
	for idx := 0; idx+2 < len(parts); idx++ {
		if isDiscordTokenTriplet(parts[idx], parts[idx+1], parts[idx+2]) {
			return true
		}
	}
	return false
}

func redactTokenRun(run string, out *strings.Builder) {
	parts := strings.Split(run, ".")
	if len(parts) < 3 {
		out.WriteString(run)
		return
	}
	i := 0
	for i < len(parts) {
		if i > 0 {
			out.WriteByte('.')
		}
		if i+2 < len(parts) && isDiscordTokenTriplet(parts[i], parts[i+1], parts[i+2]) {
			out.WriteString(Redacted)
			i += 3
		} else {
			out.WriteString(parts[i])
			i++
		}
	}
}

// isDiscordTokenTriplet detects standard Discord three-part bot token shapes:
// <base64url >= 18>.<base64url >= 4>.<base64url >= 16>.
func isDiscordTokenTriplet(p1, p2, p3 string) bool {
	return len(p1) >= 18 && len(p2) >= 4 && len(p3) >= 16 &&
		isTokenSegment(p1) && isTokenSegment(p2) && isTokenSegment(p3)
}

func isTokenSegment(seg string) bool {
	for i := range len(seg) {
		b := seg[i]
		ok := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '_' || b == '-'
		if !ok {
			return false
		}
	}
	return true
}

func percentDecodeLossy(input string) string {
	var out []byte
	out = make([]byte, 0, len(input))
	for i := 0; i < len(input); {
		if input[i] == '%' && i+2 < len(input) {
			hi, ok1 := hexVal(input[i+1])
			lo, ok2 := hexVal(input[i+2])
			if ok1 && ok2 {
				out = append(out, (hi<<4)|lo)
				i += 3
				continue
			}
		}
		out = append(out, input[i])
		i++
	}
	return string(out)
}

func hexVal(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}
