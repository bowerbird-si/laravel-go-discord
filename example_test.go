package discord_test

import (
	"encoding/json"
	"fmt"

	"github.com/bowerbird-si/laravel-go-discord"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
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
	// Output: {"components":[{"components":[{"label":"View Release","style":5,"type":2,"url":"https://example.com/releases/v1.0.0"}],"type":1}],"content":"Deployment **v1.0.0** is live!","embeds":[{"color":5814783,"title":"Release v1.0.0","url":"https://example.com/releases/v1.0.0"}]}
}
