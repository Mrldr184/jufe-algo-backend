package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"unicode/utf8"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// Actor is the authenticated caller of a CNT write.
type Actor struct {
	ID   uuid.UUID
	Name string
	Role authz.Role
}

// Principal converts the actor into the authz policy input.
func (a Actor) Principal() authz.Principal {
	return authz.Principal{UserID: a.ID.String(), Role: a.Role}
}

// writeAudit emits one best-effort audit row (ADR-009: never fails business work).
func writeAudit(ctx context.Context, logger *slog.Logger, writer AuditWriter, actor Actor,
	action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: action, TargetType: targetType, TargetID: targetID,
		RequestID: problem.TraceID(ctx),
	}
	id := actor.ID
	entry.ActorID = &id
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// titleDetail is the only free-form audit payload CNT writes: the title length,
// never the body (08 §2.14 audit redaction).
func titleDetail(title string) map[string]any {
	return map[string]any{"title_length": utf8.RuneCountInString(title)}
}
