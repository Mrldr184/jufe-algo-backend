package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/iam/app"
	iamrepo "jufe-algo/internal/iam/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) ReportStructure(ctx context.Context, from, to time.Time) (app.ReportStructure, error) {
	row, err := iamrepo.New(r.database.Querier(ctx)).ReportAccountStructure(ctx, iamrepo.ReportAccountStructureParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportStructure{}, fmt.Errorf("iam report structure: %w", err)
	}
	return app.ReportStructure{AccountsTotal: row.AccountsTotal, EligibleMembers: row.EligibleMembers,
		ExcludedDeleted: row.ExcludedDeleted, ExcludedTest: row.ExcludedTest, ExcludedTeacher: row.ExcludedTeacher,
		ExcludedNonActive: row.ExcludedNonActive, NewMembers: row.NewMembers,
		RoleStudent: row.RoleStudent, RoleAssistant: row.RoleAssistant, RoleAdmin: row.RoleAdmin, RoleTeacher: row.RoleTeacher}, nil
}

func (r *ReportRepo) EligibleUserIDs(ctx context.Context) ([]string, error) {
	rows, err := iamrepo.New(r.database.Querier(ctx)).ReportEligibleUserIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("iam report eligible ids: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, id := range rows {
		out = append(out, id)
	}
	return out, nil
}
