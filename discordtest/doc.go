// Package discordtest provides an in-memory [discord.Sender] fake for tests.
//
// It imports only the Go standard library and the root discord package, records
// sent messages, DM channel resolutions, and gateway identify calls without
// storing bot tokens, supports scripted HTTP/API/gateway errors, and offers
// testing.TB assertions.
package discordtest
