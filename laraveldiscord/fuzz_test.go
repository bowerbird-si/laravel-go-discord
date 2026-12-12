package laraveldiscord_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/bowerbird-si/laravel-go-discord/laraveldiscord"
)

// FuzzRouteUnmarshalJSON fuzzes JSON and JSON v2 decoding of queued
// laraveldiscord.Route payloads against arbitrary bytes.
func FuzzRouteUnmarshalJSON(f *testing.F) {
	f.Add([]byte(`{"kind":"channel","id":"123456789012345678"}`))
	f.Add([]byte(`{"kind":"dm","id":"987654321098765432"}`))
	f.Add([]byte(`{"kind":"none"}`))
	f.Add([]byte(`{"kind":"unknown","id":"1"}`))
	f.Add([]byte(`not json`))

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4096 {
			raw = raw[:4096]
		}
		var r1 laraveldiscord.Route
		if err := json.Unmarshal(raw, &r1); err == nil {
			if _, err := json.Marshal(r1); err != nil {
				t.Fatalf("decoded Route failed MarshalJSON: %v", err)
			}
		}
		var r2 laraveldiscord.Route
		if err := jsonv2.Unmarshal(raw, &r2); err == nil {
			if _, err := jsonv2.Marshal(r2); err != nil {
				t.Fatalf("decoded Route failed jsonv2.Marshal: %v", err)
			}
		}
	})
}
