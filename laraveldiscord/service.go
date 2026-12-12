package laraveldiscord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/discordtest"
)

// Service manages the application's configured Discord Bot API sender and an
// optional testing fake.
//
// Retrieve it from an application or request context with [From]. Service is
// concurrency-safe and never prints bot tokens or custom endpoint paths.
//
// PHP equivalent: resolving NotificationChannels\Discord\Discord from the container.
type Service struct {
	env            config.Environment
	endpoint       discord.Endpoint
	defaultGateway discord.GatewayEndpoint
	token          discord.BotToken
	sender         discord.Sender
	configErr      error

	mu   sync.RWMutex
	fake *discordtest.Fake
}

// From returns the [*Service] installed on ctx's Laravel application. Like
// [laravel.ServicesOf], it panics if ctx carries no application that installed
// [Package].
func From(ctx context.Context) *Service {
	return laravel.ServicesOf[*Service](ctx)
}

// ConfigError returns the configuration error recorded when the application
// booted outside production without DISCORD_BOT_TOKEN, or nil if configured.
func (s *Service) ConfigError() error {
	if s == nil {
		return errors.New("laraveldiscord: service is nil")
	}
	return s.configErr
}

// HasToken reports whether the underlying sender has a configured bot token.
func (s *Service) HasToken() bool {
	if s == nil {
		return false
	}
	if s.sender == nil {
		return false
	}
	return s.sender.HasToken()
}

// IsFaked reports whether an in-memory [*discordtest.Fake] is currently active.
func (s *Service) IsFaked() bool {
	if s == nil {
		return false
	}
	return s.activeFake() != nil || isTestFake(s.sender)
}

// Sender returns the active [discord.Sender] (the installed testing fake when
// active, otherwise the configured sender).
func (s *Service) Sender() (discord.Sender, error) {
	if s == nil {
		return nil, errors.New("laraveldiscord: service is nil")
	}
	if fake := s.activeFake(); fake != nil {
		return fake, nil
	}
	if s.sender != nil {
		return s.sender, nil
	}
	if s.configErr != nil {
		return nil, s.configErr
	}
	return nil, discord.ErrMissingToken
}

// Send delivers message to channelID (`POST /channels/{channelID}/messages`).
//
// PHP equivalent: Discord::send($channel, $data).
func (s *Service) Send(ctx context.Context, channelID string, message discord.Message) (map[string]any, error) {
	sender, err := s.Sender()
	if err != nil {
		return nil, err
	}
	return sender.Send(ctx, channelID, message)
}

// SendRaw delivers a raw JSON payload map to channelID.
//
// PHP equivalent: Discord::send($channel, array $data).
func (s *Service) SendRaw(ctx context.Context, channelID string, payload map[string]any) (map[string]any, error) {
	sender, err := s.Sender()
	if err != nil {
		return nil, err
	}
	return sender.SendRaw(ctx, channelID, payload)
}

// GetPrivateChannel opens or retrieves a DM channel with userID
// (`POST /users/@me/channels`) and returns the validated channel snowflake.
//
// PHP equivalent: Discord::getPrivateChannel($userId).
func (s *Service) GetPrivateChannel(ctx context.Context, userID string) (discord.Snowflake, error) {
	sender, err := s.Sender()
	if err != nil {
		return discord.Snowflake{}, err
	}
	return sender.GetPrivateChannel(ctx, userID)
}

// GetGateway discovers and validates the Discord WebSocket gateway URI via
// `GET /gateway`.
func (s *Service) GetGateway(ctx context.Context) (discord.GatewayEndpoint, error) {
	sender, err := s.Sender()
	if err != nil {
		return discord.GatewayEndpoint{}, err
	}
	return sender.GetGateway(ctx)
}

// GetGatewayOrDefault discovers the gateway URI, falling back to the
// configured default gateway endpoint on failure.
func (s *Service) GetGatewayOrDefault(ctx context.Context) discord.GatewayResolution {
	sender, err := s.Sender()
	if err != nil {
		return discord.GatewayResolution{
			Endpoint:     s.defaultGateway,
			UsedFallback: true,
		}
	}
	return sender.GetGatewayOrDefault(ctx)
}

// IdentifyGateway discovers the gateway URI and runs the Discord Gateway v10
// `Hello -> Identify -> READY` handshake.
func (s *Service) IdentifyGateway(ctx context.Context, props discord.GatewayIdentifyProperties) (discord.GatewayResolution, error) {
	sender, err := s.Sender()
	if err != nil {
		return discord.GatewayResolution{}, err
	}
	res, err := sender.IdentifyGateway(ctx, props)
	if err != nil {
		return discord.GatewayResolution{}, s.sanitizeIdentifyError(sender, err)
	}
	return res, nil
}

// IdentifyAt runs the Discord Gateway v10 `Hello -> Identify -> READY`
// handshake against endpoint.
func (s *Service) IdentifyAt(ctx context.Context, endpoint discord.GatewayEndpoint, props discord.GatewayIdentifyProperties) error {
	sender, err := s.Sender()
	if err != nil {
		return err
	}
	if err := sender.IdentifyAt(ctx, endpoint, props); err != nil {
		return s.sanitizeIdentifyError(sender, err)
	}
	return nil
}

