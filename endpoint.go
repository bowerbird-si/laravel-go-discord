package discord

import (
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const (
	// DefaultBaseURI is the production Discord REST API base URI.
	DefaultBaseURI = "https://discord.com/api"

	// DefaultGatewayURI is the default Discord WebSocket gateway URI.
	DefaultGatewayURI = "wss://gateway.discord.gg"

	// MaxResponseBytes is the maximum HTTP response body size accepted from Discord (1 MiB).
	MaxResponseBytes = 1 << 20

	// MaxGatewayFrameBytes is the maximum WebSocket frame or reassembled text message size (64 KiB).
	MaxGatewayFrameBytes = 64 * 1024

	// MaxHandshakeHeaderBytes is the maximum WebSocket HTTP/1.1 upgrade response header block size (8 KiB).
	MaxHandshakeHeaderBytes = 8 * 1024
)

// Endpoint is a validated Discord REST API base URI.
//
// Permits https:// to any host, or http:// strictly on numeric loopback IP
// literals (127.0.0.0/8 or ::1 with no IPv6 zone) for local mock servers.
// Hostnames such as "localhost" are rejected over plain http. Userinfo, query
// strings, fragments, whitespace, control characters, and raw or
// percent-encoded "." / ".." path segments are always rejected.
//
// String, GoString, Format, and LogValue print only scheme://host[:port],
// omitting any custom path prefix.
type Endpoint struct {
	baseURI          string
	safeSummary      string
	scheme           string
	host             string
	effectivePort    uint16
	basePath         string
	isDefaultDiscord bool
	isLoopbackHTTP   bool
}

// DefaultEndpoint returns [Endpoint] configured for [DefaultBaseURI].
func DefaultEndpoint() Endpoint {
	return Endpoint{
		baseURI:          DefaultBaseURI,
		safeSummary:      "https://discord.com",
		scheme:           "https",
		host:             "discord.com",
		effectivePort:    443,
		basePath:         "/api",
		isDefaultDiscord: true,
		isLoopbackHTTP:   false,
	}
}

// ParseEndpoint validates raw and returns a canonical [Endpoint] with trailing
// slashes trimmed. Error messages never echo raw.
func ParseEndpoint(raw string) (Endpoint, error) {
	if raw == "" || hasWhitespaceOrControlRune(raw) {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must not be empty or contain whitespace or control characters",
		}
	}
	schemePart, rest, hasSep := strings.Cut(raw, "://")
	if !hasSep {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must include a `://` scheme separator",
		}
	}
	if schemePart == "" || rest == "" || strings.HasPrefix(rest, "/") {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it is not a valid URL",
		}
	}
	if containsDotSegment(raw) {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must not contain '.' or '..' path segments",
		}
	}

	trimmed := strings.TrimRight(raw, "/")
	u, err := url.Parse(trimmed)
	if err != nil {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it is not a valid URL",
		}
	}
	if u.User != nil {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must not contain userinfo",
		}
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsRune(trimmed, '#') {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must not contain a query string or fragment",
		}
	}

	scheme := strings.ToLower(u.Scheme)
	hostname := u.Hostname()
	if hostname == "" {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must include a host",
		}
	}
	if strings.ContainsRune(hostname, '%') {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it must not contain an IPv6 zone identifier",
		}
	}
	if !isValidASCIIHostname(hostname) {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "host must be a valid ASCII hostname or IP address",
		}
	}
	portNum, explicitPort, err := parsePortForScheme(u.Port(), scheme)
	if err != nil {
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "it contains an invalid port",
		}
	}

	var isDefaultDiscord bool
	var isLoopbackHTTP bool
	switch scheme {
	case "https":
		isDefaultDiscord = isDiscordRESTDomain(hostname)
	case "http":
		if !isNumericLoopbackHost(hostname) {
			return Endpoint{}, &EndpointError{
				Sentinel: ErrInvalidEndpoint,
				Reason:   "plain http is only allowed on numeric loopback addresses (127.0.0.0/8 or ::1)",
			}
		}
		isLoopbackHTTP = true
	default:
		return Endpoint{}, &EndpointError{
			Sentinel: ErrInvalidEndpoint,
			Reason:   "scheme must be https (or http on numeric loopback)",
		}
	}

	normalizedHost := strings.ToLower(hostname)
	formattedHost := formatHostPort(normalizedHost, portNum, explicitPort, defaultPortForScheme(scheme))
	safeSummary := scheme + "://" + formattedHost

	basePath := strings.TrimRight(u.EscapedPath(), "/")
	canonical := safeSummary + basePath

	return Endpoint{
		baseURI:          canonical,
		safeSummary:      safeSummary,
		scheme:           scheme,
		host:             normalizedHost,
		effectivePort:    portNum,
		basePath:         basePath,
		isDefaultDiscord: isDefaultDiscord,
		isLoopbackHTTP:   isLoopbackHTTP,
	}, nil
}

