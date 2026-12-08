// Package adm implements the ADM cross-cutting concerns: audit writing,
// system-config reading and the ADMIN bootstrap used by seed.
//
// Boundary (03 §1.2 / ADR-019): ADM owns the ops schema. Its sqlc entry lists
// only db/schema/ops.sql, so audit/config queries cannot reach other schemas.
// The one deliberate exception is the ADMIN bootstrap in seed.go, which must
// touch iam.users before the IAM domain exists; it is a W1 bootstrap path and
// moves behind the IAM Registrar in W2-01 (see the TODO there).
package adm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	admrepo "jufe-algo/internal/adm/internal/repo/db"
	"jufe-algo/internal/platform/audit"
)

// auditWriteTimeout bounds one audit insert. Audit must never stall a business
// request: after this deadline the write is abandoned and only a warning is
// logged (ADR-009).
const auditWriteTimeout = 2 * time.Second

// AuditWriter implements audit.Writer on top of ops.operation_logs.
//
// Each Write uses the pool directly (never the caller's transaction) so a
// rolled-back business transaction cannot lose its audit trail and an audit
// failure cannot roll the business write back (ADR-009).
type AuditWriter struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

// NewAuditWriter builds the ADM audit writer.
func NewAuditWriter(pool *pgxpool.Pool, logger *slog.Logger) *AuditWriter {
	return &AuditWriter{pool: pool, logger: logger}
}

var _ audit.Writer = (*AuditWriter)(nil)

// Write persists one audit entry and returns any persistence error.
//
// Callers on business paths must use audit.BestEffort rather than failing the
// operation. Entry.Detail must already be redacted; empty detail is stored as
// '{}' (07 §3.11: detail NOT NULL DEFAULT '{}').
func (w *AuditWriter) Write(ctx context.Context, entry audit.Entry) error {
	if w == nil || w.pool == nil {
		return errors.New("audit writer: nil pool")
	}
	ctx, cancel := context.WithTimeout(ctx, auditWriteTimeout)
	defer cancel()

	detail := entry.Detail
	if len(detail) == 0 || string(detail) == "null" {
		detail = json.RawMessage(`{}`)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	q := admrepo.New(w.pool)
	if _, err := q.InsertOperationLog(ctx, admrepo.InsertOperationLogParams{
		ID:         id,
		ActorID:    entry.ActorID,
		ActorName:  entry.ActorName,
		ActorRole:  optionalText(entry.ActorRole),
		Action:     entry.Action,
		TargetType: optionalText(entry.TargetType),
		TargetID:   optionalText(entry.TargetID),
		Detail:     detail,
		RequestID:  optionalText(entry.RequestID),
	}); err != nil {
		return err
	}
	return nil
}

// optionalText maps "" to SQL NULL (07 §1.11: unset nullable columns are NULL,
// never empty strings).
func optionalText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}
