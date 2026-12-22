package app_test

// 同步作业权限矩阵（《权限与可见性》）：oj_account.bind/sync 是本人范围；manage_other 仅 ADMIN；
// TEACHER 无 OJ 账号（一律 403）。这组表驱动用例锁定 Create/Get/List 三条路径，
// 防止再退化为「isStaff 放行助教/教师」。

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

const (
	authzStudentID   = "01a254d2-e24a-7ab7-8694-6ba00f830001"
	authzAssistantID = "01a254d2-e24a-7ab7-8694-6ba00f830002"
	authzTeacherID   = "01a254d2-e24a-7ab7-8694-6ba00f830003"
	authzAdminID     = "01a254d2-e24a-7ab7-8694-6ba00f830004"
	authzOtherID     = "01a254d2-e24a-7ab7-8694-6ba00f830005"
	authzJobID       = "01a254d2-e24a-7ab7-8694-6ba00f830006"
)

var (
	authzStudent   = authz.Principal{UserID: authzStudentID, Role: authz.RoleStudent}
	authzAssistant = authz.Principal{UserID: authzAssistantID, Role: authz.RoleAssistant}
	authzTeacher   = authz.Principal{UserID: authzTeacherID, Role: authz.RoleTeacher}
	authzAdmin     = authz.Principal{UserID: authzAdminID, Role: authz.RoleAdmin}
)

// authzStore wraps the shared fake to capture the List filter.
type authzStore struct {
	*fakeStore
	lastFilter app.SyncJobFilter
}

func (s *authzStore) List(ctx context.Context, filter app.SyncJobFilter) ([]app.SyncJob, error) {
	s.lastFilter = filter
	return s.fakeStore.List(ctx, filter)
}

func authzService(store app.SyncJobStore) *app.SyncJobService {
	return app.NewSyncJobService(store, fakeTxRunner{}, &fakeEnqueuer{}, nil,
		fakeClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)},
		&fakeIDs{next: uuid.MustParse(authzJobID)}, testLogger())
}

func assertDenied(t *testing.T, err error, wantStatus int, wantCode problem.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %d/%s, got nil error", wantStatus, wantCode)
	}
	payload := problem.FromError(err)
	if payload.Status != wantStatus || payload.Code != wantCode {
		t.Fatalf("error = %d/%s（%v），want %d/%s", payload.Status, payload.Code, err, wantStatus, wantCode)
	}
}

func TestSyncJobCreateAuthorizationMatrix(t *testing.T) {
	cases := []struct {
		name       string
		actor      authz.Principal
		target     string
		wantStatus int // 0 = allowed
	}{
		{name: "student self", actor: authzStudent, target: authzStudentID},
		{name: "student other", actor: authzStudent, target: authzOtherID, wantStatus: 403},
		{name: "assistant self", actor: authzAssistant, target: authzAssistantID},
		{name: "assistant other", actor: authzAssistant, target: authzOtherID, wantStatus: 403},
		{name: "teacher self", actor: authzTeacher, target: authzTeacherID, wantStatus: 403},
		{name: "teacher other", actor: authzTeacher, target: authzOtherID, wantStatus: 403},
		{name: "admin self", actor: authzAdmin, target: authzAdminID},
		{name: "admin other", actor: authzAdmin, target: authzOtherID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := authzService(newFakeStore())
			result, err := svc.Create(context.Background(), tc.actor,
				app.CreateSyncJobInput{UserID: tc.target, Kind: "MANUAL"})
			if tc.wantStatus != 0 {
				assertDenied(t, err, tc.wantStatus, problem.PermissionDenied)
				return
			}
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if !result.Created {
				t.Fatalf("Create must report created=true, got %+v", result)
			}
		})
	}
}

func TestSyncJobGetAuthorizationMatrix(t *testing.T) {
	cases := []struct {
		name       string
		actor      authz.Principal
		owner      string
		wantStatus int // 0 = allowed
		wantCode   problem.Code
	}{
		{name: "student own", actor: authzStudent, owner: authzStudentID},
		{name: "student other", actor: authzStudent, owner: authzOtherID, wantStatus: 404, wantCode: problem.NotFound},
		{name: "assistant own", actor: authzAssistant, owner: authzAssistantID},
		{name: "assistant other", actor: authzAssistant, owner: authzOtherID, wantStatus: 404, wantCode: problem.NotFound},
		{name: "teacher own", actor: authzTeacher, owner: authzTeacherID, wantStatus: 403, wantCode: problem.PermissionDenied},
		{name: "teacher other", actor: authzTeacher, owner: authzOtherID, wantStatus: 403, wantCode: problem.PermissionDenied},
		{name: "admin other", actor: authzAdmin, owner: authzOtherID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			store.jobs[authzJobID] = app.SyncJob{ID: authzJobID, UserID: tc.owner, Status: domain.JobQueued}
			svc := authzService(store)
			job, err := svc.Get(context.Background(), tc.actor, authzJobID)
			if tc.wantStatus != 0 {
				assertDenied(t, err, tc.wantStatus, tc.wantCode)
				return
			}
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if job.ID != authzJobID {
				t.Fatalf("job id = %s, want %s", job.ID, authzJobID)
			}
		})
	}
}

func TestSyncJobListAuthorizationMatrix(t *testing.T) {
	other := authzOtherID
	cases := []struct {
		name       string
		actor      authz.Principal
		filterUser *string
		wantStatus int
		wantFilter *string // nil means "all jobs" (admin without filter)
		wantSelf   bool
	}{
		{name: "student defaults to self", actor: authzStudent, wantSelf: true},
		{name: "student self filter", actor: authzStudent, filterUser: authzStrPtr(authzStudentID), wantSelf: true},
		{name: "student other filter", actor: authzStudent, filterUser: &other, wantStatus: 403},
		{name: "assistant other filter", actor: authzAssistant, filterUser: &other, wantStatus: 403},
		{name: "teacher no filter", actor: authzTeacher, wantStatus: 403},
		{name: "teacher other filter", actor: authzTeacher, filterUser: &other, wantStatus: 403},
		{name: "admin no filter sees all", actor: authzAdmin},
		{name: "admin other filter", actor: authzAdmin, filterUser: &other, wantFilter: &other},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := newFakeStore()
			store := &authzStore{fakeStore: base}
			svc := authzService(store)
			_, err := svc.List(context.Background(), tc.actor, app.SyncJobFilter{Limit: 20, UserID: tc.filterUser})
			if tc.wantStatus != 0 {
				assertDenied(t, err, tc.wantStatus, problem.PermissionDenied)
				return
			}
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			switch {
			case tc.wantSelf:
				if store.lastFilter.UserID == nil || *store.lastFilter.UserID != tc.actor.UserID {
					t.Fatalf("List filter user = %v，want self %s", store.lastFilter.UserID, tc.actor.UserID)
				}
			case tc.wantFilter != nil:
				if store.lastFilter.UserID == nil || *store.lastFilter.UserID != *tc.wantFilter {
					t.Fatalf("List filter user = %v，want %s", store.lastFilter.UserID, *tc.wantFilter)
				}
			default:
				if store.lastFilter.UserID != nil {
					t.Fatalf("List filter user = %v，want nil（管理员不带过滤时看全部）", store.lastFilter.UserID)
				}
			}
		})
	}
}

func authzStrPtr(value string) *string { return &value }
