package app

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// auditWrite emits one best-effort audit record for every TEAM management
// write, on both the leader and the administrator path. A nil writer is skipped
// so unit tests need no audit double; ADR-009 keeps audit outside the business
// transaction (it runs after the tx commits, like the W4 administrator rows).
//
// The action prefix is chosen by the caller: new rows use team.*, while the four
// pre-existing administrator actions keep their admin.team.* names so the
// back-office action filter does not break (W5-07 project owner ruling). Detail is limited
// to ids/enums/counts — never intro, announcement or applicant text.
func (s *Service) auditWrite(ctx context.Context, actor authz.Principal, action, targetType, targetID string, detail map[string]any) {
	if s.audit == nil {
		return
	}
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
	audit.BestEffort(ctx, s.logger, s.audit, entry)
}
