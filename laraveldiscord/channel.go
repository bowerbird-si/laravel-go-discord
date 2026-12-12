package laraveldiscord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.laravel.com/notification"

	"github.com/bowerbird-si/laravel-go-discord"
)

// ChannelName is the registered Laravel for Go notification channel name.
const ChannelName = "discord"

// Notifiable is implemented by recipients (such as *models.User) that receive
// Discord notifications on [Channel]. Returning the zero [Route] skips the
// Discord channel for that recipient.
//
// PHP equivalent: routeNotificationForDiscord() / routeNotificationFor('discord').
type Notifiable interface {
	DiscordRoute() Route
}

type routeKind uint8

const (
	routeZero routeKind = iota
	routeChannel
	routeDirectMessage
)

// Route is a comparable, JSON-serializable destination for [Channel] ("discord").
//
// Construct one with [ChannelRoute], [ChannelSnowflake], [DirectMessageRoute],
// or [DirectMessageSnowflake]. Its zero value skips the Discord channel cleanly
// without issuing any network request.
type Route struct {
	kind routeKind
	id   string
}

// ChannelRoute constructs a [Route] targeting a Discord channel snowflake ID.
// Passing "" returns the zero [Route], which skips delivery cleanly (matching
// PHP's DiscordChannel::send() empty-route check).
func ChannelRoute(channelID string) Route {
	if channelID == "" {
		return Route{}
	}
	return Route{kind: routeChannel, id: channelID}
}

// ChannelSnowflake constructs a [Route] from a validated channel [discord.Snowflake].
// Passing the zero Snowflake returns the zero [Route].
func ChannelSnowflake(id discord.Snowflake) Route {
	if id.IsZero() {
		return Route{}
	}
	return Route{kind: routeChannel, id: id.String()}
}

// DirectMessageRoute constructs a [Route] targeting a Discord user snowflake ID.
// When delivered, [Channel] automatically opens the user's DM channel via
// POST /users/@me/channels before posting the message. Passing "" returns the
// zero [Route].
func DirectMessageRoute(userID string) Route {
	if userID == "" {
		return Route{}
	}
	return Route{kind: routeDirectMessage, id: userID}
}

// DirectMessageSnowflake constructs a DM [Route] from a validated user
// [discord.Snowflake]. Passing the zero Snowflake returns the zero [Route].
func DirectMessageSnowflake(id discord.Snowflake) Route {
	if id.IsZero() {
		return Route{}
	}
	return Route{kind: routeDirectMessage, id: id.String()}
}

// IsZero reports whether r is the unset zero route.
func (r Route) IsZero() bool {
	return r.kind == routeZero || r.id == ""
}

// IsDirectMessage reports whether r routes to a user DM channel.
func (r Route) IsDirectMessage() bool {
	return r.kind == routeDirectMessage && r.id != ""
}

// TargetID returns the raw channel or user ID carried by r, or "" if zero.
func (r Route) TargetID() string {
	if r.IsZero() {
		return ""
	}
	return r.id
}

// String returns a concise human-readable description of r.
func (r Route) String() string {
	switch r.kind {
	case routeChannel:
		return "discord:channel:" + r.id
	case routeDirectMessage:
		return "discord:dm:" + r.id
	default:
		return "discord:<none>"
	}
}

type storedRoute struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

// MarshalJSON encodes r for queued Laravel notifications.
func (r Route) MarshalJSON() ([]byte, error) {
	switch r.kind {
	case routeChannel:
		return json.Marshal(storedRoute{Kind: "channel", ID: r.id})
	case routeDirectMessage:
		return json.Marshal(storedRoute{Kind: "dm", ID: r.id})
	default:
		return json.Marshal(storedRoute{Kind: "none"})
	}
}

// UnmarshalJSON restores r from queued Laravel notification JSON.
func (r *Route) UnmarshalJSON(data []byte) error {
	var raw storedRoute
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch raw.Kind {
	case "", "none":
		*r = Route{}
		return nil
	case "channel":
		*r = ChannelRoute(raw.ID)
		return nil
	case "dm":
		*r = DirectMessageRoute(raw.ID)
		return nil
	default:
		return fmt.Errorf("laraveldiscord: unknown queued route kind %q", raw.Kind)
	}
}

// Channel is the Laravel for Go notification channel ("discord") that delivers
// [discord.Message] values.
//
// PHP equivalent: NotificationChannels\Discord\DiscordChannel.
var Channel = notification.NewChannel[any, Route, discord.Message](ChannelName, routeForDiscord, sendToDiscord)

func routeForDiscord(notifiable any) Route {
	if n, ok := notifiable.(Notifiable); ok {
		return n.DiscordRoute()
	}
	return Route{}
}

func sendToDiscord(ctx context.Context, route Route, message discord.Message) error {
	if route.IsZero() {
		return nil
	}
	svc := From(ctx)
	if svc == nil {
		return errors.New("laraveldiscord: service not installed")
	}

	channelID := route.TargetID()
	if route.IsDirectMessage() {
		dmChannel, err := svc.GetPrivateChannel(ctx, channelID)
		if err != nil {
			return err
		}
		channelID = dmChannel.String()
	}

	_, err := svc.Send(ctx, channelID, message)
	return err
}
