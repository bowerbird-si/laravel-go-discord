package discordtest

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/bowerbird-si/laravel-go-discord"
)

// SentRecord records one message sent via [*Fake]. It stores only the
// validated target channel snowflake and a defensive copy of the payload map
// (never bot tokens).
type SentRecord struct {
	ChannelID discord.Snowflake
	Payload   map[string]any
}

// Content returns the "content" string field from r.Payload, or "" if absent.
func (r SentRecord) Content() string {
	if s, ok := r.Payload["content"].(string); ok {
		return s
	}
	return ""
}

// PrivateChannelRecord records one DM channel lookup via [*Fake].
type PrivateChannelRecord struct {
	UserID    discord.Snowflake
	ChannelID discord.Snowflake
}

// GatewayIdentifyRecord records one Discord Gateway v10 identify handshake
// captured by [*Fake]. EndpointSummary contains only scheme://host[:port].
type GatewayIdentifyRecord struct {
	EndpointSummary string
	Properties      discord.GatewayIdentifyProperties
}

// FailureHTTP returns a scripted [*discord.HTTPError] with status and message.
func FailureHTTP(status int, message string) error {
	return &discord.HTTPError{
		Status:  status,
		Message: message,
	}
}

// FailureRateLimited returns a scripted 429 [*discord.HTTPError] with RetryAfter.
func FailureRateLimited(retryAfter time.Duration) error {
	return &discord.HTTPError{
		Status:        429,
		Message:       "You are being rate limited.",
		RetryAfter:    retryAfter,
		HasRetryAfter: true,
	}
}

// FailureAPI returns a scripted [*discord.APIError] with code and message.
func FailureAPI(code int64, message string) error {
	return &discord.APIError{
		Code:    code,
		Message: message,
	}
}

// FailureCommunication returns a scripted [*discord.CommunicationError].
func FailureCommunication(message string) error {
	return &discord.CommunicationError{Message: message}
}

// FailureGateway returns a scripted [*discord.GatewayError].
func FailureGateway(message string) error {
	return &discord.GatewayError{Message: message}
}

// Fake is a concurrency-safe in-memory [discord.Sender] for unit and
// integration tests (safe across goroutines and t.Parallel()).
type Fake struct {
	mu              sync.Mutex
	sent            []SentRecord
	privateLookups  []PrivateChannelRecord
	identifies      []GatewayIdentifyRecord
	dmChannels      map[discord.Snowflake]discord.Snowflake
	channelFailures map[discord.Snowflake]error
	failAll         error
	failIdentify    error
	gateway         *discord.GatewayEndpoint
	failGateway     bool
	nextDMSeq       uint64
	nextMsgSeq      uint64
}

var _ discord.Sender = (*Fake)(nil)

// New returns an empty [*Fake] that succeeds every valid Discord call.
func New() *Fake {
	return &Fake{
		dmChannels:      make(map[discord.Snowflake]discord.Snowflake),
		channelFailures: make(map[discord.Snowflake]error),
	}
}

// IsDiscordTestFake marks Fake as test-only so laraveldiscord refuses to boot
// it in APP_ENV=production.
func (*Fake) IsDiscordTestFake() bool {
	return true
}

// SetPrivateChannel maps userID to a fixed DM channel snowflake returned by
// [Fake.GetPrivateChannel]. Panics if either ID is not a valid snowflake.
func (f *Fake) SetPrivateChannel(userID, channelID string) *Fake {
	u, err := discord.ParseSnowflake(userID)
	if err != nil {
		panic(fmt.Sprintf("discordtest: SetPrivateChannel invalid userID: %v", err))
	}
	ch, err := discord.ParseSnowflake(channelID)
	if err != nil {
		panic(fmt.Sprintf("discordtest: SetPrivateChannel invalid channelID: %v", err))
	}
	f.mu.Lock()
	if f.dmChannels == nil {
		f.dmChannels = make(map[discord.Snowflake]discord.Snowflake)
	}
	f.dmChannels[u] = ch
	f.mu.Unlock()
	return f
}

// SetGateway configures the gateway endpoint returned by [Fake.GetGateway].
func (f *Fake) SetGateway(endpoint discord.GatewayEndpoint) *Fake {
	f.mu.Lock()
	ep := endpoint
	f.gateway = &ep
	f.failGateway = false
	f.mu.Unlock()
	return f
}

// FailGatewayDiscovery configures [Fake.GetGateway] to fail so
// [Fake.GetGatewayOrDefault] falls back to the default gateway.
func (f *Fake) FailGatewayDiscovery() *Fake {
	f.mu.Lock()
	f.failGateway = true
	f.mu.Unlock()
	return f
}

