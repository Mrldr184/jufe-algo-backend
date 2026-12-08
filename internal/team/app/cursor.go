package app

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/team/internal/domain"
)

// encodeTeamCursor serialises the keyset position (created_at + id).
func encodeTeamCursor(team domain.Team) string {
	raw := team.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + team.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeTeamCursor validates and parses an opaque cursor. An invalid cursor is
// a parameter error (422), never a 500.
func decodeTeamCursor(raw string) (*time.Time, string, error) {
	if raw == "" {
		return nil, "", nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, "", domain.Unprocessable("分页游标无效。")
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return nil, "", domain.Unprocessable("分页游标无效。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, "", domain.Unprocessable("分页游标无效。")
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return nil, "", domain.Unprocessable("分页游标无效。")
	}
	return &createdAt, parts[1], nil
}
