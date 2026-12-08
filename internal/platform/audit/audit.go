// Package audit defines the cross-domain audit writer port (ADR-009).
//
// Every administrative write emits one ops.operation_logs row through this
// interface. The implementation lives in the ADM domain (internal/adm); the
// composition root injects it into each domain.
//
// ADR-009: audit is written independently of the business transaction. A failed
// audit write never fails the business operation — callers use BestEffort, and
// the composition root passes a writer that does not join the caller's tx
// (implementations must open their own connection/transaction).
package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
)

// Entry is one audit record. Field names mirror ops.operation_logs; ID and
// created_at are assigned by the writer.
//
// ActorName is a snapshot: it must stay readable after the user row is deleted
// or renamed (07 §1.12). Callers pass the current display name, not a join.
type Entry struct {
	// ActorID is nil for anonymous/system actions (ops.operation_logs.actor_id NULL).
	ActorID *uuid.UUID
	// ActorName is the display-name snapshot; '' when unknown.
	ActorName string
	// ActorRole is the role at action time (STUDENT/ASSISTANT/ADMIN/TEACHER).
	ActorRole string
	// Action is a stable dotted verb such as "admin.class.create".
	Action string
	// TargetType/TargetID identify the affected resource; both optional.
	TargetType string
	TargetID   string
	// Detail must already be redacted (no passwords, tokens, cookies, bodies).
	Detail json.RawMessage
	// RequestID correlates the record with the HTTP request log line.
	RequestID string
}

// Writer persists one audit entry.
//
// Implementations must be safe for concurrent use, must not block the caller
// longer than a bounded timeout, and must never inherit the caller's business
// transaction (ADR-009).
type Writer interface {
	Write(ctx context.Context, entry Entry) error
}

// BestEffort writes entry and downgrades any failure to a warning log.
//
// This is the only correct way to call a Writer from a business path: audit is
// observability, not correctness, so it must never turn a successful business
// operation into an error. A nil writer is tolerated (W0/W1 bootstrapping and
// tests) and also only warns.
func BestEffort(ctx context.Context, logger *slog.Logger, writer Writer, entry Entry) {
	if writer == nil {
		logger.Warn("audit: writer not configured; entry dropped", "action", entry.Action)
		return
	}
	if err := writer.Write(ctx, entry); err != nil {
		logger.Warn("audit: write failed; business operation unaffected",
			"action", entry.Action, "target_type", entry.TargetType, "target_id", entry.TargetID,
			"request_id", entry.RequestID, "err", err)
	}
}
