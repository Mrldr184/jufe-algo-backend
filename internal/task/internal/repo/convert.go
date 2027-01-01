package repo

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/task/internal/domain"
)

// parseUUID converts a string id to the uuid.UUID sqlc expects.
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.UUID{}, domain.Unprocessable("ID 非法")
	}
	return parsed, nil
}

// parseUUIDs converts a list, preserving order (empty list stays empty).
func parseUUIDs(ids []string) ([]uuid.UUID, error) {
	parsed := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		value, err := parseUUID(id)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, value)
	}
	return parsed, nil
}

// optionalUUID maps "" to SQL NULL (keyset cursor) and validates the rest.
func optionalUUID(id string) (*uuid.UUID, error) {
	if id == "" {
		return nil, nil
	}
	parsed, err := parseUUID(id)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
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

// optionalText maps "" to SQL NULL (nullable text columns).
func optionalText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

// textValue maps SQL NULL to "".
func textValue(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

// optionalInt4 maps 0 to SQL NULL (task_items.target_count).
func optionalInt4(value int) pgtype.Int4 {
	if value <= 0 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(value), Valid: true}
}

// intValue maps SQL NULL to 0.
func intValue(value pgtype.Int4) int {
	if !value.Valid {
		return 0
	}
	return int(value.Int32)
}

func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("task: %s: %w", op, err)
}

// mapError translates a PostgreSQL unique/foreign-key violation into a domain
// error so use cases can decide 409/422 without importing pgx.
//
// 23505 unique_violation -> ALREADY_EXISTS
// 23503 foreign_key_violation -> FAILED_PRECONDITION
func mapError(err error, op string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.AlreadyExists("数据已存在（%s）", op)
		case "23503":
			return domain.FailedPrecondition("引用的数据不存在（%s）", op)
		}
	}
	return fmt.Errorf("task: %s: %w", op, err)
}
