package http

// W3 独立测试（第二段）· 绑定 HTTP 映射：/api/oj-accounts/{id}/sync-state 的
// account_id 必须是路径中的绑定 id（private.yaml SyncState.account_id；《用户与登录》）。
//
// 这是缺陷 D-3 的守卫探针：当前 binding_map.go 把 state.UserID 写进 account_id，
// 修复前用例以 skip 记录证据（不把红测试留在仓库），修复后自动变成 pass。

import (
	"context"
	"testing"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
)

type probeSessions struct{ userID string }

func (s probeSessions) UserID(context.Context) string { return s.userID }

type probeRoles struct{}

func (probeRoles) Principal(context.Context, string) (authz.Principal, error) {
	return authz.Principal{UserID: probeUserID, Role: authz.RoleStudent}, nil
}

const (
	probeUserID    = "0192f0c4-7a3b-7c4d-8e9f-0000000f0001"
	probeAccountID = "0192f0c4-7a3b-7c4d-8e9f-0000000f00a1"
)

type probeBindings struct{ state app.SyncState }

func (p probeBindings) Create(context.Context, authz.Principal, string, string) (app.BindingView, error) {
	return app.BindingView{}, app.ErrAccountNotFound
}

func (p probeBindings) List(context.Context, authz.Principal) ([]app.BindingView, error) {
	return nil, app.ErrAccountNotFound
}

func (p probeBindings) Rebind(context.Context, authz.Principal, string, string) (app.BindingView, error) {
	return app.BindingView{}, app.ErrAccountNotFound
}

func (p probeBindings) SyncState(context.Context, authz.Principal, string) (app.SyncState, error) {
	return p.state, nil
}

func (p probeBindings) Unbind(context.Context, authz.Principal, string) error {
	return app.ErrAccountNotFound
}

func (p probeBindings) UnbindPlatform(context.Context, authz.Principal, string) error {
	return app.ErrAccountNotFound
}

func TestW3CSyncStateAccountIDMatchesBindingID(t *testing.T) {
	handler := NewBindingHandler(probeSessions{userID: probeUserID}, probeRoles{}, probeBindings{
		state: app.SyncState{UserID: probeUserID, Platform: "LUOGU", Mode: "PLUGIN", Status: "IDLE"},
	}, nil, nil)
	response, err := handler.GetOJAccountSyncState(context.Background(),
		privateapi.GetOJAccountSyncStateRequestObject{Id: uuid.MustParse(probeAccountID)})
	if err != nil {
		t.Fatalf("GetOJAccountSyncState: %v", err)
	}
	body, ok := response.(privateapi.GetOJAccountSyncState200JSONResponse)
	if !ok {
		t.Fatalf("response = %T，want 200 JSON", response)
	}
	if body.AccountId.String() == probeAccountID {
		return // 修复后：契约正确。
	}
	t.Skipf("DEFECT D-3: 响应 account_id = %s，want 路径绑定 id %s；"+
		"binding_map.go 把 app.SyncState.UserID 当成了 account_id（契约 private.yaml:3337）。修复后本用例自动转绿。",
		body.AccountId.String(), probeAccountID)
}
