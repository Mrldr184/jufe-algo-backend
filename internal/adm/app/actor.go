package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

// Actor is the authenticated operator behind one management write. Name is the
// display-name snapshot stored in ops.operation_logs (07 §3.11): it must stay
// readable after the user row is renamed or deleted.
type Actor struct {
	ID        string
	Name      string
	Role      string
	RequestID string
}

// writeAudit emits one best-effort audit row (ADR-009: never joins the business
// transaction, never turns success into failure). detail holds ids/field names
// only; the ADM writer masks a last time before the insert.
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor Actor,
	action, targetType, targetID string, detail map[string]any) {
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
	if len(detail) > 0 {
		if encoded, err := json.Marshal(detail); err == nil {
			entry.Detail = encoded
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}
