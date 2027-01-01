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

// isStaff reports teacher/assistant/admin (《权限与可见性》: 任务统计/手动确认/详情可见).
func isStaff(actor authz.Principal) bool {
	switch actor.Role {
	case authz.RoleAssistant, authz.RoleAdmin, authz.RoleTeacher:
		return true
	default:
		return false
	}
}

// auditEvent is one audit row's payload.
type auditEvent struct {
	Action     string
	TargetType string
	TargetID   string
	Detail     any
}

// writeAudit emits one best-effort audit row (ADR-009: never joins the tx).
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal, event auditEvent) {
	if logger == nil {
		logger = slog.Default()
	}
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: event.Action, TargetType: event.TargetType, TargetID: event.TargetID,
		RequestID: problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if event.Detail != nil {
		if raw, err := json.Marshal(event.Detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}
