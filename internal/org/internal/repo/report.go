package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/org/app"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) OrganizationCounts(ctx context.Context, from, to time.Time) (app.ReportOrganization, error) {
	row, err := orgrepo.New(r.database.Querier(ctx)).ReportOrganizationCounts(ctx, orgrepo.ReportOrganizationCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportOrganization{}, fmt.Errorf("org report counts: %w", err)
	}
	return app.ReportOrganization{ClassesActive: row.ClassesActive, ClassesCreated: row.ClassesCreated,
		MembersWithoutClass: row.MembersWithoutClass, RosterStudents: row.RosterStudents,
		RosterImports: row.RosterImports, RosterImportFailures: row.RosterImportFailures}, nil
}

func (r *ReportRepo) StudentIDs(ctx context.Context) ([]string, error) {
	rows, err := orgrepo.New(r.database.Querier(ctx)).ReportStudentIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("org report student ids: %w", err)
	}
	return rows, nil
}
