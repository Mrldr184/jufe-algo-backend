package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/export/app"
	exportdb "jufe-algo/internal/export/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) ReportExport(ctx context.Context, from, to time.Time) (app.ReportExportData, error) {
	row, err := exportdb.New(r.database.Querier(ctx)).ReportExportActivity(ctx, exportdb.ReportExportActivityParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportExportData{}, fmt.Errorf("export report activity: %w", err)
	}
	return app.ReportExportData{JobsCreated: row.JobsCreated, JobsSucceeded: row.JobsSucceeded, JobsFailed: row.JobsFailed, Rows: row.Rows, Bytes: row.Bytes}, nil
}