// FailChannel configures f to fail sends targeting channelID with err.
// Panics if channelID is not a valid snowflake.
func (f *Fake) FailChannel(channelID string, err error) *Fake {
	ch, parseErr := discord.ParseSnowflake(channelID)
	if parseErr != nil {
		panic(fmt.Sprintf("discordtest: FailChannel invalid channelID: %v", parseErr))
	}
	f.mu.Lock()
	if err == nil {
		delete(f.channelFailures, ch)
	} else {
		if f.channelFailures == nil {
			f.channelFailures = make(map[discord.Snowflake]error)
		}
		f.channelFailures[ch] = err
	}
	f.mu.Unlock()
	return f
}

// FailAll configures f to fail every subsequent Send, SendRaw, and
// GetPrivateChannel call with err.
func (f *Fake) FailAll(err error) *Fake {
	f.mu.Lock()
	f.failAll = err
	f.mu.Unlock()
	return f
}

// FailIdentify configures f to fail gateway identification with err.
func (f *Fake) FailIdentify(err error) *Fake {
	f.mu.Lock()
	f.failIdentify = err
	f.mu.Unlock()
	return f
}

// Reset clears all recorded calls and scripted failures/overrides.
func (f *Fake) Reset() {
	f.mu.Lock()
	f.sent = nil
	f.privateLookups = nil
	f.identifies = nil
	f.dmChannels = make(map[discord.Snowflake]discord.Snowflake)
	f.channelFailures = make(map[discord.Snowflake]error)
	f.failAll = nil
	f.failIdentify = nil
	f.gateway = nil
	f.failGateway = false
	f.nextDMSeq = 0
	f.nextMsgSeq = 0
	f.mu.Unlock()
}

// HasToken returns true on a fake so credential-free test flows succeed.
func (*Fake) HasToken() bool {
	return true
}

// Send validates message and delegates to [Fake.SendRaw].
func (f *Fake) Send(ctx context.Context, channelID string, message discord.Message) (map[string]any, error) {
	if err := message.Validate(); err != nil {
		return nil, err
	}
	return f.SendRaw(ctx, channelID, message.ToPayload())
}

// SendRaw validates channelID, records the call, and returns a synthetic
// Discord message response or any matching scripted failure.
func (f *Fake) SendRaw(_ context.Context, channelID string, payload map[string]any) (map[string]any, error) {
	ch, err := discord.ParseSnowflake(channelID)
	if err != nil {
		return nil, err
	}
	cloned := deepCloneMap(payload)
	if cloned == nil {
		cloned = map[string]any{}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failAll != nil {
		return nil, f.failAll
	}
	if ferr, ok := f.channelFailures[ch]; ok {
		return nil, ferr
	}

	f.sent = append(f.sent, SentRecord{
		ChannelID: ch,
		Payload:   cloned,
	})
	f.nextMsgSeq++
	msgID := fmt.Sprintf("%d", 100000000000000000+f.nextMsgSeq)
	content, _ := cloned["content"].(string)
	return map[string]any{
		"id":         msgID,
		"channel_id": ch.String(),
		"content":    content,
	}, nil
}

// GetPrivateChannel validates userID, records the DM resolution, and returns
// either a configured channel snowflake or a deterministic synthetic one.
func (f *Fake) GetPrivateChannel(_ context.Context, userID string) (discord.Snowflake, error) {
	user, err := discord.ParseSnowflake(userID)
	if err != nil {
		return discord.Snowflake{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failAll != nil {
		return discord.Snowflake{}, f.failAll
	}
	ch, ok := f.dmChannels[user]
	if !ok {
		if f.dmChannels == nil {
			f.dmChannels = make(map[discord.Snowflake]discord.Snowflake)
		}
		f.nextDMSeq++
		ch, _ = discord.SnowflakeFromUint64(900000000000000000 + f.nextDMSeq)
		f.dmChannels[user] = ch
	}
	f.privateLookups = append(f.privateLookups, PrivateChannelRecord{
		UserID:    user,
		ChannelID: ch,
	})
	return ch, nil
}

// GetGateway returns the scripted gateway endpoint, [discord.DefaultGatewayEndpoint],
// or a communication error when [Fake.FailGatewayDiscovery] is set.
func (f *Fake) GetGateway(_ context.Context) (discord.GatewayEndpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failGateway {
		return discord.GatewayEndpoint{}, &discord.CommunicationError{Message: "connection to Discord failed"}
	}
	if f.gateway != nil {
		return *f.gateway, nil
	}
	return discord.DefaultGatewayEndpoint(), nil
}

// GetGatewayOrDefault resolves the gateway via [Fake.GetGateway], falling back
// to [discord.DefaultGatewayEndpoint] on failure.
func (f *Fake) GetGatewayOrDefault(ctx context.Context) discord.GatewayResolution {
	ep, err := f.GetGateway(ctx)
	if err != nil {
		return discord.GatewayResolution{
			Endpoint:     discord.DefaultGatewayEndpoint(),
			UsedFallback: true,
		}
	}
	return discord.GatewayResolution{
		Endpoint:     ep,
		UsedFallback: false,
	}
}

// IdentifyGateway resolves the gateway and records a gateway identify call.
func (f *Fake) IdentifyGateway(ctx context.Context, props discord.GatewayIdentifyProperties) (discord.GatewayResolution, error) {
	res := f.GetGatewayOrDefault(ctx)
	if err := f.IdentifyAt(ctx, res.Endpoint, props); err != nil {
		return discord.GatewayResolution{}, err
	}
	return res, nil
}

// IdentifyAt records a gateway identify call (storing only SafeSummary) or
// returns any error configured via [Fake.FailIdentify].
func (f *Fake) IdentifyAt(_ context.Context, endpoint discord.GatewayEndpoint, props discord.GatewayIdentifyProperties) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failIdentify != nil {
		return f.failIdentify
	}
	f.identifies = append(f.identifies, GatewayIdentifyRecord{
		EndpointSummary: endpoint.SafeSummary(),
		Properties:      props,
	})
	return nil
}

// Sent returns a defensive copy of all recorded sent messages in order.
func (f *Fake) Sent() []SentRecord {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]SentRecord, len(f.sent))
	for i, r := range f.sent {
		out[i] = SentRecord{
			ChannelID: r.ChannelID,
			Payload:   deepCloneMap(r.Payload),
		}
	}
	return out
}

