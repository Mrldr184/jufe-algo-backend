package http

// encodeCursorKeyTest is a test-only wrapper around the unexported cursor helper.

import "time"

func encodeCursorKeyTest(key string, now time.Time) (string, error) {
	encoded := encodeCursorKey(key, now)
	if encoded == nil {
		return "", nil
	}
	return *encoded, nil
}
