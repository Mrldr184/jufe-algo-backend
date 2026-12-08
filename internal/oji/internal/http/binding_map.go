package http

// Mapping helpers between OJI app types and the generated contract types.

import (
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

// errMissingBody is the 400 for an absent request body.
var errMissingBody = problem.ErrInvalid("请求体缺失。")

// accountJSON merges one binding and its sync summary into the OJAccount shape.
func accountJSON(view app.BindingView) privateapi.OJAccount {
	account, state := view.Account, view.State
	pending := state.PendingFullSync
	lastFetched := state.LastFetchedCount
	consecutive := state.ConsecutiveFail
	boundAt := account.BoundAt
	return privateapi.OJAccount{
		Id:                 openapi_types.UUID(mustUUID(account.ID)),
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
		AccountId:          openapi_types.UUID(mustUUID(accountID)),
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

// mustUUID parses a stored id (uuid columns cannot hold invalid values).
func mustUUID(value string) uuid.UUID {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}
