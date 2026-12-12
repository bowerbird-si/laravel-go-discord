package laraveldiscord

import (
	"errors"
	"fmt"
	"slices"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/bowerbird-si/laravel-go-discord"
)

type testFakeMarker interface {
	IsDiscordTestFake() bool
}

// Package installs Discord notifications in a Laravel for Go application:
// the [*Service], the "discord" notification [Channel], and the `discord:setup`
// [SetupCommand].
//
// Its zero value installs the defaults. Package is immutable: [Package.Register]
// builds fresh state for each application, so one Package value can be shared
// across applications and parallel tests.
//
// PHP equivalent: NotificationChannels\Discord\DiscordServiceProvider.
type Package struct {
	configure []func(cfg *Config)
}

// New returns the Laravel package. Each configure callback modifies [Config]
// after reading DISCORD_* variables from the environment:
//
//	laravel.Options{
//		Packages: []laravel.Package{
//			laraveldiscord.New(func(cfg *laraveldiscord.Config) {
//				cfg.Timeout = 15 * time.Second
//			}),
//		},
//	}
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: slices.Clone(configure)}
}

// Register installs the Discord service, "discord" notification channel, and
// `discord:setup` console command on app. Returning an error stops the
// application from booting.
func (p *Package) Register(app *laravel.Registrar) error {
	if p == nil {
		return errors.New("laraveldiscord: package is nil: create it with New")
	}
	cfg := defaultConfig()
	cfg.readFrom(app.Env())
	for _, change := range p.configure {
		if change != nil {
			change(&cfg)
		}
	}

	svc, err := buildService(cfg, app.Config().App.Env)
	if err != nil {
		return fmt.Errorf("laraveldiscord: %w", err)
	}

	ch := Channel
	if cfg.QueueConnection != "" {
		ch = ch.OnConnection(cfg.QueueConnection)
	}
	if cfg.Queue != "" {
		ch = ch.OnQueue(cfg.Queue)
	}

	app.Services(svc)
	app.NotificationChannels(ch)
	app.Commands(&SetupCommand{})
	return nil
}

func buildService(cfg Config, env config.Environment) (*Service, error) {
	if cfg.envErr != nil {
		return nil, cfg.envErr
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("DISCORD_TIMEOUT must be above zero")
	}
	if cfg.ConnectTimeout <= 0 {
		return nil, errors.New("DISCORD_CONNECT_TIMEOUT must be above zero")
	}

	ep, err := discord.ParseEndpoint(cfg.BaseURI)
	if err != nil {
		return nil, fmt.Errorf("DISCORD_BASE_URI: %w", err)
	}
	gw, err := discord.ParseGatewayEndpoint(cfg.GatewayURL)
	if err != nil {
		return nil, fmt.Errorf("DISCORD_GATEWAY_URL: %w", err)
	}

	production := env == config.Production
	if production {
		if isTestFake(cfg.Sender) {
			return nil, errors.New("a testing fake cannot be installed in production")
		}
		if cfg.Sender != nil && !cfg.Sender.HasToken() {
			return nil, fmt.Errorf("configured discord sender has no bot token in production: %w", discord.ErrMissingToken)
		}
	}

	buildClient := func(tok discord.BotToken) (*discord.Client, error) {
		opts := []discord.ClientOption{
			discord.WithEndpoint(ep),
			discord.WithDefaultGateway(gw),
			discord.WithTimeout(cfg.Timeout),
			discord.WithConnectTimeout(cfg.ConnectTimeout),
		}
		if cfg.HTTPClient != nil {
			opts = append(opts, discord.WithHTTPClient(cfg.HTTPClient))
		}
		if cfg.GatewayTransport != nil {
			opts = append(opts, discord.WithGatewayTransport(cfg.GatewayTransport))
		}
		return discord.NewClientWithToken(tok, opts...)
	}

	svc := &Service{
		env:            env,
		endpoint:       ep,
		defaultGateway: gw,
		token:          cfg.Token,
	}
	switch {
	case cfg.Sender != nil:
		svc.sender = cfg.Sender
	case cfg.Token.IsZero():
		missingErr := &discord.ValidationError{
			Sentinel: discord.ErrMissingToken,
			Message:  "You must provide your Discord bot token to make any API requests.",
		}
		if production {
			return nil, fmt.Errorf("DISCORD_BOT_TOKEN is not set: %w", missingErr)
		}
		client, clientErr := buildClient(discord.BotToken{})
		if clientErr != nil {
			return nil, clientErr
		}
		svc.sender = client
		svc.configErr = missingErr
	default:
		client, clientErr := buildClient(cfg.Token)
		if clientErr != nil {
			return nil, clientErr
		}
		svc.sender = client
	}

	return svc, nil
}

func isTestFake(s discord.Sender) bool {
	if s == nil {
		return false
	}
	m, ok := s.(testFakeMarker)
	return ok && m.IsDiscordTestFake()
}
