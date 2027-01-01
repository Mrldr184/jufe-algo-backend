package http

// 创建同步作业的 user_id 权限链路（handler -> app 授权矩阵）：
// ADMIN 可为他人建单；STUDENT/ASSISTANT 填他人 → 403；TEACHER 一律 403；
// 省略 user_id 时默认本人。

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

const (
	permStudentID   = "01a254d2-e24a-7ab7-8694-6ba00f83c001"
	permAssistantID = "01a254d2-e24a-7ab7-8694-6ba00f83c002"
	permTeacherID   = "01a254d2-e24a-7ab7-8694-6ba00f83c003"
	permAdminID     = "01a254d2-e24a-7ab7-8694-6ba00f83c004"
	permOtherID     = "01a254d2-e24a-7ab7-8694-6ba00f83c005"
	permJobID       = "01a254d2-e24a-7ab7-8694-6ba00f83c006"
)

// permStore is the minimal in-memory SyncJobStore for the create path.
type permStore struct{ inserted []app.SyncJob }

func (s *permStore) Insert(_ context.Context, job app.SyncJob) (app.SyncJob, bool, error) {
	job.Status = "QUEUED"
	job.CreatedAt = time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	s.inserted = append(s.inserted, job)
	return job, true, nil
}

func (s *permStore) GetByID(context.Context, string) (app.SyncJob, error) {
	return app.SyncJob{}, app.ErrSyncJobNotFound
}

func (s *permStore) GetActive(context.Context, string, string, *string) (app.SyncJob, error) {
	return app.SyncJob{}, app.ErrSyncJobNotFound
}

func (s *permStore) List(context.Context, app.SyncJobFilter) ([]app.SyncJob, error) {
	return nil, nil
}

func (s *permStore) MarkRunning(context.Context, string) (bool, error)   { return false, nil }
func (s *permStore) MarkSucceeded(context.Context, string) (bool, error) { return false, nil }

func (s *permStore) MarkFailed(context.Context, string, string, string) (bool, error) {
	return false, nil
}

func (s *permStore) SetRiverJobID(context.Context, string, int64) error { return nil }

func (s *permStore) ExpireStale(context.Context, time.Duration) ([]app.SyncJob, error) {
	return nil, nil
}

type permTxRunner struct{}

func (permTxRunner) WithTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type permEnqueuer struct{}

func (permEnqueuer) InsertTx(context.Context, app.SyncJobEnvelope) (int64, error) { return 1, nil }

type permClock struct{}

func (permClock) Now() time.Time                  { return time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC) }
func (permClock) Since(t time.Time) time.Duration { return permClock{}.Now().Sub(t) }

type permIDs struct{}

func (permIDs) New() (uuid.UUID, error) { return uuid.MustParse(permJobID), nil }

func newPermSyncJobService(store app.SyncJobStore) *app.SyncJobService {
	return app.NewSyncJobService(store, permTxRunner{}, permEnqueuer{}, nil, permClock{}, permIDs{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func syncJobRequestFor(target *uuid.UUID) privateapi.PostSyncJobRequestObject {
	platform := privateapi.SyncJobCreateRequestPlatform("CODEFORCES")
	return privateapi.PostSyncJobRequestObject{
		Body: &privateapi.SyncJobCreateRequest{
			Kind:     privateapi.SyncJobKind("MANUAL"),
			Platform: &platform,
			UserId:   target,
		},
	}
}

func TestPostSyncJobUserIDAuthorization(t *testing.T) {
	other := uuid.MustParse(permOtherID)
	student := authz.Principal{UserID: permStudentID, Role: authz.RoleStudent}
	assistant := authz.Principal{UserID: permAssistantID, Role: authz.RoleAssistant}
	teacher := authz.Principal{UserID: permTeacherID, Role: authz.RoleTeacher}
	admin := authz.Principal{UserID: permAdminID, Role: authz.RoleAdmin}

	cases := []struct {
		name       string
		actor      authz.Principal
		target     *uuid.UUID
		wantStatus int // 0 = 202 created
		wantUser   string
	}{
		{name: "admin creates for other", actor: admin, target: &other, wantStatus: 202, wantUser: permOtherID},
		{name: "student creates for other", actor: student, target: &other, wantStatus: 403},
		{name: "assistant creates for other", actor: assistant, target: &other, wantStatus: 403},
		{name: "teacher creates for other", actor: teacher, target: &other, wantStatus: 403},
		{name: "teacher creates for self", actor: teacher, wantStatus: 403},
		{name: "student omits user_id", actor: student, wantStatus: 202, wantUser: permStudentID},
		{name: "admin omits user_id", actor: admin, wantStatus: 202, wantUser: permAdminID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &permStore{}
			handler := NewSyncJobHandler(newPermSyncJobService(store))
			response, err := handler.PostSyncJob(actorContext(tc.actor), syncJobRequestFor(tc.target))
			if tc.wantStatus != 202 {
				if response != nil {
					t.Fatalf("denied create must not return a response, got %T", response)
				}
				payload := problem.FromError(err)
				if payload.Status != tc.wantStatus || payload.Code != problem.PermissionDenied {
					t.Fatalf("denied create = %d/%s（%v），want %d/PERMISSION_DENIED",
						payload.Status, payload.Code, err, tc.wantStatus)
				}
				if len(store.inserted) != 0 {
					t.Fatalf("denied create inserted %d job(s)", len(store.inserted))
				}
				return
			}
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			if _, ok := response.(privateapi.PostSyncJob202JSONResponse); !ok {
				t.Fatalf("response = %T, want PostSyncJob202JSONResponse", response)
			}
			if len(store.inserted) != 1 || store.inserted[0].UserID != tc.wantUser {
				t.Fatalf("inserted = %+v，want one job for %s", store.inserted, tc.wantUser)
			}
		})
	}
}
