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

const (
	probeUserID    = "0192f0c4-7a3b-7c4d-8e9f-0000000f0001"
	probeAccountID = "0192f0c4-7a3b-7c4d-8e9f-0000000f00a1"
)

type overviewClock struct{ now time.Time }

func (c overviewClock) Now() time.Time                  { return c.now }
func (c overviewClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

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

func overview200(t *testing.T, view app.SyncOverviewView) (privateapi.GetOjSyncOverview200JSONResponse, []byte, map[string]any) {
	t.Helper()
	handler := NewBindingHandler(&overviewBindings{}, overviewUseCase{view: view})
	response, err := handler.GetOjSyncOverview(studentContext(probeUserID), privateapi.GetOjSyncOverviewRequestObject{})
	if err != nil {
		t.Fatalf("GetOjSyncOverview: %v", err)
	}
	ok, isOK := response.(privateapi.GetOjSyncOverview200JSONResponse)
	if !isOK {
		t.Fatalf("response = %T, want 200 JSON response", response)
	}
	body, err := json.Marshal(ok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return ok, body, decoded
}

func checkResponseContract(t *testing.T, operationID string, body []byte) {
	t.Helper()
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	if err := contractkit.CheckResponse(doc, operationID, 200,
		map[string][]string{"Content-Type": {"application/json"}}, body); err != nil {
		t.Fatalf("%s violates OpenAPI contract: %v", operationID, err)
	}
}

func TestGetOjSyncOverviewMapsUnifiedPayloadAndValidatesContract(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	expires := now.Add(24 * time.Hour)
	boundAt := now.Add(-48 * time.Hour)
	successAt := now.Add(-time.Hour)
	lastAttempt := now.Add(-2 * time.Hour)
	publicAccount := "123456"
	view := app.SyncOverviewView{
		GeneratedAt: now, BoundCount: 1, TotalCount: 6,
		Items: []domain.OverviewRow{
			{
				Platform: "LUOGU", Channel: "PLUGIN", Bound: true, BindingState: "BOUND",
				Account:       &domain.AccountSummary{ID: probeAccountID, Username: "luogu_handle", BoundAt: boundAt},
				PublicAccount: &publicAccount,
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b1", Platform: "LUOGU",
					Status: "ACTIVE", Scope: "oj.sync", ExpiresAt: &expires, CreatedAt: now.Add(-72 * time.Hour),
				},
				Sync:            domain.SyncSummary{Status: "RUNNING", LastSuccessAt: &successAt, LastAttemptAt: &lastAttempt},
				SubmissionCount: 7,
				Actions:         []string{"VIEW_SYNC", "MANAGE_AUTHORIZATION", "UNBIND"},
			},
			{
				Platform: "ATCODER", Channel: "PLUGIN", Bound: false, BindingState: "AUTH_EXPIRED",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b2", Platform: "ATCODER",
					Status: "ACTIVE", ExpiresAt: timePtrForTest(now.Add(-time.Minute)),
				},
				Sync: domain.SyncSummary{Status: "FAILED"}, Actions: []string{"MANAGE_AUTHORIZATION", "PLUGIN_GUIDE", "UNBIND"},
			},
			{
				Platform: "CODEFORCES", Channel: "SERVER", Bound: false, BindingState: "UNBOUND",
				Sync: domain.SyncSummary{Status: "NEVER"}, Actions: []string{"BIND_ACCOUNT"},
			},
		},
	}
	ok, body, decoded := overview200(t, view)
	if len(ok.Items) != 3 || ok.BoundCount != 1 || ok.TotalCount != 6 || !ok.GeneratedAt.Equal(now) {
		t.Fatalf("overview header = %+v", ok)
	}
	luogu := ok.Items[0]
	if luogu.Platform != privateapi.PlatformLUOGU || luogu.Channel != privateapi.PLUGIN ||
		luogu.BindingState != privateapi.BOUND || !luogu.Bound ||
		luogu.Account == nil || luogu.Account.Username != "luogu_handle" ||
		luogu.PublicAccount == nil || *luogu.PublicAccount != "123456" || luogu.Authorization == nil ||
		luogu.Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusACTIVE ||
		luogu.Sync.Status != privateapi.OjSyncStatusRUNNING || luogu.SubmissionCount != 7 ||
		luogu.FailureCode != nil || luogu.FailureMessage != nil {
		t.Fatalf("LUOGU mapped row = %+v", luogu)
	}
	if atcoder := ok.Items[1]; atcoder.Authorization == nil ||
		atcoder.Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusEXPIRED {
		t.Fatalf("ATCODER effective_status = %+v, want EXPIRED from server clock", atcoder.Authorization)
	}
	first := decoded["items"].([]any)[0].(map[string]any)
	for _, key := range []string{"platform", "channel", "bound", "binding_state", "account", "public_account", "authorization", "sync", "failure_code", "failure_message", "submission_count", "actions"} {
		if _, exists := first[key]; !exists {
			t.Fatalf("serialized row missing required member %q: %s", key, body)
		}
	}
	if first["public_account"] != "123456" {
		t.Fatalf("public_account = %v, want 123456: %s", first["public_account"], body)
	}
	if first["failure_code"] != nil || first["failure_message"] != nil {
		t.Fatalf("null failure fields must serialize as JSON null: %s", body)
	}
	if second := decoded["items"].([]any)[1].(map[string]any); second["public_account"] != nil {
		t.Fatalf("hidden public_account must be explicit null: %s", body)
	}
	if third := decoded["items"].([]any)[2].(map[string]any); third["account"] != nil ||
		third["public_account"] != nil || third["authorization"] != nil {
		t.Fatalf("nullable account/public_account/authorization must be explicit null: %s", body)
	}
	checkResponseContract(t, "getOjSyncOverview", body)
}

