package app

import (
	"context"
	"time"

	"jufe-algo/internal/platform/authz"
)

// ReportTasksData is TASK's read-only projection for the admin period report.
type ReportTasksData struct {
	TasksCreated, TasksDue, TasksArchived, ManualChecks int64
	Due                                                 []ReportDueTaskRow
}

type ReportDueTaskRow struct {
	ID, Title, Status         string
	DueAt                     time.Time
	TotalMembers, DoneMembers int64
}

type ReportStore interface {
	TaskCounts(ctx context.Context, from, to time.Time) (ReportTasksData, error)
	DueTasks(ctx context.Context, from, to time.Time) ([]ReportDueTaskRow, error)
}

// ReportStatisticsSource is the narrow Statistics seam; *Service implements it.
type ReportStatisticsSource interface {
	Statistics(ctx context.Context, actor authz.Principal, taskID string) (TaskStatistics, error)
}

// ReportService reuses TASK's Statistics with the real caller actor.
type ReportService struct {
	store      ReportStore
	statistics ReportStatisticsSource
}

func NewReportService(store ReportStore, statistics ReportStatisticsSource) *ReportService {
	return &ReportService{store: store, statistics: statistics}
}

func (s *ReportService) ReportTasks(ctx context.Context, actor authz.Principal, from, to time.Time) (ReportTasksData, error) {
	out, err := s.store.TaskCounts(ctx, from, to)
	if err != nil {
		return ReportTasksData{}, err
	}
	rows, err := s.store.DueTasks(ctx, from, to)
	if err != nil {
		return ReportTasksData{}, err
	}
	for _, row := range rows {
		stats, err := s.statistics.Statistics(ctx, actor, row.ID)
		if err != nil {
			return ReportTasksData{}, err
		}
		row.TotalMembers = int64(stats.TotalMembers)
		row.DoneMembers = int64(stats.CompletedMembers)
		out.Due = append(out.Due, row)
	}
	return out, nil
}
