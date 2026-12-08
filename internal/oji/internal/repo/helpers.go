package repo

// Conversion helpers shared by the OJI repositories. The project's sqlc config maps
// uuid columns to google/uuid and nullable columns to *T (real sqlc.yaml overrides),
// so these helpers keep the adapters free of pgtype noise.

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"time"
)

// uuidValue parses a string id; unparsable ids become uuid.Nil (never matches a row).
func uuidValue(id string) uuid.UUID {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// optionalUUID converts an optional id.
func optionalUUID(id *string) *uuid.UUID {
	if id == nil {
		return nil
	}
	parsed, err := uuid.Parse(*id)
	if err != nil {
		return nil
	}
	return &parsed
}

// optionalText converts an optional text column.
func optionalText(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *value, Valid: true}
}

// textString flattens a nullable text column into the app's plain string form
// (NULL becomes ""). Used where the app model stores a credential hash/challenge as a
// value rather than an optional pointer.
func textString(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

// textPtr returns nil for a NULL text column.
func textPtr(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	out := value.String
	return &out
}

// uuidPtr returns nil for a NULL uuid column.
func uuidPtr(value *uuid.UUID) *string {
	if value == nil {
		return nil
	}
	out := value.String()
	return &out
}

// int8Ptr returns nil for a NULL bigint column.
func int8Ptr(value pgtype.Int8) *int64 {
	if !value.Valid {
		return nil
	}
	out := value.Int64
	return &out
}

// timestampPtr normalizes a nullable timestamp column (already a *time.Time).
func timestampPtr(value *time.Time) *time.Time { return value }
