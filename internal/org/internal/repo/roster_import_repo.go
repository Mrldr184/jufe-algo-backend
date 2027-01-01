package repo

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/org/app"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
)

// RosterImportRepo implements app.RosterImportRepo on org.roster_imports.
type RosterImportRepo struct {
	src func(context.Context) orgrepo.DBTX
}

// NewRosterImportRepo binds the repo to a query source (pool or ambient tx).
func NewRosterImportRepo(src func(context.Context) orgrepo.DBTX) *RosterImportRepo {
	return &RosterImportRepo{src: src}
}

// q returns queries bound to the pool or the ambient transaction.
func (r *RosterImportRepo) q(ctx context.Context) *orgrepo.Queries {
	return orgrepo.New(r.src(ctx))
}

// AcquireLock serializes imports inside the current transaction.
func (r *RosterImportRepo) AcquireLock(ctx context.Context) error {
	return mapError(r.q(ctx).AcquireRosterImportLock(ctx), "acquire roster import lock")
}

// Create writes one import log row.
func (r *RosterImportRepo) Create(ctx context.Context, log app.RosterImport) (app.RosterImport, error) {
	id, err := parseUUID(log.ID)
	if err != nil {
		return app.RosterImport{}, err
	}
	uploadedBy, err := parseUUID(log.UploadedBy)
	if err != nil {
		return app.RosterImport{}, err
	}
	row, err := r.q(ctx).CreateRosterImport(ctx, orgrepo.CreateRosterImportParams{
		ID: id, Kind: log.Kind, FileName: log.FileName, TotalRows: int32(log.TotalRows),
		InsertedRows: int32(log.InsertedRows), UpdatedRows: int32(log.UpdatedRows),
		UnchangedRows: int32(log.UnchangedRows), Status: log.Status,
		ErrorMessage: pgtype.Text{String: log.ErrorMessage, Valid: log.ErrorMessage != ""},
		UploadedBy:   uploadedBy,
	})
	if err != nil {
		return app.RosterImport{}, mapError(err, "create roster import")
	}
	return toImport(row), nil
}

// List returns one keyset page of import logs (newest first).
func (r *RosterImportRepo) List(ctx context.Context, filter app.RosterImportFilter) ([]app.RosterImport, error) {
	params := orgrepo.ListRosterImportsParams{
		Kind:            optionalText(filter.Kind),
		Status:          optionalText(filter.Status),
		BeforeCreatedAt: filter.BeforeCreatedAt,
		PageSize:        int32(filter.Limit),
	}
	if filter.BeforeID != "" {
		beforeID, err := parseUUID(filter.BeforeID)
		if err != nil {
			return nil, err
		}
		params.BeforeID = &beforeID
	}
	rows, err := r.q(ctx).ListRosterImports(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("org: list roster imports: %w", err)
	}
	out := make([]app.RosterImport, 0, len(rows))
	for _, row := range rows {
		out = append(out, toImport(row))
	}
	return out, nil
}

func toImport(row orgrepo.OrgRosterImport) app.RosterImport {
	return app.RosterImport{
		ID: uuidString(row.ID), Kind: row.Kind, FileName: row.FileName,
		TotalRows: int(row.TotalRows), InsertedRows: int(row.InsertedRows),
		UpdatedRows: int(row.UpdatedRows), UnchangedRows: int(row.UnchangedRows),
		Status: row.Status, ErrorMessage: row.ErrorMessage.String,
		UploadedBy: uuidString(row.UploadedBy), CreatedAt: row.CreatedAt,
	}
}

// app.RosterImportRepo assertion.
var _ app.RosterImportRepo = (*RosterImportRepo)(nil)
