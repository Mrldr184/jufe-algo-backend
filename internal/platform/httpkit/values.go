package httpkit

import (
	"strings"

	"github.com/google/uuid"
)

// MustUUID parses a stored id. Stored ids come from uuid columns, so an invalid
// value is a data error and degrades to uuid.Nil instead of failing the response.
func MustUUID(value string) uuid.UUID {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// deref returns *value, or the zero value when value is nil.
func deref[T any](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}

// StrOr dereferences an optional string ("" when absent).
func StrOr(value *string) string { return deref(value) }

// TrimmedStrOr dereferences an optional string and trims surrounding spaces
// ("" when absent).
func TrimmedStrOr(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// IntOr dereferences an optional int (0 when absent).
func IntOr(value *int) int { return deref(value) }

// BoolOr dereferences an optional bool (false when absent).
func BoolOr(value *bool) bool { return deref(value) }

// OptionalString maps an empty string to nil so optional contract fields stay
// absent instead of rendering as "".
func OptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
