package http

// D-2/D-3：sync-state 的 account_id 必须是绑定 id（platform_accounts.id），不是 user_id；
// 既锁纯映射 stateJSON，也锁 handler 把路径绑定 id 传进映射（原独立契约测试已合并）。

import (
	"context"
	"testing"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
)

func TestStateJSONUsesBindingIDForAccountID(t *testing.T) {
	const (
		userID    = "01a254d2-e24a-7ab7-8694-6ba00f83d001"
		bindingID = "01a254d2-e24a-7ab7-8694-6ba00f83d002"
	)
	state := app.SyncState{UserID: userID, Platform: "CODEFORCES", Mode: "SERVER", Status: "IDLE"}

	got := stateJSON(state, bindingID)
	if got.AccountId.String() != bindingID {
		t.Fatalf("account_id = %s，want 绑定 id %s", got.AccountId, bindingID)
	}
	if got.AccountId.String() == userID {
		t.Fatalf("account_id 仍等于 user_id %s（契约要求绑定 id）", userID)
	}
	if got.Platform != "CODEFORCES" || got.Mode != "SERVER" || got.Status != "IDLE" {
		t.Fatalf("sync state mapping regressed: %+v", got)
	}
}

type syncStateProbe struct {
	BindingUseCase
	state app.SyncState
}

func (p syncStateProbe) SyncState(context.Context, authz.Principal, string) (app.SyncState, error) {
	return p.state, nil
}

func TestGetOJAccountSyncStatePassesPathIDAsAccountID(t *testing.T) {
	const (
		userID    = "0192f0c4-7a3b-7c4d-8e9f-0000000f0001"
		bindingID = "0192f0c4-7a3b-7c4d-8e9f-0000000f00a1"
	)
	handler := NewBindingHandler(syncStateProbe{
		state: app.SyncState{UserID: userID, Platform: "LUOGU", Mode: "PLUGIN", Status: "IDLE"},
	}, nil)
	response, err := handler.GetOJAccountSyncState(studentContext(userID),
		privateapi.GetOJAccountSyncStateRequestObject{Id: uuid.MustParse(bindingID)})
	if err != nil {
		t.Fatalf("GetOJAccountSyncState: %v", err)
	}
	body, ok := response.(privateapi.GetOJAccountSyncState200JSONResponse)
	if !ok {
		t.Fatalf("response = %T，want 200 JSON", response)
	}
	if body.AccountId.String() != bindingID {
		t.Fatalf("响应 account_id = %s，want 路径绑定 id %s", body.AccountId, bindingID)
	}
}
