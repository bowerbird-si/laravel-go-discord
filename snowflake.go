package discord

import (
	"encoding/json"
	"strconv"
)

// maxSnowflakeLen is the maximum length of an unsigned 64-bit decimal Discord snowflake
// string ("18446744073709551615").
const maxSnowflakeLen = 20

// Snowflake is a validated Discord snowflake identifier (1–20 ASCII decimal
// digits representing a non-zero uint64).
//
// Discord uses snowflakes for channel IDs, user IDs, message IDs, and OAuth
// application client IDs. Validating every identifier as a Snowflake before
// placing it into a URL path or OAuth query string prevents path traversal,
// query injection, and SSRF.
//
// Snowflake preserves the exact validated digit string (for example
// "0123456789" or "123456789012345678") and validates on construction,
// [Snowflake.UnmarshalJSON], and [Snowflake.UnmarshalText].
type Snowflake struct {
	value string
}

// ParseSnowflake validates raw as a Discord snowflake (1–20 ASCII decimal
// digits, non-zero uint64). Validation errors never echo raw.
func ParseSnowflake(raw string) (Snowflake, error) {
	if raw == "" {
		return Snowflake{}, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: snowflake must not be empty.",
		}
	}
	if len(raw) > maxSnowflakeLen {
		return Snowflake{}, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: snowflake exceeds 20 digits.",
		}
	}
	for i := range len(raw) {
		b := raw[i]
		if b < '0' || b > '9' {
			return Snowflake{}, &ValidationError{
				Sentinel: ErrInvalidSnowflake,
				Message:  "Invalid Discord snowflake ID: snowflake must contain only ASCII decimal digits.",
			}
		}
	}
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return Snowflake{}, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: snowflake overflows uint64.",
		}
	}
	if parsed == 0 {
		return Snowflake{}, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: snowflake must be non-zero.",
		}
	}
	return Snowflake{value: raw}, nil
}

// SnowflakeFromUint64 constructs a [Snowflake] from a non-zero unsigned 64-bit integer.
func SnowflakeFromUint64(id uint64) (Snowflake, error) {
	if id == 0 {
		return Snowflake{}, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: snowflake must be non-zero.",
		}
	}
	return Snowflake{value: strconv.FormatUint(id, 10)}, nil
}

// IsZero reports whether s is the unset zero Snowflake.
func (s Snowflake) IsZero() bool {
	return s.value == ""
}

// String returns the exact validated decimal digit string, or "" for the zero Snowflake.
func (s Snowflake) String() string {
	return s.value
}

// Uint64 returns the numeric value of s, or 0 for the zero Snowflake.
func (s Snowflake) Uint64() uint64 {
	if s.value == "" {
		return 0
	}
	v, err := strconv.ParseUint(s.value, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// MarshalText implements [encoding.TextMarshaler].
func (s Snowflake) MarshalText() ([]byte, error) {
	if s.value == "" {
		return nil, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: cannot marshal zero snowflake.",
		}
	}
	return []byte(s.value), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler] with full snowflake validation.
func (s *Snowflake) UnmarshalText(text []byte) error {
	parsed, err := ParseSnowflake(string(text))
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// MarshalJSON implements [json.Marshaler], encoding s as a JSON string.
func (s Snowflake) MarshalJSON() ([]byte, error) {
	if s.value == "" {
		return nil, &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: cannot marshal zero snowflake.",
		}
	}
	return json.Marshal(s.value)
}

// UnmarshalJSON implements [json.Unmarshaler], validating that the JSON string
// is a valid Discord snowflake.
func (s *Snowflake) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return &ValidationError{
			Sentinel: ErrInvalidSnowflake,
			Message:  "Invalid Discord snowflake ID: expected a JSON string.",
		}
	}
	parsed, err := ParseSnowflake(raw)
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}
