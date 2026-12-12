# Messages

Build Discord message payloads with text content, embeds, and interactive components using the immutable `discord.Message` builder.

## Wire JSON contract

`Message.ToPayload()` emits the same JSON object that PHP's `DiscordChannel::send()` posts to `POST /channels/{channel}/messages`:

- `"content"` is always emitted, even when empty (`""`).
- `"embeds"` is omitted when no non-empty embed is attached.
- `"components"` is omitted when no components are attached.

## Creating messages

Use `discord.NewMessage()` for an empty message or `discord.Create(body)` to initialize text content (PHP: `DiscordMessage::create($body)`):

```go
plain := discord.Create("Hello, Discord!")
updated := discord.NewMessage().Body("Updated text")
```

Every builder method returns a modified copy and clones input maps and slices defensively. Modifying a map after passing it to `Embed` or `Components` never mutates the `Message`, and one `Message` value can be shared safely across goroutines.

## Embeds

Call `.Embed(map[string]any{...})` to attach a single embed object with PHP overwrite semantics: calling `.Embed(...)` again replaces the previous embed, and passing `nil` or an empty map clears embeds so `"embeds"` is omitted from the wire payload:

```go
msg := discord.Create("Alert").Embed(map[string]any{
	"title":       "Deployment Complete",
	"description": "Release `v1.0.0` is live.",
	"url":         "https://example.com/releases/v1.0.0",
	"color":       5814783,
	"fields": []map[string]any{
		{"name": "Environment", "value": "staging", "inline": true},
		{"name": "Commit", "value": "abc1234", "inline": true},
	},
})
```

To send multiple embeds in one message, use `.AddEmbed(...)` or `.Embeds(...)`:

```go
multi := discord.Create("Summary").
	AddEmbed(map[string]any{"title": "Build"}).
	AddEmbed(map[string]any{"title": "Tests"})
```

## Components

Attach Discord action rows, buttons, or select menus with `.Components(...)` or `.AddComponent(...)`:

```go
interactive := discord.Create("Choose an action").Components([]map[string]any{
	{
		"type": 1,
		"components": []map[string]any{
			{
				"type":      2,
				"label":     "Approve",
				"style":     1,
				"custom_id": "approve_release",
			},
			{
				"type":  2,
				"label": "View Release",
				"style": 5,
				"url":   "https://example.com/releases/v1.0.0",
			},
		},
	},
})
```

Passing an empty slice clears components so `"components"` is omitted on the wire.

## Validation and queued serialization

`Message.Validate()` rejects non-finite floating-point numbers (`NaN`, `Inf`), cyclic maps or slices exceeding nesting depth 64, and unsupported Go types such as functions or channels with `discord.ErrSerialization`.

Laravel for Go calls `Validate()` automatically before sending or queueing notifications, and `Message` implements `MarshalJSON` and `UnmarshalJSON` so queued jobs round-trip cleanly through `encoding/json/v2`.

## Raw payloads

When you need Discord fields outside `content`, `embeds`, and `components` (such as `tts`, `allowed_mentions`, or `flags`), pass a raw map directly to `Client.SendRaw` or `laraveldiscord.SendRaw`:

```go
resp, err := laraveldiscord.SendRaw(ctx, "123456789012345678", map[string]any{
	"content": "Quiet update",
	"flags":   4096,
})
```
