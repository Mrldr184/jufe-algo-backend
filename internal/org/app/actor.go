package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// writeAudit emits one best-effort audit record (ADR-009: never joins the
// business transaction, never turns success into failure).
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal, action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName:  actor.Name,
		ActorRole:  string(actor.Role),
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		RequestID:  problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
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
