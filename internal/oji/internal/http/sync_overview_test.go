package http

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/contractkit"
)

type overviewClock struct{ now time.Time }

func (c overviewClock) Now() time.Time { return c.now }

type overviewUseCase struct {
	view app.SyncOverviewView
	err  error
}

func (u overviewUseCase) Overview(context.Context, authz.Principal) (app.SyncOverviewView, error) {
	return u.view, u.err
}

type overviewBindings struct {
	unbindPlatformErr error
	unbindPlatforms   []string
}

func (b *overviewBindings) Create(context.Context, authz.Principal, string, string) (app.BindingView, error) {
	return app.BindingView{}, app.ErrAccountNotFound
}
func (b *overviewBindings) List(context.Context, authz.Principal) ([]app.BindingView, error) {
	return nil, nil
}
func (b *overviewBindings) Rebind(context.Context, authz.Principal, string, string) (app.BindingView, error) {
	return app.BindingView{}, app.ErrAccountNotFound
}
func (b *overviewBindings) SyncState(context.Context, authz.Principal, string) (app.SyncState, error) {
	return app.SyncState{}, app.ErrAccountNotFound
}
func (b *overviewBindings) Unbind(context.Context, authz.Principal, string) error {
	return app.ErrAccountNotFound
}
func (b *overviewBindings) UnbindPlatform(_ context.Context, _ authz.Principal, platform string) error {
	b.unbindPlatforms = append(b.unbindPlatforms, platform)
	return b.unbindPlatformErr
}

func TestGetOjSyncOverviewMapsUnifiedPayloadAndValidatesContract(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	expires := now.Add(24 * time.Hour)
	boundAt := now.Add(-48 * time.Hour)
	successAt := now.Add(-time.Hour)
	lastAttempt := now.Add(-2 * time.Hour)
	view := app.SyncOverviewView{
		GeneratedAt: now, BoundCount: 1, TotalCount: 6,
		Items: []domain.OverviewRow{
			{
				Platform: "LUOGU", Channel: "PLUGIN", Bound: true, BindingState: "BOUND",
				Account: &domain.AccountSummary{ID: probeAccountID, Username: "luogu_handle", BoundAt: boundAt},
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b1", Platform: "LUOGU",
					Status: "ACTIVE", Scope: "oj.sync",
					ExpiresAt: &expires, CreatedAt: now.Add(-72 * time.Hour),
				},
				Sync: domain.SyncSummary{
					Status: "RUNNING", LastSuccessAt: &successAt, LastAttemptAt: &lastAttempt,
				},
				SubmissionCount: 7,
				Actions:         []string{"VIEW_SYNC", "MANAGE_AUTHORIZATION", "UNBIND"},
			},
			{
				Platform: "ATCODER", Channel: "PLUGIN", Bound: false, BindingState: "AUTH_EXPIRED",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b2", Platform: "ATCODER",
					Status: "ACTIVE", ExpiresAt: timePtrForTest(now.Add(-time.Minute)),
				},
				Sync:    domain.SyncSummary{Status: "FAILED"},
				Actions: []string{"MANAGE_AUTHORIZATION", "PLUGIN_GUIDE", "UNBIND"},
			},
			{
				Platform: "CODEFORCES", Channel: "SERVER", Bound: false, BindingState: "UNBOUND",
				Sync: domain.SyncSummary{Status: "NEVER"}, Actions: []string{"BIND_ACCOUNT"},
			},
		},
	}
	handler := NewBindingHandler(probeSessions{userID: probeUserID}, probeRoles{},
		&overviewBindings{}, overviewUseCase{view: view})
	response, err := handler.GetOjSyncOverview(context.Background(), privateapi.GetOjSyncOverviewRequestObject{})
	if err != nil {
		t.Fatalf("GetOjSyncOverview: %v", err)
	}
	ok, isOK := response.(privateapi.GetOjSyncOverview200JSONResponse)
	if !isOK {
		t.Fatalf("response = %T, want 200 JSON response", response)
	}
	if len(ok.Items) != 3 || ok.BoundCount != 1 || ok.TotalCount != 6 || !ok.GeneratedAt.Equal(now) {
		t.Fatalf("overview header = %+v", ok)
	}
	luogu := ok.Items[0]
	if luogu.Platform != privateapi.PlatformLUOGU || luogu.Channel != privateapi.PLUGIN ||
		luogu.BindingState != privateapi.BOUND || !luogu.Bound ||
		luogu.Account == nil || luogu.Account.Username != "luogu_handle" ||
		luogu.Authorization == nil || luogu.Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusACTIVE ||
		luogu.Sync.Status != privateapi.OjSyncStatusRUNNING || luogu.SubmissionCount != 7 {
		t.Fatalf("LUOGU mapped row = %+v", luogu)
	}
	if luogu.FailureCode != nil || luogu.FailureMessage != nil {
		t.Fatalf("non-failed row must carry null failure fields: %+v", luogu)
	}
	atcoder := ok.Items[1]
	if atcoder.Authorization == nil || atcoder.Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusEXPIRED {
		t.Fatalf("ATCODER effective_status = %+v, want EXPIRED from server clock", atcoder.Authorization)
	}
	body, err := json.Marshal(ok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	first := decoded["items"].([]any)[0].(map[string]any)
	for _, key := range []string{"platform", "channel", "bound", "binding_state", "account", "authorization", "sync", "failure_code", "failure_message", "submission_count", "actions"} {
		if _, exists := first[key]; !exists {
			t.Fatalf("serialized row missing required member %q: %s", key, body)
		}
	}
	if first["failure_code"] != nil || first["failure_message"] != nil {
		t.Fatalf("null failure fields must serialize as JSON null: %s", body)
	}
	third := decoded["items"].([]any)[2].(map[string]any)
	if third["account"] != nil || third["authorization"] != nil {
		t.Fatalf("nullable account/authorization must be explicit null: %s", body)
	}
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	header := map[string][]string{"Content-Type": {"application/json"}}
	if err := contractkit.CheckResponse(doc, "getOjSyncOverview", 200, header, body); err != nil {
		t.Fatalf("overview response violates OpenAPI contract: %v", err)
	}
}

