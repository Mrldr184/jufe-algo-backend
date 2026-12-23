package app_test

// 同步作业的跨域用户解析（L2）：列表/详情/创建显示真实姓名与用户名，
// 姓名/用户名筛选经 IAM 读口解析候选用户，分页用 limit+1 判断 HasMore。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

type fakeSyncUsers struct {
	byIDCalls   int
	byIDLast    []string
	summaries   []iamapp.UserSummary
	searchCalls int
	searchLast  string
	searchLimit int
	searchRows  []iamapp.UserSummary
	err         error
}

func (f *fakeSyncUsers) GetUsersByIDs(_ context.Context, ids []string) ([]iamapp.UserSummary, error) {
	f.byIDCalls++
	f.byIDLast = append([]string(nil), ids...)
	if f.err != nil {
		return nil, f.err
	}
	return f.summaries, nil
}

func (f *fakeSyncUsers) SearchUsers(_ context.Context, keyword string, limit int) ([]iamapp.UserSummary, error) {
	f.searchCalls++
	f.searchLast, f.searchLimit = keyword, limit
	if f.err != nil {
		return nil, f.err
	}
	return f.searchRows, nil
}

func usersService(store *fakeStore, users app.SyncJobUserReader) *app.SyncJobService {
	ids := &fakeIDs{next: uuid.MustParse("01a254d2-e24a-7ab7-8694-6ba00f83b95e")}
	return app.NewSyncJobService(store, fakeTxRunner{}, &fakeEnqueuer{}, users,
		fakeClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}, ids, testLogger())
}

const (
	syncUsersU1 = "01a254d2-e24a-7ab7-8694-6ba00f83d001"
	syncUsersU2 = "01a254d2-e24a-7ab7-8694-6ba00f83d002"
)

func requireInvalidArgument(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	payload := problem.FromError(err)
	if payload.Status != 400 || payload.Code != problem.InvalidArgument {
		t.Fatalf("error = %d/%s (%v), want 400/INVALID_ARGUMENT", payload.Status, payload.Code, err)
	}
}

func TestSyncJobListEnrichesUsersInOneBatch(t *testing.T) {
	store := newFakeStore()
	store.listResult = []app.SyncJob{
		{ID: "j1", UserID: syncUsersU1, Status: domain.JobSucceeded, CreatedAt: time.Unix(30, 0)},
		{ID: "j2", UserID: syncUsersU2, Status: domain.JobFailed, CreatedAt: time.Unix(20, 0)},
		{ID: "j3", UserID: syncUsersU1, Status: domain.JobQueued, CreatedAt: time.Unix(10, 0)},
	}
	users := &fakeSyncUsers{summaries: []iamapp.UserSummary{
		{ID: syncUsersU1, Username: "alice", Name: "张三"},
		{ID: syncUsersU2, Username: "bob", Name: "李四"},
	}}
	page, err := usersService(store, users).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 2})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 2 || !page.HasMore {
		t.Fatalf("page = %d items hasMore=%v, want 2/true (limit+1 detection)", len(page.Items), page.HasMore)
	}
	if page.Items[0].Name != "张三" || page.Items[0].Username != "alice" ||
		page.Items[1].Name != "李四" || page.Items[1].Username != "bob" {
		t.Fatalf("enriched items = %+v", page.Items)
	}
	if users.byIDCalls != 1 || len(users.byIDLast) != 2 {
		t.Fatalf("GetUsersByIDs calls=%d ids=%v, want one batch of 2 unique users", users.byIDCalls, users.byIDLast)
	}
	if store.lastFilter.Limit != 2 {
		t.Fatalf("store limit = %d, want 2 (repo adds +1 itself)", store.lastFilter.Limit)
	}
}

