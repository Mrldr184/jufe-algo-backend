// Package adm implements the ADM cross-cutting concerns: audit writing,
// system-config reading/writing and the ADMIN bootstrap used by seed.
//
// Boundary (《代码怎么组织》 / ADR-019): ADM owns the ops schema. Its sqlc entry lists
// only db/schema/ops.sql, so audit/config queries cannot reach other schemas.
// The one deliberate exception is the ADMIN bootstrap in seed.go: the first
// ADMIN must exist before any domain is wired, so seed intentionally writes
// iam.users directly instead of going through IAM's student Registrar (see the
// comment there).
package adm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// idGenerator is the UUIDv7 seam used for operation_logs.id (ADR-008). The
// production implementation is platform/ids; nil falls back to uuid.NewV7 so
// tests and ad-hoc writers still work.
type idGenerator interface {
	New() (uuid.UUID, error)
}

// AuditWriter implements audit.Writer on top of ops.operation_logs.
//
// Each Write uses the pool directly (never the caller's transaction) so a
// rolled-back business transaction cannot lose its audit trail and an audit
// failure cannot roll the business write back (ADR-009).
type AuditWriter struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
	ids    idGenerator
}

// NewAuditWriter builds the ADM audit writer with the default UUIDv7 source.
func NewAuditWriter(pool *pgxpool.Pool, logger *slog.Logger) *AuditWriter {
	return &AuditWriter{pool: pool, logger: logger}
}

// NewAuditWriterWithIDs builds the ADM audit writer on the platform/ids seam so
// operation_logs ids stay monotonic like every other UUIDv7 primary key.
func NewAuditWriterWithIDs(pool *pgxpool.Pool, logger *slog.Logger, ids idGenerator) *AuditWriter {
	return &AuditWriter{pool: pool, logger: logger, ids: ids}
}

var _ audit.Writer = (*AuditWriter)(nil)

// Write persists one audit entry and returns any persistence error.
//
// Callers on business paths must use audit.BestEffort rather than failing the
// operation. Regardless of what the caller supplied, Detail is masked one last
// time (MaskDetail) before the insert; an empty detail is stored as '{}'
// (《数据长什么样》: detail NOT NULL DEFAULT '{}').
func (w *AuditWriter) Write(ctx context.Context, entry audit.Entry) error {
	if w == nil || w.pool == nil {
		return errors.New("audit writer: nil pool")
	}
	detail, err := maskedDetail(entry.Detail)
	if err != nil {
		return err
	}
	id, err := w.newID()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, auditWriteTimeout)
	defer cancel()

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

// newID returns the next operation_logs id from the configured seam.
func (w *AuditWriter) newID() (uuid.UUID, error) {
	if w.ids != nil {
		return w.ids.New()
	}
	return uuid.NewV7()
}

// maskedDetail validates the caller detail as a JSON object and applies the
// ADR-009 redaction pass. Only objects are accepted because the contract types
// detail as an object ({additionalProperties: true}).
func maskedDetail(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`), nil
	}
	// UseNumber keeps large integers byte-exact through unmask -> re-encode.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var detail map[string]any
	if err := decoder.Decode(&detail); err != nil {
		return nil, fmt.Errorf("audit: detail must be a JSON object: %w", err)
	}
	if detail == nil {
		return json.RawMessage(`{}`), nil
	}
	masked, err := json.Marshal(MaskDetail(detail))
	if err != nil {
		return nil, fmt.Errorf("audit: encode masked detail: %w", err)
	}
	return masked, nil
}

// optionalText maps "" to SQL NULL (《数据长什么样》: unset nullable columns are NULL,
// never empty strings).
func optionalText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}
