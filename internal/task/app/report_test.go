package app

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
)

type reportStoreStub struct {
	counts ReportTasksData
	due    []ReportDueTaskRow
	dueHit int
}

func (s *reportStoreStub) TaskCounts(context.Context, time.Time, time.Time) (ReportTasksData, error) {
	return s.counts, nil
}
func (s *reportStoreStub) DueTasks(context.Context, time.Time, time.Time) ([]ReportDueTaskRow, error) {
	s.dueHit++
	return s.due, nil
}

type reportStatsStub struct {
	actor authz.Principal
	ids   []string
}

func (s *reportStatsStub) Statistics(_ context.Context, actor authz.Principal, taskID string) (TaskStatistics, error) {
	s.actor = actor
	s.ids = append(s.ids, taskID)
	return TaskStatistics{TotalMembers: 5, CompletedMembers: 2}, nil
}

func TestReportTasksUsesRealActorAndStatistics(t *testing.T) {
	store := &reportStoreStub{counts: ReportTasksData{TasksCreated: 3, TasksDue: 2}, due: []ReportDueTaskRow{{ID: "task-1", Title: "T", Status: "ACTIVE", DueAt: time.Now()}}}
	stats := &reportStatsStub{}
	actor := authz.Principal{UserID: "admin-1", Name: "管理员", Role: authz.RoleAdmin}
	got, err := NewReportService(store, stats).ReportTasks(context.Background(), actor, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if store.dueHit != 1 || stats.actor != actor || len(stats.ids) != 1 || stats.ids[0] != "task-1" {
		t.Fatalf("actor=%+v ids=%v", stats.actor, stats.ids)
	}
	if len(got.Due) != 1 || got.Due[0].TotalMembers != 5 || got.Due[0].DoneMembers != 2 || got.TasksCreated != 3 {
		t.Fatalf("got=%+v", got)
	}
}
