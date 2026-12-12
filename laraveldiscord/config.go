package laraveldiscord

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-discord"
)

// Config holds the Laravel for Go Discord settings. [New] reads DISCORD_*
// variables from the environment first, then applies any configure callbacks
// passed in code.
//
// PHP equivalent: config('services.discord.token').
//
// String, GoString, Format, LogValue, MarshalText, and MarshalJSON redact the
// bot token and custom endpoint/gateway paths so secrets never appear in logs
// or panic dumps.
type Config struct {
	// Token is the Discord bot token (DISCORD_BOT_TOKEN, falling back to
	// DISCORD_TOKEN when unset or blank). Prefer [Config.SetToken] when
	// configuring from a raw string in code.
	Token discord.BotToken

	// BaseURI overrides the Discord REST API base URI (DISCORD_BASE_URI,
	// default [discord.DefaultBaseURI]). Must be https, or http on a numeric
	// loopback IP.
	BaseURI string

	// GatewayURL overrides the fallback Discord WebSocket gateway URI
	// (DISCORD_GATEWAY_URL, default [discord.DefaultGatewayURI]). Must be wss,
	// or ws on a numeric loopback IP.
	GatewayURL string

	// Timeout bounds one Discord HTTP request or gateway handshake
	// (DISCORD_TIMEOUT, default 30s). Accepts Go durations (e.g. "30s") or
	// positive integer seconds ("30").
	Timeout time.Duration

	// ConnectTimeout bounds TCP/TLS connection establishment
	// (DISCORD_CONNECT_TIMEOUT, default 10s). Accepts Go durations or positive
	// integer seconds.
	ConnectTimeout time.Duration

	// HTTPClient overrides the HTTP client used by the generated
	// [*discord.Client] (with redirects always disabled).
	HTTPClient *http.Client

	// GatewayTransport overrides the [discord.GatewayTransport] used by the
	// generated [*discord.Client] (defaults to [discord.WebSocketGatewayTransport]).
	GatewayTransport discord.GatewayTransport

	// Sender replaces the [discord.Sender] installed in [*Service] (for example
	// a custom sender or [*discordtest.Fake] in tests). Test fakes are refused
	// in APP_ENV=production.
	Sender discord.Sender

	// QueueConnection configures the default queue connection for queued
	// deliveries on [Channel]. Empty uses the application's default connection.
	QueueConnection string

	// Queue configures the default queue name for queued deliveries on [Channel].
	// Empty uses the connection's default queue.
	Queue string

	envErr error
}

func defaultConfig() Config {
	return Config{
		BaseURI:        discord.DefaultBaseURI,
		GatewayURL:     discord.DefaultGatewayURI,
		Timeout:        discord.DefaultTimeout,
		ConnectTimeout: discord.DefaultConnectTimeout,
	}
}

// SetToken validates raw and assigns [Config.Token]. Invalid token errors are
// recorded on c without echoing raw and returned during [Package.Register].
func (c *Config) SetToken(raw string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		c.Token = discord.BotToken{}
		return
	}
	tok, err := discord.NewBotToken(trimmed)
	if err != nil {
		c.envErr = errors.Join(c.envErr, fmt.Errorf("DISCORD_BOT_TOKEN: %w", err))
		return
	}
	c.Token = tok
}

func (c *Config) readFrom(env *config.Env) {
	if env == nil {
		return
	}
	// Read secrets with raw Lookup so typed env parsers can never echo tokens.
	rawToken := ""
	if v, ok := env.Lookup("DISCORD_BOT_TOKEN"); ok && strings.TrimSpace(v) != "" {
		rawToken = strings.TrimSpace(v)
	} else if v, ok := env.Lookup("DISCORD_TOKEN"); ok && strings.TrimSpace(v) != "" {
		rawToken = strings.TrimSpace(v)
	}
	if rawToken != "" {
		tok, err := discord.NewBotToken(rawToken)
		if err != nil {
			c.envErr = errors.Join(c.envErr, fmt.Errorf("DISCORD_BOT_TOKEN: %w", err))
		} else {
			c.Token = tok
		}
	}

	if raw, ok := env.Lookup("DISCORD_BASE_URI"); ok && strings.TrimSpace(raw) != "" {
		c.BaseURI = strings.TrimSpace(raw)
	}

	if raw, ok := env.Lookup("DISCORD_GATEWAY_URL"); ok && strings.TrimSpace(raw) != "" {
		c.GatewayURL = strings.TrimSpace(raw)
	}

	if raw, ok := env.Lookup("DISCORD_TIMEOUT"); ok && strings.TrimSpace(raw) != "" {
		d, err := parsePositiveTimeout(raw)
		if err != nil {
			c.envErr = errors.Join(c.envErr, fmt.Errorf("DISCORD_TIMEOUT: %w", err))
		} else {
			c.Timeout = d
		}
	}

	if raw, ok := env.Lookup("DISCORD_CONNECT_TIMEOUT"); ok && strings.TrimSpace(raw) != "" {
		d, err := parsePositiveTimeout(raw)
		if err != nil {
			c.envErr = errors.Join(c.envErr, fmt.Errorf("DISCORD_CONNECT_TIMEOUT: %w", err))
		} else {
			c.ConnectTimeout = d
		}
	}
}

func parsePositiveTimeout(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if secs, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if secs <= 0 {
			return 0, errors.New("must be above zero")
		}
		d := time.Duration(secs) * time.Second
		if d/time.Second != time.Duration(secs) {
			return 0, errors.New("duration overflows")
		}
		return d, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0, errors.New("must be a positive duration above zero (such as 30s or 30)")
	}
	return d, nil
}

func (c Config) baseURISummary() string {
	ep, err := discord.ParseEndpoint(c.BaseURI)
	if err != nil {
		return "[invalid]"
	}
	return ep.SafeSummary()
}

func (c Config) gatewaySummary() string {
	gw, err := discord.ParseGatewayEndpoint(c.GatewayURL)
	if err != nil {
		return "[invalid]"
	}
	return gw.SafeSummary()
}

// String formats c without exposing the bot token or custom URL paths.
func (c Config) String() string {
	return fmt.Sprintf(
		"laraveldiscord.Config{token:%s, base_uri:%s, gateway_url:%s, timeout:%s, connect_timeout:%s}",
		c.Token.String(),
		c.baseURISummary(),
		c.gatewaySummary(),
		c.Timeout,
		c.ConnectTimeout,
	)
}

// GoString formats c safely without revealing secrets.
func (c Config) GoString() string { return c.String() }

// Format writes the redacted config summary for every fmt verb.
func (c Config) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.String())) }

// LogValue implements [slog.LogValuer] with all secrets redacted.
func (c Config) LogValue() slog.Value { return slog.StringValue(c.String()) }

// MarshalText implements [encoding.TextMarshaler] with secrets redacted.
func (c Config) MarshalText() ([]byte, error) { return []byte(c.String()), nil }

// MarshalJSON implements [json.Marshaler] with secrets redacted.
func (c Config) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }
