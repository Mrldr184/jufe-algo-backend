package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

type fakeOverviewStore struct {
	snapshot app.OverviewSnapshot
	err      error
	loads    int
	userID   string
}

func (s *fakeOverviewStore) Load(_ context.Context, userID string) (app.OverviewSnapshot, error) {
	s.loads++
	s.userID = userID
	if s.err != nil {
		return app.OverviewSnapshot{}, s.err
	}
	return s.snapshot, nil
}

type fakeSubmissionCounter struct {
	counts map[string]int64
	err    error
	calls  int
	userID string
}

func (c *fakeSubmissionCounter) PlatformSubmissionCounts(_ context.Context, userID string) (map[string]int64, error) {
	c.calls++
	c.userID = userID
	if c.err != nil {
		return nil, c.err
	}
	return c.counts, nil
}

func TestSyncOverviewAssemblesSixRowsFromOneBulkRead(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	expires := now.Add(24 * time.Hour)
	account := app.Account{ID: bindingID, UserID: bindingUserID, Platform: "CODEFORCES", Username: "cf_handle", BoundAt: now.Add(-72 * time.Hour)}
	store := &fakeOverviewStore{snapshot: app.OverviewSnapshot{
		Accounts: []app.Account{account},
		Authorizations: []app.PluginAuthorization{
			{ID: "auth-1", UserID: bindingUserID, Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &expires},
			{ID: "auth-2", UserID: bindingUserID, Platform: "ATCODER", Status: "REVOKED"},
		},
		States:          []app.OverviewState{{Platform: "CODEFORCES", Status: "IDLE", LastSuccessAt: &now, PendingFullSync: true}},
		PluginSuccessAt: map[string]time.Time{"LUOGU": now.Add(-time.Hour)},
	}}
	counts := &fakeSubmissionCounter{counts: map[string]int64{"CODEFORCES": 12, "LUOGU": 3}}
	service := app.NewSyncOverviewService(store, counts, fakeClock{now: now})
	actor := authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent}

	view, err := service.Overview(context.Background(), actor)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if store.loads != 1 || counts.calls != 1 || store.userID != bindingUserID || counts.userID != bindingUserID {
		t.Fatalf("loads=%d counterCalls=%d users=%q/%q, want exactly one bulk read each", store.loads, counts.calls, store.userID, counts.userID)
	}
	if len(view.Items) != 6 || view.TotalCount != 6 || view.BoundCount != 2 {
		t.Fatalf("items/total/bound = %d/%d/%d, want 6/6/2", len(view.Items), view.TotalCount, view.BoundCount)
	}
	if !view.GeneratedAt.Equal(now) {
		t.Fatalf("generated_at = %s, want %s", view.GeneratedAt, now)
	}
	wantOrder := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}
	for index, row := range view.Items {
		if row.Platform != wantOrder[index] {
			t.Fatalf("items[%d] = %s, want %s", index, row.Platform, wantOrder[index])
		}
	}
	if view.Items[0].BindingState != "BOUND" || view.Items[0].SubmissionCount != 12 || view.Items[0].Account == nil {
		t.Fatalf("CODEFORCES row = %+v", view.Items[0])
	}
	if view.Items[1].BindingState != "AUTH_REVOKED" || view.Items[1].Bound || view.Items[1].Authorization == nil {
		t.Fatalf("ATCODER row = %+v", view.Items[1])
	}
	if view.Items[3].BindingState != "BOUND" || view.Items[3].SubmissionCount != 3 || view.Items[3].Account != nil ||
		view.Items[3].Sync.LastSuccessAt == nil || !view.Items[3].Sync.LastSuccessAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("LUOGU row = %+v", view.Items[3])
	}
	if view.Items[4].BindingState != "UNBOUND" || len(view.Items[4].Actions) != 1 || view.Items[4].Actions[0] != "PLUGIN_GUIDE" {
		t.Fatalf("QOJ row = %+v", view.Items[4])
	}
	// The response must never carry credential material.
	for _, row := range view.Items {
		if row.Authorization != nil && (row.Authorization.CodeHash != "" || row.Authorization.ClaimCodeHash != "" || row.Authorization.Challenge != "") {
			t.Fatalf("row %s leaked credential fields", row.Platform)
		}
	}
}