// TestOverviewEffectiveStatusUsesGeneratedAtAtExpiryBoundary locks F-2: effective_status
// on overview is judged at view.GeneratedAt (expiry exactly at boundary is EXPIRED).
func TestOverviewEffectiveStatusUsesGeneratedAtAtExpiryBoundary(t *testing.T) {
	boundary := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	exact, justAfter := boundary, boundary.Add(time.Nanosecond)
	view := app.SyncOverviewView{
		GeneratedAt: boundary, BoundCount: 0, TotalCount: 6,
		Items: []domain.OverviewRow{
			{
				Platform: "LUOGU", Channel: "PLUGIN", Bound: false, BindingState: "AUTH_EXPIRED",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b3", Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &exact,
				},
				Sync: domain.SyncSummary{Status: "NEVER"}, Actions: []string{"MANAGE_AUTHORIZATION", "PLUGIN_GUIDE", "UNBIND"},
			},
			{
				Platform: "QOJ", Channel: "PLUGIN", Bound: true, BindingState: "BOUND",
				Authorization: &app.PluginAuthorization{
					ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00b4", Platform: "QOJ", Status: "ACTIVE", ExpiresAt: &justAfter,
				},
				Sync: domain.SyncSummary{Status: "NEVER"}, Actions: []string{"VIEW_SYNC", "MANAGE_AUTHORIZATION", "UNBIND"},
			},
		},
	}
	ok, body, _ := overview200(t, view)
	if ok.Items[0].Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusEXPIRED ||
		ok.Items[1].Authorization.EffectiveStatus != privateapi.PluginAuthorizationEffectiveStatusACTIVE {
		t.Fatalf("boundary effective statuses = %s/%s, want EXPIRED/ACTIVE",
			ok.Items[0].Authorization.EffectiveStatus, ok.Items[1].Authorization.EffectiveStatus)
	}
	checkResponseContract(t, "getOjSyncOverview", body)
}

func TestDeleteOjPlatformBindingForwardsPlatformAndReturns204(t *testing.T) {
	bindings := &overviewBindings{}
	handler := NewBindingHandler(bindings, overviewUseCase{})
	response, err := handler.DeleteOjPlatformBinding(studentContext(probeUserID),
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
	_, err = handler.DeleteOjPlatformBinding(studentContext(probeUserID),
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
	future, past, revokedAt := now.Add(time.Hour), now.Add(-time.Minute), now.Add(-time.Hour)
	rows := []app.PluginAuthorization{
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c1", Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &future},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c2", Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &past},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c3", Platform: "QOJ", Status: "ACTIVE", ExpiresAt: &future, RevokedAt: &revokedAt},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000f00c4", Platform: "ATCODER", Status: "PENDING"},
	}
	response, err := NewPluginAuthHandler(pluginAuthUseCase{rows: rows}, overviewClock{now: now}).
		GetPluginAuthorizations(studentContext(probeUserID), privateapi.GetPluginAuthorizationsRequestObject{})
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
	checkResponseContract(t, "getPluginAuthorizations", encoded)
}

func timePtrForTest(value time.Time) *time.Time { return &value }