// BaseURI returns the canonical normalized base URI without a trailing slash.
func (e Endpoint) BaseURI() string {
	if e.baseURI == "" {
		return DefaultBaseURI
	}
	return e.baseURI
}

// SafeSummary returns scheme://host[:port], omitting any custom path prefix.
func (e Endpoint) SafeSummary() string {
	if e.safeSummary == "" {
		return "https://discord.com"
	}
	return e.safeSummary
}

// IsDefaultDiscordHost reports whether e targets https://discord.com or
// discordapp.com (including subdomains and a single trailing DNS root dot).
func (e Endpoint) IsDefaultDiscordHost() bool {
	if e.baseURI == "" {
		return true
	}
	return e.isDefaultDiscord
}

// IsLoopbackHTTP reports whether e uses plain http:// on a numeric loopback IP.
func (e Endpoint) IsLoopbackHTTP() bool {
	return e.isLoopbackHTTP
}

// MatchesRequestURL verifies that requestURL targets this exact endpoint (same
// scheme, host, effective port, base path prefix, no userinfo/query/fragment or
// raw/percent-encoded dot segments) and one of the known Discord REST paths:
// channels/<snowflake>/messages, users/@me/channels, or gateway.
func (e Endpoint) MatchesRequestURL(requestURL string) bool {
	if e.baseURI == "" {
		e = DefaultEndpoint()
	}
	if requestURL == "" || hasWhitespaceOrControlRune(requestURL) || containsDotSegment(requestURL) {
		return false
	}
	req, err := url.Parse(requestURL)
	if err != nil {
		return false
	}
	if req.User != nil || req.RawQuery != "" || req.ForceQuery || req.Fragment != "" || strings.ContainsRune(requestURL, '#') {
		return false
	}
	reqScheme := strings.ToLower(req.Scheme)
	origHost := req.Hostname()
	if strings.ContainsRune(origHost, '%') || !isValidASCIIHostname(origHost) {
		return false
	}
	reqHost := strings.ToLower(origHost)
	reqPort, _, err := parsePortForScheme(req.Port(), reqScheme)
	if err != nil {
		return false
	}
	if reqScheme != e.scheme || reqHost != e.host || reqPort != e.effectivePort {
		return false
	}

	reqPath := req.EscapedPath()
	rest, ok := strings.CutPrefix(reqPath, e.basePath)
	if !ok {
		return false
	}
	relative, ok := strings.CutPrefix(rest, "/")
	if !ok {
		return false
	}
	return isAllowedDiscordPath(relative)
}

// String returns [Endpoint.SafeSummary].
func (e Endpoint) String() string { return e.SafeSummary() }

// GoString returns [Endpoint.SafeSummary].
func (e Endpoint) GoString() string { return e.SafeSummary() }

// Format writes [Endpoint.SafeSummary] for every fmt verb.
func (e Endpoint) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(e.SafeSummary())) }