func TestSyncOverviewEmptySnapshotIsSixUnboundRows(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	service := app.NewSyncOverviewService(&fakeOverviewStore{}, nil, fakeClock{now: now})
	view, err := service.Overview(context.Background(), authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent})
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(view.Items) != 6 || view.BoundCount != 0 || view.TotalCount != 6 {
		t.Fatalf("items/bound/total = %d/%d/%d", len(view.Items), view.BoundCount, view.TotalCount)
	}
	for _, row := range view.Items {
		if row.Bound || row.BindingState == "BOUND" || row.Account != nil || row.Authorization != nil || row.Sync.Status != "NEVER" {
			t.Fatalf("unexpected unbound row: %+v", row)
		}
	}
}

func TestSyncOverviewAuthorizationAndErrors(t *testing.T) {
	store := &fakeOverviewStore{}
	counts := &fakeSubmissionCounter{}
	service := app.NewSyncOverviewService(store, counts, fakeClock{now: bindingNow})

	if _, err := service.Overview(context.Background(), authz.Principal{}); problem.FromError(err).Status != 401 {
		t.Fatalf("anonymous error = %v", err)
	}
	_, err := service.Overview(context.Background(), authz.Principal{UserID: bindingUserID, Role: authz.RoleTeacher})
	if payload := problem.FromError(err); payload.Status != 403 || payload.Code != problem.PermissionDenied {
		t.Fatalf("teacher error = %d/%s, want 403/PERMISSION_DENIED", payload.Status, payload.Code)
	}
	if store.loads != 0 || counts.calls != 0 {
		t.Fatalf("forbidden overview must not read: loads=%d counts=%d", store.loads, counts.calls)
	}

	loadErr := errors.New("db down")
	store.err = loadErr
	if _, err := service.Overview(context.Background(), authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent}); !errors.Is(err, loadErr) {
		t.Fatalf("store error = %v, want wrapped load error", err)
	}
	store.err = nil
	countErr := errors.New("counts down")
	counts.err = countErr
	if _, err := service.Overview(context.Background(), authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent}); !errors.Is(err, countErr) {
		t.Fatalf("counter error = %v, want wrapped count error", err)
	}
}

// TestSyncOverviewRunUsesOwningAuthorization locks F-3 at the app mapping layer:
// the run's AuthorizationID survives the snapshot index and liveness is judged against
// that grant, not against the newer live representative authorization.
func TestSyncOverviewRunUsesOwningAuthorization(t *testing.T) {
	now := bindingNow
	future := now.Add(24 * time.Hour)
	revokedAt := now.Add(-time.Hour)
	oldRevoked := app.PluginAuthorization{
		ID: "old-auth", UserID: bindingUserID, Platform: "LUOGU", Status: "REVOKED",
		ExpiresAt: &future, RevokedAt: &revokedAt, CreatedAt: now.Add(-72 * time.Hour),
	}
	newActive := app.PluginAuthorization{
		ID: "new-auth", UserID: bindingUserID, Platform: "LUOGU", Status: "ACTIVE",
		ExpiresAt: &future, CreatedAt: now.Add(-time.Hour),
	}
	activeSession := "ACTIVE"
	sessionExpiry := now.Add(20 * time.Minute)
	store := &fakeOverviewStore{snapshot: app.OverviewSnapshot{
		Authorizations: []app.PluginAuthorization{oldRevoked, newActive},
		LatestRuns: []app.OverviewRun{{
			Platform: "LUOGU", AuthorizationID: oldRevoked.ID, Status: "RUNNING",
			StartedAt: now.Add(-2 * time.Minute), SessionStatus: &activeSession, SessionExpiresAt: &sessionExpiry,
		}},
	}}
	service := app.NewSyncOverviewService(store, &fakeSubmissionCounter{}, fakeClock{now: now})
	view, err := service.Overview(context.Background(), authz.Principal{UserID: bindingUserID, Role: authz.RoleStudent})
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	luogu := view.Items[3]
	if luogu.Platform != "LUOGU" {
		t.Fatalf("items[3] = %s, want LUOGU", luogu.Platform)
	}
	if !luogu.Bound || luogu.BindingState != "BOUND" {
		t.Fatalf("binding = %v/%s, want true/BOUND from newer live authorization", luogu.Bound, luogu.BindingState)
	}
	if luogu.Authorization == nil || luogu.Authorization.ID != newActive.ID {
		t.Fatalf("representative authorization = %+v, want new-auth", luogu.Authorization)
	}
	if luogu.Sync.Status != "FAILED" || luogu.FailureCode == nil || *luogu.FailureCode != "revoked" {
		t.Fatalf("sync = %s/%v, want FAILED/revoked (run owned by revoked old-auth)", luogu.Sync.Status, luogu.FailureCode)
	}
}
