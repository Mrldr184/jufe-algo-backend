package repo

import (
	"fmt"

	"github.com/google/uuid"
)

// parseUUID converts a string id to the uuid.UUID sqlc expects for query params.
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("org: invalid uuid %q: %w", id, err)
	}
	return parsed, nil
}

// uuidString renders a non-null uuid column.
func uuidString(id uuid.UUID) string { return id.String() }

// parseUUIDs converts a string id list, rejecting a malformed id instead of
// silently dropping it: a roster write must not half-apply.
func parseUUIDs(ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		id, err := parseUUID(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// uuidPtrString renders a nullable uuid column ("" when NULL).
func uuidPtrString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}
