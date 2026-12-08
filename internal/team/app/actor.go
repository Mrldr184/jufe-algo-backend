package app

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
)

// Actor is the authenticated operator performing a write.
//
// Principal is the authz input; Name/RequestID feed the audit row only.
type Actor struct {
	Principal authz.Principal
	Name      string
	RequestID string
}

// auditAdmin emits one best-effort audit record for administrator governance
// actions only (强制解散/踢人). A nil writer is skipped so unit tests need no
// audit double; ADR-009 keeps audit outside the business transaction.
func (s *Service) auditAdmin(ctx context.Context, actor Actor, action, targetID string, detail map[string]string) {
	if s.audit == nil {
		return
	}
	entry := audit.Entry{
		ActorName:  actor.Name,
		ActorRole:  string(actor.Principal.Role),
		Action:     action,
		TargetType: "team",
		TargetID:   targetID,
		RequestID:  actor.RequestID,
	}
	if actor.Principal.UserID != "" {
		if id, err := uuid.Parse(actor.Principal.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, s.logger, s.audit, entry)
}