// LogValue implements [slog.LogValuer] with custom path segments omitted.
func (e Endpoint) LogValue() slog.Value { return slog.StringValue(e.SafeSummary()) }

// GatewayEndpoint is a validated Discord WebSocket gateway URI.
//
// Permits wss:// to any host, or ws:// strictly on numeric loopback IP
// literals (127.0.0.0/8 or ::1 with no IPv6 zone) for local mock servers.
// Rejects userinfo, fragments, whitespace, control characters, and raw or
// percent-encoded "." / ".." path segments.
//
// String, GoString, Format, LogValue, and SafeSummary print only
// scheme://host[:port].
type GatewayEndpoint struct {
	uri           string
	safeSummary   string
	scheme        string
	host          string
	effectivePort uint16
	isLoopbackWS  bool
}

// DefaultGatewayEndpoint returns [GatewayEndpoint] configured for [DefaultGatewayURI].
func DefaultGatewayEndpoint() GatewayEndpoint {
	return GatewayEndpoint{
		uri:           DefaultGatewayURI,
		safeSummary:   DefaultGatewayURI,
		scheme:        "wss",
		host:          "gateway.discord.gg",
		effectivePort: 443,
		isLoopbackWS:  false,
	}
}

// ParseGatewayEndpoint validates raw as a Discord WebSocket gateway URI.
// Error messages never echo raw.
func ParseGatewayEndpoint(raw string) (GatewayEndpoint, error) {
	if raw == "" || hasWhitespaceOrControlRune(raw) {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must not be empty or contain whitespace or control characters",
		}
	}
	schemePart, rest, hasSep := strings.Cut(raw, "://")
	if !hasSep {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must include a `://` scheme separator",
		}
	}
	if schemePart == "" || rest == "" || strings.HasPrefix(rest, "/") {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it is not a valid URL",
		}
	}
	if containsDotSegment(raw) {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must not contain '.' or '..' path segments",
		}
	}

	trimmed := strings.TrimRight(raw, "/")
	u, err := url.Parse(trimmed)
	if err != nil {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it is not a valid URL",
		}
	}
	if u.User != nil {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must not contain userinfo",
		}
	}
	if u.Fragment != "" || strings.ContainsRune(trimmed, '#') {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must not contain a fragment",
		}
	}
	if u.RawQuery != "" {
		for i := range len(u.RawQuery) {
			b := u.RawQuery[i]
			ok := (b >= 'a' && b <= 'z') ||
				(b >= 'A' && b <= 'Z') ||
				(b >= '0' && b <= '9') ||
				b == '=' || b == '&' || b == '_' || b == '-' || b == '.'
			if !ok {
				return GatewayEndpoint{}, &EndpointError{
					Sentinel: ErrInvalidGatewayEndpoint,
					Reason:   "query contains disallowed characters",
				}
			}
		}
	}

	scheme := strings.ToLower(u.Scheme)
	hostname := u.Hostname()
	if hostname == "" {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must include a host",
		}
	}
	if strings.ContainsRune(hostname, '%') {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it must not contain an IPv6 zone identifier",
		}
	}
	if !isValidASCIIHostname(hostname) {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "host must be a valid ASCII hostname or IP address",
		}
	}
	portNum, explicitPort, err := parsePortForScheme(u.Port(), scheme)
	if err != nil {
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "it contains an invalid port",
		}
	}

	var isLoopbackWS bool
	switch scheme {
	case "wss":
	case "ws":
		if !isNumericLoopbackHost(hostname) {
			return GatewayEndpoint{}, &EndpointError{
				Sentinel: ErrInvalidGatewayEndpoint,
				Reason:   "plain ws is only allowed on numeric loopback addresses (127.0.0.0/8 or ::1)",
			}
		}
		isLoopbackWS = true
	default:
		return GatewayEndpoint{}, &EndpointError{
			Sentinel: ErrInvalidGatewayEndpoint,
			Reason:   "scheme must be wss (or ws on numeric loopback)",
		}
	}

	normalizedHost := strings.ToLower(hostname)
	formattedHost := formatHostPort(normalizedHost, portNum, explicitPort, defaultPortForScheme(scheme))
	safeSummary := scheme + "://" + formattedHost

	canonicalPath := strings.TrimRight(u.EscapedPath(), "/")
	canonical := safeSummary + canonicalPath
	if u.RawQuery != "" {
		canonical += "?" + u.RawQuery
	}

	return GatewayEndpoint{
		uri:           canonical,
		safeSummary:   safeSummary,
		scheme:        scheme,
		host:          normalizedHost,
		effectivePort: portNum,
		isLoopbackWS:  isLoopbackWS,
	}, nil
}

