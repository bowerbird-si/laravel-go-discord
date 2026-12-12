package discord

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// Message is a fluent Discord Bot API message builder.
//
// PHP equivalent: NotificationChannels\Discord\DiscordMessage.
//
// Every builder method returns a modified copy without mutating the receiver,
// so a Message can be safely shared across goroutines and reused as a template.
//
// [Message.ToPayload] produces the exact JSON shape expected by
// POST /channels/{channel}/messages and assembled by PHP's DiscordChannel::send():
//   - "content" is always present (even when empty "");
//   - "embeds" is present only when at least one non-empty embed is attached;
//   - "components" is present only when at least one component is attached.
//
// Message round-trips cleanly through both encoding/json and encoding/json/v2
// for queued Laravel for Go notifications.
type Message struct {
	body       string
	embeds     []map[string]any
	components []map[string]any
}

// NewMessage returns an empty [Message] matching PHP's new DiscordMessage().
func NewMessage() Message {
	return Message{}
}

// Create returns a [Message] initialized with body, matching PHP's
// DiscordMessage::create($body).
func Create(body string) Message {
	return Message{body: body}
}

// Body sets the message text content ("content" on the wire).
//
// PHP equivalent: DiscordMessage::body($body).
func (m Message) Body(body string) Message {
	m.body = body
	return m
}

// Embed sets a single embed object, replacing any previously configured embeds
// (matching PHP's DiscordMessage::embed($embed) overwrite semantics). Passing
// nil or an empty map clears embeds so "embeds" is omitted from the wire JSON.
//
// PHP equivalent: DiscordMessage::embed($embed).
func (m Message) Embed(embed map[string]any) Message {
	if len(embed) == 0 {
		m.embeds = nil
		return m
	}
	m.embeds = []map[string]any{deepCloneMap(embed)}
	return m
}

// AddEmbed appends a non-empty embed object to the message without discarding
// existing embeds. Nil or empty maps are ignored.
func (m Message) AddEmbed(embed map[string]any) Message {
	if len(embed) == 0 {
		return m
	}
	next := cloneMapSlice(m.embeds)
	next = append(next, deepCloneMap(embed))
	m.embeds = next
	return m
}

// Embeds replaces all attached embeds, ignoring nil or empty maps. Passing an
// empty slice clears embeds so "embeds" is omitted from the wire JSON.
func (m Message) Embeds(embeds []map[string]any) Message {
	if len(embeds) == 0 {
		m.embeds = nil
		return m
	}
	next := make([]map[string]any, 0, len(embeds))
	for _, e := range embeds {
		if len(e) == 0 {
			continue
		}
		next = append(next, deepCloneMap(e))
	}
	if len(next) == 0 {
		m.embeds = nil
		return m
	}
	m.embeds = next
	return m
}

// Components replaces the message's component objects ("components" on the wire
// when non-empty). Passing nil or an empty slice clears components so
// "components" is omitted from the wire JSON.
//
// PHP equivalent: DiscordMessage::components($components).
func (m Message) Components(components []map[string]any) Message {
	if len(components) == 0 {
		m.components = nil
		return m
	}
	next := make([]map[string]any, 0, len(components))
	for _, c := range components {
		if c == nil {
			continue
		}
		next = append(next, deepCloneMap(c))
	}
	if len(next) == 0 {
		m.components = nil
		return m
	}
	m.components = next
	return m
}

// AddComponent appends a component object to the message. Nil maps are ignored.
func (m Message) AddComponent(component map[string]any) Message {
	if component == nil {
		return m
	}
	next := cloneMapSlice(m.components)
	next = append(next, deepCloneMap(component))
	m.components = next
	return m
}

// BodyText returns the message text content.
func (m Message) BodyText() string {
	return m.body
}

// EmbedList returns a defensive copy of the attached embed objects.
func (m Message) EmbedList() []map[string]any {
	return cloneMapSlice(m.embeds)
}

// ComponentList returns a defensive copy of the attached component objects.
func (m Message) ComponentList() []map[string]any {
	return cloneMapSlice(m.components)
}