// TestOverviewEffectiveStatusUsesGeneratedAtAtExpiryBoundary locks F-2: effective_status
// on the overview must be judged at view.GeneratedAt (the instant the service used for
// bound/binding_state), so expiry exactly at and 1ns after that instant are unambiguous.
func TestOverviewEffectiveStatusUsesGeneratedAtAtExpiryBoundary(t *testing.T) {
	boundary := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	exact := boundary
	justAfter := boundary.Add(time.Nanosecond)
	view := app.SyncOverviewView{
		GeneratedAt: boundary, BoundCount: 0, TotalCount: 6,
		Items: []domain.OverviewRow{
			{
				Platform: "LUOGU", Channel: "PLUGIN", Bound: false, BindingState: "AUTH_EXPIRED",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b3", Platform: "LUOGU",
					Status: "ACTIVE", ExpiresAt: &exact,
				},
				Sync:    domain.SyncSummary{Status: "NEVER"},
				Actions: []string{"MANAGE_AUTHORIZATION", "PLUGIN_GUIDE", "UNBIND"},
			},
			{
				Platform: "QOJ", Channel: "PLUGIN", Bound: true, BindingState: "BOUND",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b4", Platform: "QOJ",
					Status: "ACTIVE", ExpiresAt: &justAfter,
				},
				Sync:    domain.SyncSummary{Status: "NEVER"},
				Actions: []string{"VIEW_SYNC", "MANAGE_AUTHORIZATION", "UNBIND"},
			},
		},
	}
	handler := NewBindingHandler(probeSessions{userID: probeUserID}, probeRoles{}, &overviewBindings{}, overviewUseCase{view: view})
	response, err := handler.GetOjSyncOverview(context.Background(), privateapi.GetOjSyncOverviewRequestObject{})
	if err != nil {
		t.Fatalf("GetOjSyncOverview: %v", err)
	}
	ok := response.(privateapi.GetOjSyncOverview200JSONResponse)
	if ok.Items[0].Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusEXPIRED {
		t.Fatalf("auth expiring exactly at generated_at = %s, want EXPIRED (must not be ACTIVE)", ok.Items[0].Authorization.EffectiveStatus)
	}
	if ok.Items[1].Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusACTIVE {
		t.Fatalf("auth expiring 1ns after generated_at = %s, want ACTIVE", ok.Items[1].Authorization.EffectiveStatus)
	}
	encoded, _ := json.Marshal(ok)
	doc, loadErr := contractkit.LoadSpec()
	if loadErr != nil {
		t.Fatalf("LoadSpec: %v", loadErr)
	}
	if checkErr := contractkit.CheckResponse(doc, "getOjSyncOverview", 200,
		map[string][]string{"Content-Type": {"application/json"}}, encoded); checkErr != nil {
		t.Fatalf("boundary overview violates contract: %v", checkErr)
	}
}