// ParseDiscoveredGateway validates a gateway URL returned by GET /gateway
// against the configured REST apiEndpoint.
//
// When apiEndpoint targets Discord's production domains (discord.com,
// *.discord.com, discordapp.com, *.discordapp.com, including a single trailing
// DNS root dot), the discovered gateway MUST use wss:// on discord.gg or
// *.discord.gg so a hostile peer response cannot redirect credentials to a
// third-party host. Loopback http:// API endpoints allow ws:// or wss:// on
// numeric loopback only. Custom https:// API endpoints require wss://.
func ParseDiscoveredGateway(raw string, apiEndpoint Endpoint) (GatewayEndpoint, error) {
	gw, err := ParseGatewayEndpoint(raw)
	if err != nil {
		return GatewayEndpoint{}, err
	}

	switch {
	case apiEndpoint.IsDefaultDiscordHost():
		if gw.scheme != "wss" {
			return GatewayEndpoint{}, &EndpointError{
				Sentinel: ErrInvalidGatewayEndpoint,
				Reason:   "discovered gateway for discord.com must use wss",
			}
		}
		if !isDiscordGGDomain(gw.host) {
			return GatewayEndpoint{}, &EndpointError{
				Sentinel: ErrInvalidGatewayEndpoint,
				Reason:   "discovered gateway host must be discord.gg or a subdomain of discord.gg",
			}
		}
	case apiEndpoint.IsLoopbackHTTP():
		if !isNumericLoopbackHost(gw.host) {
			return GatewayEndpoint{}, &EndpointError{
				Sentinel: ErrInvalidGatewayEndpoint,
				Reason:   "discovered gateway for a loopback API endpoint must also target numeric loopback",
			}
		}
	default:
		if gw.scheme != "wss" {
			return GatewayEndpoint{}, &EndpointError{
				Sentinel: ErrInvalidGatewayEndpoint,
				Reason:   "discovered gateway for an https API endpoint must use wss",
			}
		}
	}

	return gw, nil
}

// URI returns the normalized canonical WebSocket gateway URI.
func (g GatewayEndpoint) URI() string {
	if g.uri == "" {
		return DefaultGatewayURI
	}
	return g.uri
}

// V10ConnectURI returns the WebSocket URI with v=10 and encoding=json enforced
// while preserving the configured path and any other query parameters.
func (g GatewayEndpoint) V10ConnectURI() string {
	raw := g.URI()
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}

	var kept []string
	if u.RawQuery != "" {
		for _, pair := range strings.Split(u.RawQuery, "&") {
			if pair == "" {
				continue
			}
			k, _, _ := strings.Cut(pair, "=")
			if strings.EqualFold(k, "v") || strings.EqualFold(k, "encoding") {
				continue
			}
			kept = append(kept, pair)
		}
	}
	kept = append(kept, "v=10", "encoding=json")

	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return u.Scheme + "://" + u.Host + path + "?" + strings.Join(kept, "&")
}

// SafeSummary returns a safe scheme://host[:port] summary suitable for logs,
// fakes, and console warnings.
func (g GatewayEndpoint) SafeSummary() string {
	if g.safeSummary == "" {
		return DefaultGatewayURI
	}
	return g.safeSummary
}