// PrivateChannels returns a defensive copy of all recorded DM channel lookups.
func (f *Fake) PrivateChannels() []PrivateChannelRecord {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]PrivateChannelRecord, len(f.privateLookups))
	copy(out, f.privateLookups)
	return out
}

// GatewayIdentifies returns a defensive copy of all recorded gateway identify calls.
func (f *Fake) GatewayIdentifies() []GatewayIdentifyRecord {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]GatewayIdentifyRecord, len(f.identifies))
	copy(out, f.identifies)
	return out
}

// AssertNothingSent fails t if any message was sent.
func (f *Fake) AssertNothingSent(t testing.TB) {
	t.Helper()
	sent := f.Sent()
	if len(sent) != 0 {
		t.Fatalf("discordtest: expected 0 messages sent, got %d", len(sent))
	}
}

// AssertSentTimes fails t unless exactly count messages were sent.
func (f *Fake) AssertSentTimes(t testing.TB, count int) {
	t.Helper()
	sent := f.Sent()
	if len(sent) != count {
		t.Fatalf("discordtest: expected %d messages sent, got %d", count, len(sent))
	}
}

// AssertSent fails t unless at least one recorded message satisfies every
// predicate in match.
func (f *Fake) AssertSent(t testing.TB, match ...func(SentRecord) bool) {
	t.Helper()
	for _, r := range f.Sent() {
		if matchesAllSent(r, match) {
			return
		}
	}
	t.Fatalf("discordtest: no recorded message matched predicates (recorded %d)", len(f.Sent()))
}

// AssertSentTo fails t unless at least one recorded message targeted channelID
// and satisfied every predicate in match.
func (f *Fake) AssertSentTo(t testing.TB, channelID string, match ...func(SentRecord) bool) {
	t.Helper()
	for _, r := range f.Sent() {
		if r.ChannelID.String() == channelID && matchesAllSent(r, match) {
			return
		}
	}
	t.Fatalf("discordtest: no recorded message sent to channel %q matched predicates", channelID)
}

// AssertPrivateChannelResolved fails t unless GetPrivateChannel was called for userID.
func (f *Fake) AssertPrivateChannelResolved(t testing.TB, userID string) {
	t.Helper()
	for _, r := range f.PrivateChannels() {
		if r.UserID.String() == userID {
			return
		}
	}
	t.Fatalf("discordtest: expected DM channel resolution for user %q, none recorded", userID)
}

// AssertGatewayIdentified fails t unless at least one gateway identify call
// satisfied every predicate in match.
func (f *Fake) AssertGatewayIdentified(t testing.TB, match ...func(GatewayIdentifyRecord) bool) {
	t.Helper()
	for _, r := range f.GatewayIdentifies() {
		ok := true
		for _, fn := range match {
			if fn != nil && !fn(r) {
				ok = false
				break
			}
		}
		if ok {
			return
		}
	}
	t.Fatalf("discordtest: no recorded gateway identify call matched predicates")
}