func TestSyncJobListLeavesUnknownUserIdentityEmpty(t *testing.T) {
	store := newFakeStore()
	store.listResult = []app.SyncJob{{ID: "j1", UserID: syncUsersU2, Status: domain.JobFailed}}
	users := &fakeSyncUsers{summaries: []iamapp.UserSummary{{ID: syncUsersU1, Username: "alice", Name: "张三"}}}
	page, err := usersService(store, users).List(context.Background(), admin, app.SyncJobFilter{Limit: 20})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 1 || page.HasMore {
		t.Fatalf("page = %+v, want one item and no next page", page)
	}
	if page.Items[0].Username != "" || page.Items[0].Name != "" {
		t.Fatalf("unknown user identity = %q/%q, want empty strings", page.Items[0].Username, page.Items[0].Name)
	}
}

func TestSyncJobListKeywordResolvesCandidates(t *testing.T) {
	store := newFakeStore()
	store.listResult = []app.SyncJob{{ID: "j2", UserID: syncUsersU2, Status: domain.JobFailed}}
	users := &fakeSyncUsers{searchRows: []iamapp.UserSummary{{ID: syncUsersU2, Username: "bob", Name: "李四"}},
		summaries: []iamapp.UserSummary{{ID: syncUsersU2, Username: "bob", Name: "李四"}}}
	keyword := "  bob "
	page, err := usersService(store, users).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if users.searchCalls != 1 || users.searchLast != "bob" || users.searchLimit != 201 {
		t.Fatalf("SearchUsers calls=%d keyword=%q limit=%d, want 1/bob/201",
			users.searchCalls, users.searchLast, users.searchLimit)
	}
	if len(store.lastFilter.UserIDs) != 1 || store.lastFilter.UserIDs[0] != syncUsersU2 {
		t.Fatalf("store candidate ids = %v, want [%s]", store.lastFilter.UserIDs, syncUsersU2)
	}
	if store.lastFilter.UserKeyword == nil || *store.lastFilter.UserKeyword != "bob" {
		t.Fatalf("store keyword = %v, want trimmed bob", store.lastFilter.UserKeyword)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "李四" {
		t.Fatalf("items = %+v, want enriched bob job", page.Items)
	}
}

func TestSyncJobListKeywordNoMatchReturnsEmptyPage(t *testing.T) {
	store := newFakeStore()
	users := &fakeSyncUsers{searchRows: []iamapp.UserSummary{}}
	keyword := "nobody"
	page, err := usersService(store, users).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 0 || page.HasMore || page.Items == nil {
		t.Fatalf("page = %+v, want empty non-nil items and no next page", page)
	}
	if store.listCalls != 0 {
		t.Fatalf("store list calls = %d, want 0 for a keyword that matches nobody", store.listCalls)
	}
}

func TestSyncJobListKeywordTooBroadIsInvalidArgument(t *testing.T) {
	store := newFakeStore()
	rows := make([]iamapp.UserSummary, 0, 201)
	for i := 0; i < 201; i++ {
		rows = append(rows, iamapp.UserSummary{ID: uuid.NewString(), Username: "u" + string(rune('a'+i%26)), Name: "同名"})
	}
	keyword := "同名"
	_, err := usersService(store, &fakeSyncUsers{searchRows: rows}).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
	requireInvalidArgument(t, err)
	if store.listCalls != 0 {
		t.Fatalf("store list calls = %d, want 0 when keyword is too broad", store.listCalls)
	}
}

func TestSyncJobListKeywordScopesNonAdminToSelf(t *testing.T) {
	student := authz.Principal{UserID: syncUsersU1, Role: authz.RoleStudent}
	keyword := "alice"
	t.Run("own name matches", func(t *testing.T) {
		store := newFakeStore()
		store.listResult = []app.SyncJob{{ID: "j1", UserID: syncUsersU1, Status: domain.JobSucceeded}}
		users := &fakeSyncUsers{
			searchRows: []iamapp.UserSummary{{ID: syncUsersU1, Username: "alice", Name: "张三"},
				{ID: syncUsersU2, Username: "alice2", Name: "张三丰"}},
			summaries: []iamapp.UserSummary{{ID: syncUsersU1, Username: "alice", Name: "张三"}},
		}
		page, err := usersService(store, users).List(context.Background(), student,
			app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(page.Items) != 1 || page.Items[0].Name != "张三" {
			t.Fatalf("items = %+v, want own enriched job", page.Items)
		}
		if len(store.lastFilter.UserIDs) != 1 || store.lastFilter.UserIDs[0] != syncUsersU1 {
			t.Fatalf("candidate ids = %v, want only self %s", store.lastFilter.UserIDs, syncUsersU1)
		}
	})
	t.Run("other name only yields empty page", func(t *testing.T) {
		store := newFakeStore()
		users := &fakeSyncUsers{searchRows: []iamapp.UserSummary{{ID: syncUsersU2, Username: "bob", Name: "李四"}}}
		page, err := usersService(store, users).List(context.Background(), student,
			app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(page.Items) != 0 || page.HasMore {
			t.Fatalf("page = %+v, want empty page", page)
		}
		if store.listCalls != 0 {
			t.Fatalf("store list calls = %d, want 0 (no cross-user probing)", store.listCalls)
		}
	})
}

func TestSyncJobGetAndCreateEnrichIdentity(t *testing.T) {
	store := newFakeStore()
	store.jobs["j1"] = app.SyncJob{ID: "j1", UserID: syncUsersU1, Status: domain.JobQueued}
	users := &fakeSyncUsers{summaries: []iamapp.UserSummary{
		{ID: syncUsersU1, Username: "alice", Name: "张三"},
		{ID: admin.UserID, Username: "root", Name: "管理员"},
	}}
	svc := usersService(store, users)
	job, err := svc.Get(context.Background(), admin, "j1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if job.Username != "alice" || job.Name != "张三" {
		t.Fatalf("Get identity = %q/%q, want alice/张三", job.Username, job.Name)
	}
	result, err := svc.Create(context.Background(), admin, app.CreateSyncJobInput{Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.Created || result.Job.Username != "root" || result.Job.Name != "管理员" {
		t.Fatalf("Create result = %+v, want enriched created job for the caller", result)
	}
}

func TestSyncJobCreateSurvivesEnrichmentFailure(t *testing.T) {
	store := newFakeStore()
	users := &fakeSyncUsers{err: errors.New("iam down")}
	result, err := usersService(store, users).Create(context.Background(), admin,
		app.CreateSyncJobInput{Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create must not fail after commit: %v", err)
	}
	if !result.Created || result.Job.Username != "" || result.Job.Name != "" {
		t.Fatalf("result = %+v, want created with empty identity", result)
	}
}

func TestSyncJobListLookupErrorsPropagate(t *testing.T) {
	store := newFakeStore()
	store.listResult = []app.SyncJob{{ID: "j1", UserID: syncUsersU1, Status: domain.JobSucceeded}}
	users := &fakeSyncUsers{err: errors.New("iam down")}
	if _, err := usersService(store, users).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20}); err == nil {
		t.Fatal("List must propagate IAM read errors")
	}
	keyword := "alice"
	if _, err := usersService(newFakeStore(), users).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20, UserKeyword: &keyword}); err == nil {
		t.Fatal("List must propagate IAM search errors")
	}
}

func TestSyncJobListInvalidStatusIsInvalidArgument(t *testing.T) {
	status := "BOGUS"
	_, err := usersService(newFakeStore(), nil).List(context.Background(), admin,
		app.SyncJobFilter{Limit: 20, Status: &status})
	requireInvalidArgument(t, err)
}

func TestSyncJobListRejectsControlOrOverlongKeyword(t *testing.T) {
	for _, raw := range []string{"张\n三", strings.Repeat("张", 65)} {
		keyword := raw
		_, err := usersService(newFakeStore(), &fakeSyncUsers{}).List(context.Background(), admin,
			app.SyncJobFilter{Limit: 20, UserKeyword: &keyword})
		requireInvalidArgument(t, err)
	}
}
