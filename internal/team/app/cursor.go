package app

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/team/internal/domain"
)

// encodeCursor serialises a keyset position (created_at + id) as an opaque,
// base64url token the client must not parse (contract pagination).
func encodeCursor(createdAt time.Time, id string) string {
	raw := createdAt.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeCursor validates and parses an opaque cursor. An invalid cursor is a
// query-parameter error (400), never a 500.
func decodeCursor(raw string) (*time.Time, string, error) {
	if raw == "" {
		return nil, "", nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, "", domain.InvalidArgument("分页游标无效。")
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return nil, "", domain.InvalidArgument("分页游标无效。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, "", domain.InvalidArgument("分页游标无效。")
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return nil, "", domain.InvalidArgument("分页游标无效。")
	}
	return &createdAt, parts[1], nil
}
