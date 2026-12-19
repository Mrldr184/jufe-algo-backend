package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/oji/app"
	ojidb "jufe-algo/internal/oji/internal/repo/db"
)

type ReportRepo struct {
	src func(context.Context) ojidb.DBTX
}

func NewReportRepo(src func(context.Context) ojidb.DBTX) *ReportRepo { return &ReportRepo{src: src} }

func (r *ReportRepo) ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (app.ReportOJIState, error) {
	q := ojidb.New(r.src(ctx))
	bindings, err := q.ReportOJIStateBindings(ctx, ojidb.ReportOJIStateBindingsParams{EligibleUserIds: eligibleUserIDs, NowAt: now})
	if err != nil {
		return app.ReportOJIState{}, fmt.Errorf("oji report bindings: %w", err)
	}
	health, err := q.ReportOJISourceHealth(ctx)
	if err != nil {
		return app.ReportOJIState{}, fmt.Errorf("oji report source health: %w", err)
	}
	out := app.ReportOJIState{Bindings: make([]app.ReportBinding, 0, len(bindings)), SourceHealth: make([]app.ReportSourceHealth, 0, len(health))}
	for _, row := range bindings {
		out.Bindings = append(out.Bindings, app.ReportBinding{Platform: row.Platform, BoundMembers: row.BoundMembers})
	}
	for _, row := range health {
		out.SourceHealth = append(out.SourceHealth, app.ReportSourceHealth{Platform: row.Platform, Status: row.Status,
			LastUpstreamAt: row.LastUpstreamAt, ConsecutiveEmpty: int64(row.ConsecutiveEmpty), ConsecutiveFailed: int64(row.ConsecutiveFailed)})
	}
	return out, nil
}

func (r *ReportRepo) ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (app.ReportOJIWindow, error) {
	row, err := ojidb.New(r.src(ctx)).ReportOJIWindowCounts(ctx, ojidb.ReportOJIWindowCountsParams{FromAt: from, ToAt: to, EligibleUserIds: eligibleUserIDs})
	if err != nil {
		return app.ReportOJIWindow{}, fmt.Errorf("oji report window: %w", err)
	}
	return app.ReportOJIWindow{SyncJobsCreated: row.SyncJobsCreated, SyncJobsSucceeded: row.SyncJobsSucceeded,
		SyncJobsFailed: row.SyncJobsFailed, PluginRunsStarted: row.PluginRunsStarted, PluginRunsFailed: row.PluginRunsFailed,
		BindingsTouched: row.BindingsTouched}, nil
}
