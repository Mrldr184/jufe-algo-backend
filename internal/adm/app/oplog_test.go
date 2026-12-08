package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/problem"
)

// memLogRepo is an in-memory OperationLogRepo that records the query filter.
type memLogRepo struct {
	rows       []OperationLog
	lastFilter OperationLogFilter
	err        error
}

func (r *memLogRepo) ListOperationLogs(_ context.Context, filter OperationLogFilter) ([]OperationLog, error) {
	r.lastFilter = filter
	if r.err != nil {
		return nil, r.err
	}
	return r.rows, nil
}

func logRows(n int) []OperationLog {
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	rows := make([]OperationLog, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, OperationLog{
			ID: uuid.New(), Action: "admin.class.create",
			CreatedAt: base.Add(-time.Duration(i) * time.Minute),
		})
	}
	return rows
}

func TestOperationLogListAddsNextCursor(t *testing.T) {
	rows := logRows(3)
	repo := &memLogRepo{rows: rows}
	service := NewOperationLogService(repo)
	page, err := service.List(context.Background(), OperationLogQuery{Limit: 2})
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(page.Items))
	}
	if repo.lastFilter.PageSize != 3 {
		t.Fatalf("repo page size = %d, want limit+1 (3)", repo.lastFilter.PageSize)
	}
	if page.Next == nil {
		t.Fatal("next cursor = nil, want continuation")
	}
	if page.Next.ID != rows[1].ID || !page.Next.CreatedAt.Equal(rows[1].CreatedAt) {
		t.Fatalf("next cursor = %+v, want the last retained row %+v", page.Next, rows[1])
	}
}

func TestOperationLogListLastPage(t *testing.T) {
	repo := &memLogRepo{rows: logRows(2)}
	page, err := NewOperationLogService(repo).List(context.Background(), OperationLogQuery{Limit: 2})
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if page.Next != nil {
		t.Fatalf("next cursor = %+v, want nil on the last page", page.Next)
	}
}

func TestOperationLogListEmptyPageIsNotNil(t *testing.T) {
	repo := &memLogRepo{}
	page, err := NewOperationLogService(repo).List(context.Background(), OperationLogQuery{})
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if page.Items == nil {
		t.Fatal("items = nil, want [] for JSON []")
	}
	if repo.lastFilter.PageSize != OperationLogDefaultLimit+1 {
		t.Fatalf("default page size = %d, want %d", repo.lastFilter.PageSize, OperationLogDefaultLimit+1)
	}
}

func TestOperationLogListRejectsInvalidLimit(t *testing.T) {
	for _, limit := range []int{-1, OperationLogMaxLimit + 1} {
		_, err := NewOperationLogService(&memLogRepo{}).List(context.Background(), OperationLogQuery{Limit: limit})
		assertProblem(t, err, 400)
	}
}

func TestOperationLogListRejectsInvalidRange(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	same := now
	after := now.Add(time.Hour)
	for _, tt := range []struct {
		name string
		from *time.Time
		to   *time.Time
	}{
		{name: "from equals to", from: &now, to: &same},
		{name: "from after to", from: &after, to: &now},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewOperationLogService(&memLogRepo{}).List(context.Background(),
				OperationLogQuery{From: tt.from, To: tt.to})
			assertProblem(t, err, 400)
		})
	}
}

func TestOperationLogListRejectsOverlongFilters(t *testing.T) {
	tests := []struct {
		name  string
		query OperationLogQuery
	}{
		{name: "action", query: OperationLogQuery{Action: strings.Repeat("a", 129)}},
		{name: "target_type", query: OperationLogQuery{TargetType: strings.Repeat("a", 65)}},
		{name: "target_id", query: OperationLogQuery{TargetID: strings.Repeat("a", 129)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewOperationLogService(&memLogRepo{}).List(context.Background(), tt.query)
			assertProblem(t, err, 400)
		})
	}
}

func TestOperationLogListPassesFilters(t *testing.T) {
	repo := &memLogRepo{}
	service := NewOperationLogService(repo)
	actorID := uuid.New()
	beforeID := uuid.New()
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	before := from.Add(48 * time.Hour)
	query := OperationLogQuery{
		ActorID: &actorID, Action: "admin.system_config.update", TargetType: "system_config",
		TargetID: "register.invite_code.teacher", From: &from, To: &to,
		BeforeCreatedAt: &before, BeforeID: &beforeID, Limit: 10,
	}
	if _, err := service.List(context.Background(), query); err != nil {
		t.Fatalf("List = %v", err)
	}
	filter := repo.lastFilter
	if filter.ActorID == nil || *filter.ActorID != actorID {
		t.Fatalf("actor filter = %v, want %s", filter.ActorID, actorID)
	}
	if filter.Action != query.Action || filter.TargetType != query.TargetType || filter.TargetID != query.TargetID {
		t.Fatalf("string filters = %+v", filter)
	}
	if filter.From == nil || filter.To == nil || !filter.From.Equal(from) || !filter.To.Equal(to) {
		t.Fatalf("time filters = %+v", filter)
	}
	if filter.BeforeID == nil || *filter.BeforeID != beforeID || filter.BeforeCreatedAt == nil {
		t.Fatalf("cursor filters = %+v", filter)
	}
}

func TestOperationLogListRepoError(t *testing.T) {
	repo := &memLogRepo{err: errors.New("boom")}
	_, err := NewOperationLogService(repo).List(context.Background(), OperationLogQuery{})
	if err == nil || problem.AsError(err) != nil {
		t.Fatalf("List repo failure = %v, want opaque infra error", err)
	}
}