// ToPayload builds the wire JSON object posted to POST /channels/{channel}/messages.
//
// Matches PHP's DiscordChannel::send():
//   - "content" is always emitted (even when empty "");
//   - "embeds" is emitted only when non-empty;
//   - "components" is emitted only when non-empty.
func (m Message) ToPayload() map[string]any {
	payload := map[string]any{
		"content": m.body,
	}
	if len(m.embeds) > 0 {
		embeds := make([]any, 0, len(m.embeds))
		for _, e := range m.embeds {
			if len(e) == 0 {
				continue
			}
			embeds = append(embeds, deepCloneMap(e))
		}
		if len(embeds) > 0 {
			payload["embeds"] = embeds
		}
	}
	if len(m.components) > 0 {
		components := make([]any, 0, len(m.components))
		for _, c := range m.components {
			if c == nil {
				continue
			}
			components = append(components, deepCloneMap(c))
		}
		if len(components) > 0 {
			payload["components"] = components
		}
	}
	return payload
}

// Validate checks that m can be cleanly serialized to JSON (rejecting non-finite
// floats, cyclic maps/slices, or unsupported types). Laravel for Go calls
// Validate automatically before sending or queueing notifications.
func (m Message) Validate() error {
	if err := validateJSONValue(m.ToPayload(), 0); err != nil {
		return &ValidationError{
			Sentinel: ErrSerialization,
			Message:  fmt.Sprintf("Failed to serialize Discord payload: %s", err.Error()),
		}
	}
	if _, err := json.Marshal(m.ToPayload()); err != nil {
		return &ValidationError{
			Sentinel: ErrSerialization,
			Message:  fmt.Sprintf("Failed to serialize Discord payload: %s", err.Error()),
		}
	}
	return nil
}

type storedMessage struct {
	Body       string           `json:"body"`
	Embeds     []map[string]any `json:"embeds,omitempty"`
	Components []map[string]any `json:"components,omitempty"`
}

// MarshalJSON encodes m for queued notifications and JSON storage.
func (m Message) MarshalJSON() ([]byte, error) {
	return json.Marshal(storedMessage{
		Body:       m.body,
		Embeds:     m.embeds,
		Components: m.components,
	})
}

// UnmarshalJSON restores m from queued notification JSON while preserving exact
// 64-bit integer values in embeds and components.
func (m *Message) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw storedMessage
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("discord: unexpected trailing data in message JSON")
	}
	for i, e := range raw.Embeds {
		if e != nil {
			raw.Embeds[i] = normalizeJSONNumbers(e).(map[string]any)
		}
	}
	for i, c := range raw.Components {
		if c != nil {
			raw.Components[i] = normalizeJSONNumbers(c).(map[string]any)
		}
	}
	next := Create(raw.Body).Embeds(raw.Embeds).Components(raw.Components)
	*m = next
	return nil
}

const maxJSONNestingDepth = 64