func TestDeleteOjPlatformBindingForwardsPlatformAndReturns204(t *testing.T) {
	bindings := &overviewBindings{}
	handler := NewBindingHandler(probeSessions{userID: probeUserID}, probeRoles{}, bindings,
		overviewUseCase{})
	response, err := handler.DeleteOjPlatformBinding(context.Background(),
		privateapi.DeleteOjPlatformBindingRequestObject{Platform: privateapi.PlatformLUOGU})
	if err != nil {
		t.Fatalf("DeleteOjPlatformBinding: %v", err)
	}
	if _, ok := response.(privateapi.DeleteOjPlatformBinding204Response); !ok {
		t.Fatalf("response = %T, want 204", response)
	}
	if len(bindings.unbindPlatforms) != 1 || bindings.unbindPlatforms[0] != "LUOGU" {
		t.Fatalf("unbind calls = %v, want [LUOGU]", bindings.unbindPlatforms)
	}

	bindings.unbindPlatformErr = app.ErrPlatformBindingNotFound
	_, err = handler.DeleteOjPlatformBinding(context.Background(),
		privateapi.DeleteOjPlatformBindingRequestObject{Platform: privateapi.PlatformLUOGU})
	if payload := problem.FromError(err); payload.Status != 404 || payload.Code != problem.NotFound {
		t.Fatalf("not-found error maps to %d/%s, want 404/NOT_FOUND", payload.Status, payload.Code)
	}
}

type pluginAuthUseCase struct {
	rows []app.PluginAuthorization
	err  error
}

func (u pluginAuthUseCase) CreateGrant(context.Context, authz.Principal, string, string, string, string, string) (app.PluginGrant, error) {
	return app.PluginGrant{}, nil
}
func (u pluginAuthUseCase) List(context.Context, authz.Principal) ([]app.PluginAuthorization, error) {
	return u.rows, u.err
}
func (u pluginAuthUseCase) Revoke(context.Context, authz.Principal, string) error { return nil }
func (u pluginAuthUseCase) Claim(context.Context, string) (app.ClaimResult, error) {
	return app.ClaimResult{}, nil
}
func (u pluginAuthUseCase) Exchange(context.Context, app.TokenRequest) (app.TokenResult, error) {
	return app.TokenResult{}, nil
}

func TestGetPluginAuthorizationsIncludesServerDerivedEffectiveStatus(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Minute)
	revokedAt := now.Add(-time.Hour)
	rows := []app.PluginAuthorization{
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c1", Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &future},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c2", Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &past},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c3", Platform: "QOJ", Status: "ACTIVE", ExpiresAt: &future, RevokedAt: &revokedAt},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c4", Platform: "ATCODER", Status: "PENDING"},
	}
	handler := NewPluginAuthHandler(probeSessions{userID: probeUserID}, probeRoles{}, pluginAuthUseCase{rows: rows}, overviewClock{now: now})
	response, err := handler.GetPluginAuthorizations(context.Background(), privateapi.GetPluginAuthorizationsRequestObject{})
	if err != nil {
		t.Fatalf("GetPluginAuthorizations: %v", err)
	}
	body, ok := response.(privateapi.GetPluginAuthorizations200JSONResponse)
	if !ok {
		t.Fatalf("response = %T", response)
	}
	want := []privateapi.PluginAuthorizationEffectiveStatus{
		privateapi.PluginAuthorizationEffectiveStatusACTIVE,
		privateapi.PluginAuthorizationEffectiveStatusEXPIRED,
		privateapi.PluginAuthorizationEffectiveStatusREVOKED,
		privateapi.PluginAuthorizationEffectiveStatusPENDING,
	}
	if len(body.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(body.Items), len(want))
	}
	for index, status := range want {
		if body.Items[index].EffectiveStatus != status {
			t.Fatalf("items[%d].effective_status = %q, want %q", index, body.Items[index].EffectiveStatus, status)
		}
	}
	encoded, _ := json.Marshal(body)
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	if err := contractkit.CheckResponse(doc, "getPluginAuthorizations", 200,
		map[string][]string{"Content-Type": {"application/json"}}, encoded); err != nil {
		t.Fatalf("authorization list violates OpenAPI contract: %v", err)
	}
}

func timePtrForTest(value time.Time) *time.Time { return &value }
