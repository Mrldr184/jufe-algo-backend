// Package repo adapts the ADM sqlc queries to the app ports.
//
// Only ops.* queries live here (G1 / ADR-019): the schema list of this sqlc
// entry is db/schema/ops.sql, so cross-domain access fails at codegen time.
package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	admapp "jufe-algo/internal/adm/app"
	admrepo "jufe-algo/internal/adm/internal/repo/db"
)

// OperationLogRepo reads ops.operation_logs.
type OperationLogRepo struct {
	src func(context.Context) admrepo.DBTX
}

// NewOperationLogRepo builds the audit read repository around the tx-aware
// querier seam (db.DB.Querier in production).
func NewOperationLogRepo(src func(context.Context) admrepo.DBTX) *OperationLogRepo {
	if src == nil {
		panic("adm repo: nil query source")
	}
	return &OperationLogRepo{src: src}
}

var _ admapp.OperationLogRepo = (*OperationLogRepo)(nil)

// ListOperationLogs runs the keyset query; filters are optional and ANDed.
func (r *OperationLogRepo) ListOperationLogs(ctx context.Context, filter admapp.OperationLogFilter) ([]admapp.OperationLog, error) {
	rows, err := admrepo.New(r.src(ctx)).ListOperationLogs(ctx, admrepo.ListOperationLogsParams{
		ActorID:         filter.ActorID,
		ActorIds:        filter.ActorIDs,
		Action:          optionalText(filter.Action),
		TargetType:      optionalText(filter.TargetType),
		TargetID:        optionalText(filter.TargetID),
		FromAt:          filter.From,
		ToAt:            filter.To,
		BeforeID:        filter.BeforeID,
		BeforeCreatedAt: filter.BeforeCreatedAt,
		PageSize:        filter.PageSize,
	})
	if err != nil {
		return nil, fmt.Errorf("query operation logs: %w", err)
	}
	items := make([]admapp.OperationLog, 0, len(rows))
	for _, row := range rows {
		items = append(items, toAppOperationLog(row))
	}
	return items, nil
}

// SystemConfigRepo reads and writes ops.system_configs.
type SystemConfigRepo struct {
	src func(context.Context) admrepo.DBTX
}

// NewSystemConfigRepo builds the config repository.
func NewSystemConfigRepo(src func(context.Context) admrepo.DBTX) *SystemConfigRepo {
	if src == nil {
		panic("adm repo: nil query source")
	}
	return &SystemConfigRepo{src: src}
}

var _ admapp.SystemConfigRepo = (*SystemConfigRepo)(nil)

// ListSystemConfigKeys returns key summaries in key order (never values).
func (r *SystemConfigRepo) ListSystemConfigKeys(ctx context.Context) ([]admapp.SystemConfigSummary, error) {
	rows, err := admrepo.New(r.src(ctx)).ListSystemConfigKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("query system config keys: %w", err)
	}
	items := make([]admapp.SystemConfigSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, admapp.SystemConfigSummary{
			Key: row.Key, UpdatedBy: row.UpdatedBy, UpdatedAt: row.UpdatedAt,
		})
	}
	return items, nil
}

// GetSystemConfig returns one row; found=false (not an error) when the key was
// never configured, so the use case can render the contract's 404.
func (r *SystemConfigRepo) GetSystemConfig(ctx context.Context, key string) (admapp.SystemConfig, bool, error) {
	row, err := admrepo.New(r.src(ctx)).GetSystemConfigRecord(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return admapp.SystemConfig{}, false, nil
	}
	if err != nil {
		return admapp.SystemConfig{}, false, fmt.Errorf("query system config %q: %w", key, err)
	}
	return toAppSystemConfig(row), true, nil
}

// UpsertSystemConfig inserts or replaces the whole value (key is the PK).
func (r *SystemConfigRepo) UpsertSystemConfig(ctx context.Context, in admapp.SystemConfigUpsert) (admapp.SystemConfig, error) {
	row, err := admrepo.New(r.src(ctx)).UpsertSystemConfig(ctx, admrepo.UpsertSystemConfigParams{
		Key: in.Key, Value: in.Value, UpdatedBy: in.UpdatedBy,
	})
	if err != nil {
		return admapp.SystemConfig{}, fmt.Errorf("upsert system config %q: %w", in.Key, err)
	}
	return toAppSystemConfig(row), nil
}

// toAppOperationLog maps one sqlc row to the app projection.
func toAppOperationLog(row admrepo.OpsOperationLog) admapp.OperationLog {
	return admapp.OperationLog{
		ID: row.ID, ActorID: row.ActorID, ActorName: row.ActorName,
		ActorRole: textPointer(row.ActorRole), Action: row.Action,
		TargetType: textPointer(row.TargetType), TargetID: textPointer(row.TargetID),
		Detail: row.Detail, RequestID: textPointer(row.RequestID), CreatedAt: row.CreatedAt,
	}
}

// toAppSystemConfig maps one sqlc row to the app projection.
func toAppSystemConfig(row admrepo.OpsSystemConfig) admapp.SystemConfig {
	return admapp.SystemConfig{
		Key: row.Key, Value: row.Value, UpdatedBy: row.UpdatedBy, UpdatedAt: row.UpdatedAt,
	}
}

// optionalText maps "" to SQL NULL (《数据长什么样》).
func optionalText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// textPointer maps SQL NULL to nil and a value to its address.
func textPointer(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}
