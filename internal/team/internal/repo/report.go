package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/team/app"
	teamrepo "jufe-algo/internal/team/internal/repo/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) TeamActivity(ctx context.Context, from, to time.Time) (app.ReportTeamActivity, error) {
	row, err := teamrepo.New(r.database.Querier(ctx)).ReportTeamActivity(ctx, teamrepo.ReportTeamActivityParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportTeamActivity{}, fmt.Errorf("team report activity: %w", err)
	}
	return app.ReportTeamActivity{TeamsActive: row.TeamsActive, TeamsCreated: row.TeamsCreated,
		MembersJoined: row.MembersJoined, ApplicationsCreated: row.ApplicationsCreated,
		ApplicationsApproved: row.ApplicationsApproved}, nil
}
