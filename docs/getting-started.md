# Getting started

Add `laravel-go-discord` to your Go or Laravel for Go project, register the package, identify your bot once, and send your first Discord message.

## Prerequisites

- Go 1.27 or newer
- For Laravel integration: `go.laravel.com` v0.5.0
- A Discord bot token from the Discord Developer Portal (use synthetic tokens in local tests)

## Installation

Install the module:

```shellscript
go get github.com/bowerbird-si/laravel-go-discord
```

## Standalone Go quick start

The root `discord` package imports only the Go standard library. Build a message and inspect or deliver its payload:

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/bowerbird-si/laravel-go-discord"
)

func main() {
	message := discord.Create("Deployment **v1.0.0** is live!").
		Embed(map[string]any{
			"title": "Release v1.0.0",
			"url":   "https://example.com/releases/v1.0.0",
			"color": 5814783,
		}).
		Components([]map[string]any{
			{
				"type": 1,
				"components": []map[string]any{
					{
						"type":  2,
						"label": "View Release",
						"style": 5,
						"url":   "https://example.com/releases/v1.0.0",
					},
				},
			},
		})

	raw, err := json.Marshal(message.ToPayload())
	if err != nil {
		panic(err)
	}
	fmt.Println(string(raw))

	if token := os.Getenv("DISCORD_BOT_TOKEN"); token != "" {
		client, err := discord.NewClient(token)
		if err != nil {
			panic(err)
		}
		if _, err := client.Send(context.Background(), "123456789012345678", message); err != nil {
			panic(err)
		}
	}
}
```

## Laravel for Go setup

1. Set `DISCORD_BOT_TOKEN` in your environment.
2. Register `laraveldiscord.New()` in `bootstrap/app.go`:

```go
opts := laravel.Options{
	Packages: []laravel.Package{
		laraveldiscord.New(),
	},
}
```

3. For a new Discord bot account, run the one-time setup command to invite the bot and identify it over Discord's Gateway v10:

```shellscript
DISCORD_BOT_TOKEN="your-bot-token" go run . discord:setup
```

4. Implement `laraveldiscord.Notifiable` on your recipient model:

```go
type DeployTeam struct {
	ChannelID string
}

func (t *DeployTeam) DiscordRoute() laraveldiscord.Route {
	return laraveldiscord.ChannelRoute(t.ChannelID)
}
```

5. Return a `discord.Message` from your notification's `Messages` method:

```go
type DeployFinished struct {
	Version string
}

func (n DeployFinished) Messages(_ context.Context, _ *DeployTeam) (notification.Messages, error) {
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
```

6. Send or queue the notification:

```go
err := notification.Send(r, DeployFinished{Version: "v1.0.0"}, team)
err = notification.Queue(r, DeployFinished{Version: "v1.0.0"}, team)
```

## Next

- [Messages](messages.md) to build embeds, action rows, and buttons.
- [Configuration](configuration.md) for environment variables, custom endpoints, and queue settings.
- [Setup command](setup-command.md) for `discord:setup` prompts and Gateway v10 behavior.
- [Testing](testing.md) to write tests with no bot token or network calls.
