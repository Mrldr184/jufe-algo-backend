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
	calls      int
}

func (r *memLogRepo) ListOperationLogs(_ context.Context, filter OperationLogFilter) ([]OperationLog, error) {
	r.lastFilter = filter
	r.calls++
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
	service := NewOperationLogService(repo, nil)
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
	page, err := NewOperationLogService(repo, nil).List(context.Background(), OperationLogQuery{Limit: 2})
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if page.Next != nil {
		t.Fatalf("next cursor = %+v, want nil on the last page", page.Next)
	}
}

func TestOperationLogListEmptyPageIsNotNil(t *testing.T) {
	repo := &memLogRepo{}
	page, err := NewOperationLogService(repo, nil).List(context.Background(), OperationLogQuery{})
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
		_, err := NewOperationLogService(&memLogRepo{}, nil).List(context.Background(), OperationLogQuery{Limit: limit})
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
			_, err := NewOperationLogService(&memLogRepo{}, nil).List(context.Background(),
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
			_, err := NewOperationLogService(&memLogRepo{}, nil).List(context.Background(), tt.query)
			assertProblem(t, err, 400)
		})
	}
}

func TestOperationLogListPassesFilters(t *testing.T) {
	repo := &memLogRepo{}
	service := NewOperationLogService(repo, nil)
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
	_, err := NewOperationLogService(repo, nil).List(context.Background(), OperationLogQuery{})
	if err == nil || problem.AsError(err) != nil {
		t.Fatalf("List repo failure = %v, want opaque infra error", err)
	}
}

func logStrPtr(value string) *string { return &value }

