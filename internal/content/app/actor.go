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

// actorID parses the caller id carried by the shared principal. A malformed id
// is treated like an anonymous caller, preserving the old 401 before any use case
// work starts.
func actorID(actor authz.Principal) (uuid.UUID, error) {
	id, err := uuid.Parse(actor.UserID)
	if err != nil {
		return uuid.Nil, problem.ErrUnauthenticated("请先登录。")
	}
	return id, nil
}

// ValidateActor rejects a malformed caller id with the same 401 as the use
// cases, so read handlers fail before parameter validation or any query.
func ValidateActor(actor authz.Principal) error {
	_, err := actorID(actor)
	return err
}

// writeAudit emits one best-effort audit row (ADR-009: never fails business work).
func writeAudit(ctx context.Context, logger *slog.Logger, writer AuditWriter, actor authz.Principal,
	action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: action, TargetType: targetType, TargetID: targetID,
		RequestID: problem.TraceID(ctx),
	}
	if id, err := uuid.Parse(actor.UserID); err == nil {
		entry.ActorID = &id
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// titleDetail is the only free-form audit payload CNT writes: the title length,
// never the body (《文化与公告》 audit redaction).
func titleDetail(title string) map[string]any {
	return map[string]any{"title_length": utf8.RuneCountInString(title)}
}
