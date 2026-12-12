# Testing

Test Discord notifications, DM channel resolution, scripted API errors, and `discord:setup` in-memory without a bot token or network calls.

## Use `laraveldiscord.Fake` in Laravel tests

Call `laraveldiscord.Fake(client)` inside any test running in `APP_ENV=testing` (including `t.Parallel()` tests). The fake installs on the test application's `*laraveldiscord.Service`, requires no `DISCORD_BOT_TOKEN`, and captures channel sends, DM lookups, and gateway identifies:

```go
func TestOrderNotification(t *testing.T) {
	t.Parallel()

	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{laraveldiscord.New()},
	})
	fake := laraveldiscord.Fake(client)
	fake.SetPrivateChannel("987654321098765432", "111222333444555666")

	err := notification.Send(client.Context(), alert, user)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	fake.AssertPrivateChannelResolved(t, "987654321098765432")
	fake.AssertSentTo(t, "111222333444555666", func(r discordtest.SentRecord) bool {
		return strings.Contains(r.Content(), "live")
	})
}
```

`Service.InstallFake()` refuses to install in any environment other than `APP_ENV=testing`, and `laraveldiscord.Package.Register` refuses to boot a `*discordtest.Fake` in `APP_ENV=production`.

## Script HTTP, rate-limit, API, and gateway failures

Configure deterministic failure responses on `*discordtest.Fake`:

```go
fake.FailChannel("123456789012345678", discordtest.FailureHTTP(404, "Unknown Channel"))
fake.FailChannel("222333444555666777", discordtest.FailureRateLimited(2*time.Second))
fake.FailAll(discordtest.FailureAPI(10003, "Unknown channel"))
fake.FailGatewayDiscovery()
fake.FailIdentify(discordtest.FailureGateway("gateway closed connection with code 4004"))
```

Call `fake.Reset()` between subtests to clear recorded calls and scripted failures.

## Test `discord:setup` with scripted console answers

When `laraveldiscord.Fake(client)` is installed, `discord:setup` runs without `DISCORD_BOT_TOKEN` and records the origin-only gateway summary in `fake.GatewayIdentifies()`:

```go
fake := laraveldiscord.Fake(client)
client.Command("discord:setup",
	laraveltest.Answer("Is the bot already added to your server?", "yes"),
).AssertSuccessful()

fake.AssertGatewayIdentified(t, func(r discordtest.GatewayIdentifyRecord) bool {
	return r.EndpointSummary == "wss://gateway.discord.gg"
})
```

## Combine with `notificationtest` and `httptest`

- Use `notificationtest.New(client)` when you want to verify that your notification built the expected `discord.Message` without entering the channel transport.
- Use `httptest.NewServer` + `DISCORD_BASE_URI` (loopback `http://127.0.0.1:<port>/api`) when testing HTTP wire payloads, headers, status codes, and retries against a local mock server.
- Use `discordtest.New()` directly in unit tests of standalone code that accepts `discord.Sender`.
