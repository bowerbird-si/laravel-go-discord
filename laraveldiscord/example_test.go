package laraveldiscord_test

import (
	"context"
	"fmt"

	laravel "go.laravel.com"
	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-discord"
	"github.com/bowerbird-si/laravel-go-discord/laraveldiscord"
)

type deployTeam struct {
	ChannelID string
}

func (t *deployTeam) DiscordRoute() laraveldiscord.Route {
	return laraveldiscord.ChannelRoute(t.ChannelID)
}

type deployFinished struct {
	Version string
}

func (n deployFinished) Messages(_ context.Context, _ *deployTeam) (notification.Messages, error) {
	return notification.Messages{
		Channels: []any{
			discord.Create(fmt.Sprintf("Deployment **%s** is live!", n.Version)).
				Embed(map[string]any{
					"title": "Release " + n.Version,
					"url":   "https://example.com/releases/" + n.Version,
				}),
		},
	}, nil
}

// Example demonstrates wiring laraveldiscord into a Laravel for Go application.
func Example() {
	opts := laravel.Options{
		Packages: []laravel.Package{
			laraveldiscord.New(),
		},
	}
	_ = opts
	_ = deployFinished{Version: "v1.0.0"}
}
