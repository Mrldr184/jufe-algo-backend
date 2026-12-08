package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

// Actor is the authenticated operator performing a write.
type Actor struct {
	ID        string
	Name      string
	Role      string
	RequestID string
}

// writeAudit emits one best-effort audit record (ADR-009: never joins the
// business transaction, never turns success into failure).
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor Actor, action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName:  actor.Name,
		ActorRole:  actor.Role,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		RequestID:  actor.RequestID,
	}
	if actor.ID != "" {
		if id, err := uuid.Parse(actor.ID); err == nil {
			entry.ActorID = &id
		}
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// newID returns a UUIDv7 (platform/ids equivalent for ORG rows).
func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}
