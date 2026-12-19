package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/task/app"
	taskrepo "jufe-algo/internal/task/internal/repo/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) TaskCounts(ctx context.Context, from, to time.Time) (app.ReportTasksData, error) {
	row, err := taskrepo.New(r.database.Querier(ctx)).ReportTaskCounts(ctx, taskrepo.ReportTaskCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportTasksData{}, fmt.Errorf("task report counts: %w", err)
	}
	return app.ReportTasksData{TasksCreated: row.TasksCreated, TasksDue: row.TasksDue, TasksArchived: row.TasksArchived, ManualChecks: row.ManualChecks}, nil
}

func (r *ReportRepo) DueTasks(ctx context.Context, from, to time.Time) ([]app.ReportDueTaskRow, error) {
	rows, err := taskrepo.New(r.database.Querier(ctx)).ReportDueTasks(ctx, taskrepo.ReportDueTasksParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("task report due tasks: %w", err)
	}
	out := make([]app.ReportDueTaskRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportDueTaskRow{ID: row.ID.String(), Title: row.Title, Status: row.Status, DueAt: row.DueAt})
	}
	return out, nil
}
