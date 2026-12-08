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

// uuidPtrString renders a nullable uuid column ("" when NULL).
func uuidPtrString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}