func (s *Service) sanitizeIdentifyError(sender discord.Sender, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := sender.(*discord.Client); ok {
		return err
	}
	return sanitizeUntrustedGatewayError(err, s.token.ExposeSecret())
}

func sanitizeUntrustedGatewayError(err error, token string) error {
	if errors.Is(err, discord.ErrMissingToken) {
		return &discord.ValidationError{
			Sentinel: discord.ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
	}
	var gwErr *discord.GatewayError
	if errors.As(err, &gwErr) && gwErr != nil {
		if gwErr.HasCloseCode {
			if code, ok := discord.SanitizeGatewayCloseCode(gwErr.CloseCode, token); ok {
				return &discord.GatewayError{
					Message:      fmt.Sprintf("gateway closed connection with code %d", code),
					CloseCode:    code,
					HasCloseCode: true,
				}
			}
			return &discord.GatewayError{Message: "unexpected gateway response (details withheld)"}
		}
		if isSafeGatewayDiagnostic(gwErr.Message, token) {
			return &discord.GatewayError{Message: gwErr.Message}
		}
		return &discord.GatewayError{Message: "unexpected gateway response (details withheld)"}
	}
	var commErr *discord.CommunicationError
	if errors.As(err, &commErr) && commErr != nil {
		return &discord.CommunicationError{Message: discord.SanitizeTransportMessage(commErr.Message, token)}
	}
	return &discord.CommunicationError{Message: discord.SanitizeTransportMessage(err.Error(), token)}
}
func isSafeGatewayDiagnostic(msg, token string) bool {
	switch msg {
	case "gateway closed before confirming READY",
		"gateway closed connection before READY",
		"gateway rejected session (OP 9 Invalid Session)",
		"gateway dispatched unexpected event instead of READY",
		"gateway Hello frame missing valid heartbeat_interval",
		"gateway hello frame exceeded size limit",
		"gateway response frame exceeded size limit",
		"unexpected gateway response (details withheld)":
		return true
	}
	const prefix = "unexpected gateway opcode "
	if len(msg) > len(prefix) && msg[:len(prefix)] == prefix {
		rest := msg[len(prefix):]
		if len(rest) >= 1 && len(rest) <= 4 {
			allDigits := true
			for i := range len(rest) {
				if rest[i] < '0' || rest[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits && (token == "" || discord.RedactToken(msg, token) == msg) {
				return true
			}
		}
	}
	return false
}

// InstallFake installs an in-memory [*discordtest.Fake] on s so Discord calls
// require no bot token and make no network calls. Refuses outside APP_ENV=testing.
func (s *Service) InstallFake() (*discordtest.Fake, error) {
	if s == nil {
		return nil, errors.New("laraveldiscord: service is nil")
	}
	if s.env != config.Testing {
		return nil, fmt.Errorf("laraveldiscord: testing fake can only be installed in APP_ENV=testing (got %q)", s.env)
	}
	f := discordtest.New()
	s.mu.Lock()
	s.fake = f
	s.mu.Unlock()
	return f, nil
}

// RestoreFake removes any testing fake installed on s.
func (s *Service) RestoreFake() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.fake = nil
	s.mu.Unlock()
}

// Fake installs an in-memory [*discordtest.Fake] on the test client's Laravel
// application and returns it. Panics if the application is not running in
// APP_ENV=testing or did not install [Package].
func Fake(client interface{ Context() context.Context }) *discordtest.Fake {
	f, err := From(client.Context()).InstallFake()
	if err != nil {
		panic(err)
	}
	return f
}

func (s *Service) activeFake() *discordtest.Fake {
	s.mu.RLock()
	f := s.fake
	s.mu.RUnlock()
	return f
}

// String formats s safely without exposing bot tokens or custom endpoint paths.
func (s *Service) String() string {
	if s == nil {
		return "laraveldiscord.Service(<nil>)"
	}
	return fmt.Sprintf(
		"laraveldiscord.Service{env:%s, endpoint:%s, default_gateway:%s, has_token:%t, faked:%t}",
		s.env,
		s.endpoint.SafeSummary(),
		s.defaultGateway.SafeSummary(),
		s.HasToken(),
		s.IsFaked(),
	)
}

// GoString formats s safely without revealing secrets.
func (s *Service) GoString() string { return s.String() }

// Format writes the redacted service summary for every fmt verb.
func (s *Service) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(s.String())) }

// LogValue implements [slog.LogValuer] with secrets redacted.
func (s *Service) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Send is a convenience helper calling [Service.Send] on ctx's application.
func Send(ctx context.Context, channelID string, message discord.Message) (map[string]any, error) {
	return From(ctx).Send(ctx, channelID, message)
}

// SendRaw is a convenience helper calling [Service.SendRaw] on ctx's application.
func SendRaw(ctx context.Context, channelID string, payload map[string]any) (map[string]any, error) {
	return From(ctx).SendRaw(ctx, channelID, payload)
}

// GetPrivateChannel is a convenience helper calling [Service.GetPrivateChannel]
// on ctx's application.
func GetPrivateChannel(ctx context.Context, userID string) (discord.Snowflake, error) {
	return From(ctx).GetPrivateChannel(ctx, userID)
}
