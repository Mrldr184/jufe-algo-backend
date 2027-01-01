package http

// Mapping helpers between OJI app types and the generated contract types.

import (
	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/httpkit"
)

// accountJSON merges one binding and its sync summary into the OJAccount shape.
func accountJSON(view app.BindingView) privateapi.OJAccount {
	account, state := view.Account, view.State
	pending := state.PendingFullSync
	lastFetched := state.LastFetchedCount
	consecutive := state.ConsecutiveFail
	boundAt := account.BoundAt
	return privateapi.OJAccount{
		Id:                 httpkit.MustUUID(account.ID),
		Platform:           privateapi.Platform(account.Platform),
		Username:           account.Username,
		BindingVersion:     account.BindingVersion,
		BoundAt:            &boundAt,
		Mode:               privateapi.SyncMode(state.Mode),
		Status:             privateapi.SyncStatus(state.Status),
		PendingFullSync:    &pending,
		LastSuccessAt:      state.LastSuccessAt,
		LastFetchedCount:   &lastFetched,
		ConsecutiveFailure: &consecutive,
	}
}

// stateJSON maps the sync summary. accountID is the binding id
// (platform_accounts.id), never the user id: private.yaml SyncState.account_id.
func stateJSON(state app.SyncState, accountID string) privateapi.SyncState {
	checkpoint := state.Checkpoint
	lastFetched := state.LastFetchedCount
	consecutive := state.ConsecutiveFail
	return privateapi.SyncState{
		AccountId:          httpkit.MustUUID(accountID),
		Platform:           privateapi.Platform(state.Platform),
		Mode:               privateapi.SyncMode(state.Mode),
		Status:             privateapi.SyncStatus(state.Status),
		Checkpoint:         &checkpoint,
		PendingFullSync:    state.PendingFullSync,
		LastSuccessAt:      state.LastSuccessAt,
		LastError:          state.LastError,
		LastFetchedCount:   &lastFetched,
		ConsecutiveFailure: consecutive,
	}
}
