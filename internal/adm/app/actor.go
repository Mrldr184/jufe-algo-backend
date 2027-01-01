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

// writeAudit emits one best-effort audit row (ADR-009: never joins the business
// transaction, never turns success into failure). detail holds ids/field names
// only; the ADM writer masks a last time before the insert.
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal,
	action, targetType, targetID string, detail map[string]any) {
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
	if len(detail) > 0 {
		if encoded, err := json.Marshal(detail); err == nil {
			entry.Detail = encoded
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}