func validateJSONValue(v any, depth int) error {
	if depth > maxJSONNestingDepth {
		return fmt.Errorf("payload nesting exceeds maximum depth of %d", maxJSONNestingDepth)
	}
	switch x := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return nil
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return fmt.Errorf("non-finite float value")
		}
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("non-finite float value")
		}
		return nil
	case map[string]any:
		for _, val := range x {
			if err := validateJSONValue(val, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []any:
		for _, elem := range x {
			if err := validateJSONValue(elem, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []map[string]any:
		for _, elem := range x {
			if err := validateJSONValue(elem, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Func, reflect.Chan, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
			return fmt.Errorf("unsupported payload type %T", v)
		case reflect.Slice, reflect.Array:
			for i := range rv.Len() {
				elem := rv.Index(i)
				if elem.CanInterface() {
					if err := validateJSONValue(elem.Interface(), depth+1); err != nil {
						return err
					}
				}
			}
		case reflect.Map:
			iter := rv.MapRange()
			for iter.Next() {
				val := iter.Value()
				if val.CanInterface() {
					if err := validateJSONValue(val.Interface(), depth+1); err != nil {
						return err
					}
				}
			}
		case reflect.Struct:
			for i := range rv.NumField() {
				f := rv.Field(i)
				if f.CanInterface() {
					if err := validateJSONValue(f.Interface(), depth+1); err != nil {
						return err
					}
				}
			}
		case reflect.Pointer:
			if !rv.IsNil() && rv.Elem().CanInterface() {
				return validateJSONValue(rv.Elem().Interface(), depth+1)
			}
		}
		return nil
	}
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return nil
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeJSONNumbers(val)
		}
		return out
	case []any:
		if x == nil {
			return nil
		}
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = normalizeJSONNumbers(elem)
		}
		return out
	case json.Number:
		s := x.String()
		if exact, ok := parseExactJSONNumberValue(s); ok {
			return exact
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
		return x
	default:
		return v
	}
}

// parseExactJSONNumberValue parses any JSON number that represents an exact
// integer (including decimal ".0" and scientific notation such as
// "9007199254740993e0" or "9007199254740993.0") into exact int64 or uint64
// without ever losing precision through float64.
func parseExactJSONNumberValue(raw string) (any, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	if !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i, true
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return u, true
		}
		return nil, false
	}

	neg := false
	rest := s
	if strings.HasPrefix(rest, "-") {
		neg = true
		rest = rest[1:]
	}

	mantissa := rest
	expPart := ""
	hasExp := false
	if idx := strings.IndexAny(rest, "eE"); idx >= 0 {
		mantissa = rest[:idx]
		expPart = rest[idx+1:]
		hasExp = true
	}

	intPart := mantissa
	fracPart := ""
	if i, f, hasDot := strings.Cut(mantissa, "."); hasDot {
		intPart = i
		fracPart = f
	}
	if intPart == "" || !allASCIIDigits(intPart) || !allASCIIDigits(fracPart) {
		return nil, false
	}

	allDigits := intPart + fracPart
	trimmedLeading := strings.TrimLeft(allDigits, "0")
	if trimmedLeading == "" {
		return int64(0), true
	}

	sigDigits := strings.TrimRight(trimmedLeading, "0")
	trailingZeros := int64(len(trimmedLeading) - len(sigDigits))
	fracLen := int64(len(fracPart))

	var exp int64
	if hasExp {
		expNeg := false
		expDigits := expPart
		if strings.HasPrefix(expDigits, "-") {
			expNeg = true
			expDigits = expDigits[1:]
		} else if strings.HasPrefix(expDigits, "+") {
			expDigits = expDigits[1:]
		}
		if expDigits == "" || !allASCIIDigits(expDigits) {
			return nil, false
		}
		val, err := strconv.ParseInt(expDigits, 10, 64)
		if err != nil {
			return nil, false
		}
		if expNeg {
			exp = -val
		} else {
			exp = val
		}
	}

	if exp < -maxShiftMargin || exp > maxShiftMargin {
		return nil, false
	}
	shift := exp - fracLen + trailingZeros
	if shift < 0 {
		return nil, false
	}
	if int64(len(sigDigits))+shift > 20 {
		return nil, false
	}

	var mag uint64
	for i := range len(sigDigits) {
		d := uint64(sigDigits[i] - '0')
		if mag > (math.MaxUint64-d)/10 {
			return nil, false
		}
		mag = mag*10 + d
	}
	for range shift {
		if mag > math.MaxUint64/10 {
			return nil, false
		}
		mag *= 10
	}

	if neg {
		if mag == uint64(math.MaxInt64)+1 {
			return int64(math.MinInt64), true
		}
		if mag > math.MaxInt64 {
			return nil, false
		}
		return -int64(mag), true
	}
	if mag <= math.MaxInt64 {
		return int64(mag), true
	}
	return mag, true
}

type cloneVisitKey struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func cloneMapSlice(src []map[string]any) []map[string]any {
	if len(src) == 0 {
		return nil
	}
	out := make([]map[string]any, len(src))
	for i, item := range src {
		out[i] = deepCloneMap(item)
	}
	return out
}

func deepCloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	seen := make(map[cloneVisitKey]any)
	cloned := deepCloneAnySeen(m, seen)
	if out, ok := cloned.(map[string]any); ok {
		return out
	}
	return nil
}