// IsLoopbackWS reports whether g targets a cleartext ws:// numeric loopback endpoint.
func (g GatewayEndpoint) IsLoopbackWS() bool {
	return g.isLoopbackWS
}

// String returns [GatewayEndpoint.SafeSummary].
func (g GatewayEndpoint) String() string { return g.SafeSummary() }

// GoString returns [GatewayEndpoint.SafeSummary].
func (g GatewayEndpoint) GoString() string { return g.SafeSummary() }

// Format writes [GatewayEndpoint.SafeSummary] for every fmt verb.
func (g GatewayEndpoint) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(g.SafeSummary())) }

// LogValue implements [slog.LogValuer] with custom path/query omitted.
func (g GatewayEndpoint) LogValue() slog.Value { return slog.StringValue(g.SafeSummary()) }

// BuildOAuthAuthorizeURL builds the Discord OAuth2 bot invite URL for a
// validated application [Snowflake] client ID.
//
// PHP equivalent: SetupCommand::handle() invite link (without PHP's stray `?&` separator).
func BuildOAuthAuthorizeURL(clientID Snowflake) string {
	return fmt.Sprintf("https://discord.com/oauth2/authorize?client_id=%s&scope=bot&permissions=0", clientID.String())
}

// IsLoopbackEndpoint reports whether rawURL uses http:// targeting a numeric
// IPv4/IPv6 loopback address (127.0.0.0/8 or ::1, without an IPv6 zone).
func IsLoopbackEndpoint(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := u.Hostname()
	if strings.ContainsRune(host, '%') {
		return false
	}
	return isNumericLoopbackHost(host)
}

func isValidASCIIHostname(host string) bool {
	if host == "" {
		return false
	}
	hasColon := false
	for i := range len(host) {
		b := host[i]
		if b >= 0x80 {
			return false
		}
		valid := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '.' || b == '-' || b == ':'
		if !valid {
			return false
		}
		if b == ':' {
			hasColon = true
		}
	}
	if hasColon {
		_, err := netip.ParseAddr(host)
		return err == nil
	}
	if strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	return true
}

func isNumericLoopbackHost(host string) bool {
	if strings.ContainsRune(host, '%') {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if addr.Zone() != "" || addr.Is4In6() {
		return false
	}
	return addr.IsLoopback()
}
func isDiscordRESTDomain(host string) bool {
	normalized := strings.TrimSuffix(strings.ToLower(host), ".")
	return normalized == "discord.com" ||
		strings.HasSuffix(normalized, ".discord.com") ||
		normalized == "discordapp.com" ||
		strings.HasSuffix(normalized, ".discordapp.com")
}

func isDiscordGGDomain(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	normalized := strings.TrimSuffix(strings.ToLower(host), ".")
	return normalized == "discord.gg" || strings.HasSuffix(normalized, ".discord.gg")
}

func isAllowedDiscordPath(relative string) bool {
	if relative == "users/@me/channels" || relative == "gateway" {
		return true
	}
	parts := strings.Split(relative, "/")
	if len(parts) != 3 || parts[0] != "channels" || parts[2] != "messages" {
		return false
	}
	_, err := ParseSnowflake(parts[1])
	return err == nil
}

func defaultPortForScheme(scheme string) uint16 {
	switch scheme {
	case "https", "wss":
		return 443
	case "http", "ws":
		return 80
	default:
		return 0
	}
}

func parsePortForScheme(portStr, scheme string) (uint16, bool, error) {
	if portStr == "" {
		return defaultPortForScheme(scheme), false, nil
	}
	n, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || n == 0 {
		return 0, false, fmt.Errorf("invalid port")
	}
	return uint16(n), true, nil
}

func formatHostPort(host string, port uint16, explicit bool, defaultPort uint16) string {
	if explicit && port != defaultPort {
		return net.JoinHostPort(host, strconv.Itoa(int(port)))
	}
	if strings.ContainsRune(host, ':') {
		return "[" + host + "]"
	}
	return host
}
