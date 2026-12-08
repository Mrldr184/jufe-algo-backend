package http

// D-2：sync-state 的 account_id 必须是绑定 id（platform_accounts.id），不是 user_id。

import (
	"testing"

	"jufe-algo/internal/oji/app"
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