func deepCloneAnySeen(v any, seen map[cloneVisitKey]any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return nil
		}
		key := cloneVisitKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer()}
		if prev, ok := seen[key]; ok {
			return prev
		}
		out := make(map[string]any, len(x))
		seen[key] = out
		for k, val := range x {
			out[k] = deepCloneAnySeen(val, seen)
		}
		return out
	case []any:
		if x == nil {
			return nil
		}
		if len(x) == 0 {
			return []any{}
		}
		key := cloneVisitKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer(), length: len(x)}
		if prev, ok := seen[key]; ok {
			return prev
		}
		out := make([]any, len(x))
		seen[key] = out
		for i, elem := range x {
			out[i] = deepCloneAnySeen(elem, seen)
		}
		return out
	case []map[string]any:
		if x == nil {
			return nil
		}
		if len(x) == 0 {
			return []map[string]any{}
		}
		key := cloneVisitKey{typ: reflect.TypeOf(x), ptr: reflect.ValueOf(x).Pointer(), length: len(x)}
		if prev, ok := seen[key]; ok {
			return prev
		}
		out := make([]map[string]any, len(x))
		seen[key] = out
		for i, elem := range x {
			if elem != nil {
				out[i] = deepCloneAnySeen(elem, seen).(map[string]any)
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
			key := cloneVisitKey{typ: rv.Type(), ptr: rv.Pointer()}
			if prev, ok := seen[key]; ok {
				return prev
			}
			out := reflect.MakeMapWithSize(rv.Type(), rv.Len())
			seen[key] = out.Interface()
			iter := rv.MapRange()
			for iter.Next() {
				kVal := cloneReflectValue(iter.Key(), seen)
				elemVal := cloneReflectValue(iter.Value(), seen)
				out.SetMapIndex(kVal, elemVal)
			}
			return out.Interface()
		case reflect.Slice:
			if rv.IsNil() {
				return v
			}
			if rv.Len() == 0 {
				return reflect.MakeSlice(rv.Type(), 0, 0).Interface()
			}
			key := cloneVisitKey{typ: rv.Type(), ptr: rv.Pointer(), length: rv.Len()}
			if prev, ok := seen[key]; ok {
				return prev
			}
			out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
			seen[key] = out.Interface()
			for i := range rv.Len() {
				out.Index(i).Set(cloneReflectValue(rv.Index(i), seen))
			}
			return out.Interface()
		case reflect.Array:
			out := reflect.New(rv.Type()).Elem()
			for i := range rv.Len() {
				out.Index(i).Set(cloneReflectValue(rv.Index(i), seen))
			}
			return out.Interface()
		case reflect.Struct:
			out := reflect.New(rv.Type()).Elem()
			out.Set(rv)
			for i := range rv.NumField() {
				dst := out.Field(i)
				src := rv.Field(i)
				if dst.CanSet() && src.CanInterface() {
					dst.Set(cloneReflectValue(src, seen))
				}
			}
			return out.Interface()
		case reflect.Pointer:
			if rv.IsNil() {
				return v
			}
			key := cloneVisitKey{typ: rv.Type(), ptr: rv.Pointer()}
			if prev, ok := seen[key]; ok {
				return prev
			}
			out := reflect.New(rv.Type().Elem())
			seen[key] = out.Interface()
			if rv.Elem().CanInterface() {
				out.Elem().Set(cloneReflectValue(rv.Elem(), seen))
			} else {
				out.Elem().Set(rv.Elem())
			}
			return out.Interface()
		default:
			return v
		}
	}
}

func cloneReflectValue(rv reflect.Value, seen map[cloneVisitKey]any) reflect.Value {
	if !rv.IsValid() || !rv.CanInterface() {
		return rv
	}
	cloned := deepCloneAnySeen(rv.Interface(), seen)
	if cloned == nil {
		return reflect.Zero(rv.Type())
	}
	cv := reflect.ValueOf(cloned)
	if cv.Type().AssignableTo(rv.Type()) {
		return cv
	}
	return rv
}