// String formats f concisely without leaking secrets.
func (f *Fake) String() string {
	if f == nil {
		return "discordtest.Fake(<nil>)"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprintf("discordtest.Fake{sent:%d, dm_lookups:%d, identifies:%d}",
		len(f.sent), len(f.privateLookups), len(f.identifies))
}

// GoString formats f safely.
func (f *Fake) GoString() string { return f.String() }

// Format writes the concise fake summary for every fmt verb.
func (f *Fake) Format(st fmt.State, _ rune) { _, _ = st.Write([]byte(f.String())) }

// LogValue implements [slog.LogValuer].
func (f *Fake) LogValue() slog.Value { return slog.StringValue(f.String()) }

func matchesAllSent(r SentRecord, match []func(SentRecord) bool) bool {
	for _, fn := range match {
		if fn != nil && !fn(r) {
			return false
		}
	}
	return true
}

type cloneKey struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func deepCloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	seen := make(map[cloneKey]any)
	cloned := deepCloneAny(m, seen)
	if out, ok := cloned.(map[string]any); ok {
		return out
	}
	return nil
}

func deepCloneAny(v any, seen map[cloneKey]any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return nil
		}
		k := cloneKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer()}
		if prev, ok := seen[k]; ok {
			return prev
		}
		out := make(map[string]any, len(x))
		seen[k] = out
		for key, val := range x {
			out[key] = deepCloneAny(val, seen)
		}
		return out
	case []any:
		if x == nil {
			return nil
		}
		if len(x) == 0 {
			return []any{}
		}
		k := cloneKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer(), length: len(x)}
		if prev, ok := seen[k]; ok {
			return prev
		}
		out := make([]any, len(x))
		seen[k] = out
		for i, elem := range x {
			out[i] = deepCloneAny(elem, seen)
		}
		return out
	case []map[string]any:
		if x == nil {
			return nil
		}
		if len(x) == 0 {
			return []map[string]any{}
		}
		k := cloneKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer(), length: len(x)}
		if prev, ok := seen[k]; ok {
			return prev
		}
		out := make([]map[string]any, len(x))
		seen[k] = out
		for i, elem := range x {
			if elem != nil {
				out[i] = deepCloneAny(elem, seen).(map[string]any)
			}
		}
		return out
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Map:
			if rv.IsNil() {
				return v
			}
			k := cloneKey{typ: rv.Type(), ptr: rv.Pointer()}
			if prev, ok := seen[k]; ok {
				return prev
			}
			out := reflect.MakeMapWithSize(rv.Type(), rv.Len())
			seen[k] = out.Interface()
			iter := rv.MapRange()
			for iter.Next() {
				kVal := cloneReflectVal(iter.Key(), seen)
				out.SetMapIndex(kVal, cloneReflectVal(iter.Value(), seen))
			}
			return out.Interface()
		case reflect.Slice:
			if rv.IsNil() {
				return v
			}
			if rv.Len() == 0 {
				return reflect.MakeSlice(rv.Type(), 0, 0).Interface()
			}
			k := cloneKey{typ: rv.Type(), ptr: rv.Pointer(), length: rv.Len()}
			if prev, ok := seen[k]; ok {
				return prev
			}
			out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
			seen[k] = out.Interface()
			for i := range rv.Len() {
				out.Index(i).Set(cloneReflectVal(rv.Index(i), seen))
			}
			return out.Interface()
		case reflect.Array:
			out := reflect.New(rv.Type()).Elem()
			for i := range rv.Len() {
				out.Index(i).Set(cloneReflectVal(rv.Index(i), seen))
			}
			return out.Interface()
		case reflect.Struct:
			out := reflect.New(rv.Type()).Elem()
			out.Set(rv)
			for i := range rv.NumField() {
				dst := out.Field(i)
				src := rv.Field(i)
				if dst.CanSet() && src.CanInterface() {
					dst.Set(cloneReflectVal(src, seen))
				}
			}
			return out.Interface()
		case reflect.Pointer:
			if rv.IsNil() {
				return v
			}
			k := cloneKey{typ: rv.Type(), ptr: rv.Pointer()}
			if prev, ok := seen[k]; ok {
				return prev
			}
			out := reflect.New(rv.Type().Elem())
			seen[k] = out.Interface()
			if rv.Elem().CanInterface() {
				out.Elem().Set(cloneReflectVal(rv.Elem(), seen))
			} else {
				out.Elem().Set(rv.Elem())
			}
			return out.Interface()
		default:
			return v
		}
	}
}

func cloneReflectVal(rv reflect.Value, seen map[cloneKey]any) reflect.Value {
	if !rv.IsValid() || !rv.CanInterface() {
		return rv
	}
	cloned := deepCloneAny(rv.Interface(), seen)
	if cloned == nil {
		return reflect.Zero(rv.Type())
	}
	cv := reflect.ValueOf(cloned)
	if cv.Type().AssignableTo(rv.Type()) {
		return cv
	}
	return rv
}