// TestOperationLogActorKeywordAndTargetNames pins the shared IAM read-port use:
// actor name/username keyword resolves candidate ids, actor_id stays compatible
// and intersects, target_type=user gets target_name in one batch, and actor_name
// snapshots / target_id are never rewritten.
func TestOperationLogActorKeywordAndTargetNames(t *testing.T) {
	ctx := context.Background()
	actorID := uuid.New()
	targetID := uuid.New()
	unknownTarget := uuid.New()
	usernameOnly := uuid.New()
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	rows := []OperationLog{
		{ID: uuid.New(), ActorID: &actorID, ActorName: "旧快照", Action: "task.update",
			TargetType: logStrPtr("user"), TargetID: logStrPtr(targetID.String()), CreatedAt: base},
		{ID: uuid.New(), Action: "iam.profile.update", TargetType: logStrPtr("user"),
			TargetID: logStrPtr(unknownTarget.String()), CreatedAt: base.Add(-time.Minute)},
		{ID: uuid.New(), Action: "admin.class.create", TargetType: logStrPtr("class"),
			TargetID: logStrPtr("class-1"), CreatedAt: base.Add(-2 * time.Minute)},
		{ID: uuid.New(), Action: "iam.profile.update", TargetType: logStrPtr("user"),
			TargetID: logStrPtr(usernameOnly.String()), CreatedAt: base.Add(-3 * time.Minute)},
	}
	repo := &memLogRepo{rows: rows}
	users := &fakeUserDir{
		searchRows: []UserSummary{{ID: actorID.String(), Username: "alice", Name: "张三"}},
		summaries: map[string]UserSummary{
			targetID.String():     {ID: targetID.String(), Username: "bob", Name: "李四"},
			usernameOnly.String(): {ID: usernameOnly.String(), Username: "onlyuser", Name: ""},
			actorID.String():      {ID: actorID.String(), Username: "alice", Name: "张三"},
		},
	}
	page, err := NewOperationLogService(repo, users).List(ctx, OperationLogQuery{
		Limit: 20, ActorKeyword: "  alice ",
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if users.searchCalls != 1 || users.lastKeyword != "alice" || users.lastLimit != 201 {
		t.Fatalf("SearchUsers calls=%d keyword=%q limit=%d, want 1/alice/201",
			users.searchCalls, users.lastKeyword, users.lastLimit)
	}
	if len(repo.lastFilter.ActorIDs) != 1 || repo.lastFilter.ActorIDs[0] != actorID {
		t.Fatalf("repo actor candidates = %v, want [%s]", repo.lastFilter.ActorIDs, actorID)
	}
	if repo.lastFilter.ActorID != nil {
		t.Fatalf("repo actor_id = %v, want nil when only keyword is given", repo.lastFilter.ActorID)
	}
	if users.byIDCalls != 1 {
		t.Fatalf("GetUsersByIDs calls = %d, want one batched target lookup", users.byIDCalls)
	}
	if len(page.Items) != 4 {
		t.Fatalf("items = %d, want 4", len(page.Items))
	}
	if page.Items[0].ActorName != "旧快照" || page.Items[0].TargetID == nil || *page.Items[0].TargetID != targetID.String() {
		t.Fatalf("actor_name/target_id structure changed: %+v", page.Items[0])
	}
	if page.Items[0].TargetName == nil || *page.Items[0].TargetName != "李四" {
		t.Fatalf("user target name = %v, want 李四", page.Items[0].TargetName)
	}
	if page.Items[1].TargetName != nil {
		t.Fatalf("unknown user target_name = %v, want nil", *page.Items[1].TargetName)
	}
	if page.Items[2].TargetName != nil {
		t.Fatalf("class target_name = %v, want nil", *page.Items[2].TargetName)
	}
	if page.Items[3].TargetName == nil || *page.Items[3].TargetName != "onlyuser" {
		t.Fatalf("name-less user target_name = %v, want username fallback onlyuser", page.Items[3].TargetName)
	}
}

func TestOperationLogActorKeywordNoMatchSkipsRepo(t *testing.T) {
	repo := &memLogRepo{rows: logRows(2)}
	users := &fakeUserDir{searchRows: []UserSummary{}}
	page, err := NewOperationLogService(repo, users).List(context.Background(),
		OperationLogQuery{Limit: 20, ActorKeyword: "nobody"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 0 || page.Next != nil || page.Items == nil {
		t.Fatalf("page = %+v, want empty non-nil items and no next", page)
	}
	if repo.calls != 0 {
		t.Fatalf("repo calls = %d, want 0 for a keyword that matches nobody", repo.calls)
	}
	// Empty keyword never touches IAM and keeps the legacy actor_id-only path.
	if _, err := NewOperationLogService(&memLogRepo{rows: logRows(1)}, users).List(context.Background(),
		OperationLogQuery{Limit: 20}); err != nil {
		t.Fatalf("List without keyword: %v", err)
	}
	if users.searchCalls != 1 {
		t.Fatalf("SearchUsers calls = %d, want unchanged 1 for empty keyword", users.searchCalls)
	}
}

func TestOperationLogActorKeywordValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	// Too broad: >200 matching users is 400 INVALID_ARGUMENT.
	rows := make([]UserSummary, 0, 201)
	for i := 0; i < 201; i++ {
		rows = append(rows, UserSummary{ID: uuid.NewString(), Username: "same", Name: "同名"})
	}
	repo := &memLogRepo{}
	_, err := NewOperationLogService(repo, &fakeUserDir{searchRows: rows}).List(ctx,
		OperationLogQuery{Limit: 20, ActorKeyword: "同名"})
	if err == nil || problem.AsError(err) == nil || problem.AsError(err).Status != 400 {
		t.Fatalf("too broad keyword error = %v, want 400 INVALID_ARGUMENT", err)
	}
	if repo.calls != 0 {
		t.Fatalf("repo calls = %d, want 0", repo.calls)
	}
	for _, keyword := range []string{"张\n三", strings.Repeat("张", 65)} {
		_, err := NewOperationLogService(&memLogRepo{}, &fakeUserDir{}).List(ctx,
			OperationLogQuery{Limit: 20, ActorKeyword: keyword})
		if err == nil || problem.AsError(err) == nil || problem.AsError(err).Status != 400 {
			t.Fatalf("keyword %q error = %v, want 400", keyword, err)
		}
	}
	// IAM read failures propagate as infra errors, never as a silent empty page.
	if _, err := NewOperationLogService(&memLogRepo{}, &fakeUserDir{err: errors.New("iam down")}).List(ctx,
		OperationLogQuery{Limit: 20, ActorKeyword: "alice"}); err == nil {
		t.Fatal("SearchUsers failure must propagate")
	}
	target := uuid.NewString()
	userRows := []OperationLog{{ID: uuid.New(), TargetType: logStrPtr("user"), TargetID: logStrPtr(target)}}
	if _, err := NewOperationLogService(&memLogRepo{rows: userRows}, &fakeUserDir{err: errors.New("iam down")}).List(ctx,
		OperationLogQuery{Limit: 20}); err == nil {
		t.Fatal("target name lookup failure must propagate")
	}
}
