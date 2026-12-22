package http

// 同步作业 HTTP 适配层单测：活跃重复必须回契约的 409 ALREADY_EXISTS（不是 202 重放），
// 新建仍是 202 + Location + Retry-After；请求体缺失回 400 INVALID_ARGUMENT。

import (
	"context"
	"testing"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

const (
	syncJobTestUserID = "01a254d2-e24a-7ab7-8694-6ba00f83a001"
	syncJobTestJobID  = "01a254d2-e24a-7ab7-8694-6ba00f83a002"
)

type stubSyncSessions struct{ userID string }

func (s stubSyncSessions) UserID(context.Context) string { return s.userID }

type stubSyncRoles struct{ principal authz.Principal }

func (r stubSyncRoles) Principal(context.Context, string) (authz.Principal, error) {
	return r.principal, nil
}

type stubSyncJobs struct {
	createResult app.CreateResult
	createErr    error
	gotActor     authz.Principal
	gotInput     app.CreateSyncJobInput
	listPage     app.SyncJobPage
	listErr      error
	gotFilter    app.SyncJobFilter
}

func (s *stubSyncJobs) Create(_ context.Context, actor authz.Principal,
	input app.CreateSyncJobInput) (app.CreateResult, error) {
	s.gotActor, s.gotInput = actor, input
	return s.createResult, s.createErr
}

func (s *stubSyncJobs) Get(context.Context, authz.Principal, string) (app.SyncJob, error) {
	return app.SyncJob{}, nil
}

func (s *stubSyncJobs) List(_ context.Context, _ authz.Principal, filter app.SyncJobFilter) (app.SyncJobPage, error) {
	s.gotFilter = filter
	return s.listPage, s.listErr
}

func newSyncJobHandler(jobs SyncJobUseCase) *SyncJobHandler {
	return NewSyncJobHandler(
		stubSyncSessions{userID: syncJobTestUserID},
		stubSyncRoles{principal: authz.Principal{UserID: syncJobTestUserID, Role: authz.RoleStudent}},
		jobs,
	)
}

func syncJobRequest() privateapi.PostSyncJobRequestObject {
	platform := privateapi.SyncJobCreateRequestPlatform("CODEFORCES")
	return privateapi.PostSyncJobRequestObject{
		Body: &privateapi.SyncJobCreateRequest{
			Kind:     privateapi.SyncJobKind("MANUAL"),
			Platform: &platform,
		},
	}
}

func TestPostSyncJobActiveDuplicateIsConflict(t *testing.T) {
	jobs := &stubSyncJobs{createResult: app.CreateResult{
		Job:     app.SyncJob{ID: syncJobTestJobID, UserID: syncJobTestUserID},
		Created: false,
	}}
	response, err := newSyncJobHandler(jobs).PostSyncJob(context.Background(), syncJobRequest())
	if response != nil {
		t.Fatalf("duplicate create must not return a 202 body, got %T", response)
	}
	payload := problem.FromError(err)
	if payload.Status != 409 || payload.Code != problem.AlreadyExists {
		t.Fatalf("duplicate create = %d/%s，want 409/ALREADY_EXISTS", payload.Status, payload.Code)
	}
	if payload.Detail == "" {
		t.Fatal("409 ALREADY_EXISTS must carry a user-facing detail")
	}
}

func TestPostSyncJobCreatedReturns202WithHeaders(t *testing.T) {
	createdAt := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	jobs := &stubSyncJobs{createResult: app.CreateResult{
		Job: app.SyncJob{
			ID: syncJobTestJobID, UserID: syncJobTestUserID, Kind: "MANUAL",
			Status: "QUEUED", CreatedAt: createdAt,
		},
		Created: true,
	}}
	response, err := newSyncJobHandler(jobs).PostSyncJob(context.Background(), syncJobRequest())
	if err != nil {
		t.Fatalf("PostSyncJob: %v", err)
	}
	accepted, ok := response.(privateapi.PostSyncJob202JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want PostSyncJob202JSONResponse", response)
	}
	if accepted.Headers.Location == nil ||
		*accepted.Headers.Location != "/api/sync-jobs/"+syncJobTestJobID {
		t.Fatalf("Location = %v，want /api/sync-jobs/%s", accepted.Headers.Location, syncJobTestJobID)
	}
	if accepted.Headers.RetryAfter == nil || *accepted.Headers.RetryAfter <= 0 {
		t.Fatalf("Retry-After = %v，want a positive interval", accepted.Headers.RetryAfter)
	}
	if accepted.Body.Id.String() != syncJobTestJobID || accepted.Body.Kind != "MANUAL" {
		t.Fatalf("body = %+v", accepted.Body)
	}
	if jobs.gotInput.UserID != syncJobTestUserID || jobs.gotActor.UserID != syncJobTestUserID {
		t.Fatalf("create input = %+v actor = %+v，want the session user", jobs.gotInput, jobs.gotActor)
	}
	if jobs.gotInput.Platform == nil || *jobs.gotInput.Platform != "CODEFORCES" {
		t.Fatalf("platform = %v，want CODEFORCES", jobs.gotInput.Platform)
	}
}

func TestPostSyncJobMissingBodyIsInvalidArgument(t *testing.T) {
	response, err := newSyncJobHandler(&stubSyncJobs{}).PostSyncJob(context.Background(),
		privateapi.PostSyncJobRequestObject{})
	if response != nil {
		t.Fatalf("missing body must not return a response, got %T", response)
	}
	payload := problem.FromError(err)
	if payload.Status != 400 || payload.Code != problem.InvalidArgument {
		t.Fatalf("missing body = %d/%s，want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
	}
}
