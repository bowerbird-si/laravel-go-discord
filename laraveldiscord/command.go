package laraveldiscord

import (
	"context"

	"go.laravel.com/console"

	"github.com/bowerbird-si/laravel-go-discord"
)

// SetupCommand implements the `discord:setup` console command that generates a
// snowflake-validated OAuth2 bot invite link and identifies the bot once over
// Discord's WebSocket Gateway v10 (`Hello -> Identify -> READY`).
//
// PHP equivalent: NotificationChannels\Discord\Commands\SetupCommand (`php artisan discord:setup`).
type SetupCommand struct{}

// Name returns the command invocation name ("discord:setup").
func (*SetupCommand) Name() string {
	return "discord:setup"
}

// Description returns the help text for `discord:setup`.
func (*SetupCommand) Description() string {
	return "Add the bot to your server(s) and identify it with Discord's gateway."
}

// Run executes the interactive Discord bot invite and Gateway v10 identify flow.
func (*SetupCommand) Run(ctx context.Context, c *console.Console) error {
	svc := From(ctx)
	if !svc.HasToken() && !svc.IsFaked() {
		c.Error("You must configure your Discord bot token (`DISCORD_BOT_TOKEN`).")
		c.Error("See the package documentation for setup instructions.")
		return console.Exit(1)
	}

	alreadyAdded, err := c.Confirm(ctx, "Is the bot already added to your server?", false)
	if err != nil {
		return err
	}

	if !alreadyAdded {
		rawClientID, err := c.Ask(ctx, "What is your Discord app client ID?", console.Required())
		if err != nil {
			return err
		}
		clientID, err := discord.ParseSnowflake(rawClientID)
		if err != nil {
			c.Errorf("Invalid Discord app client ID: %s", err.Error())
			return console.Exit(1)
		}

		c.Warnf("Add the bot to your server by visiting this link: %s", discord.BuildOAuthAuthorizeURL(clientID))

		cont, err := c.Confirm(ctx, "Continue?", true)
		if err != nil {
			return err
		}
		if !cont {
			return console.Exit(1)
		}
	}

	c.Warn("Attempting to identify the bot with Discord's websocket gateway...")

	resolution := svc.GetGatewayOrDefault(ctx)
	if resolution.UsedFallback {
		c.Warnf("Could not get a websocket gateway address, defaulting to '%s'.", resolution.Endpoint.SafeSummary())
	}

	c.Warnf("Connecting to '%s'...", resolution.Endpoint.SafeSummary())

	if err := svc.IdentifyAt(ctx, resolution.Endpoint, discord.DefaultGatewayIdentifyProperties()); err != nil {
		safeErr := sanitizeUntrustedGatewayError(err, svc.token.ExposeSecret())
		c.Errorf("Discord responded with an error while trying to identify the bot: %s", safeErr.Error())
		return console.Exit(1)
	}
	c.Info("Your bot has been identified by Discord and can now send API requests!")
	return nil
}
