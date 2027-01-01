package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// OJI binding endpoints: create / list / rebind / sync-state (《用户与登录》).

// BindingUseCase is the narrow binding surface this adapter needs.
type BindingUseCase interface {
	Create(ctx context.Context, actor authz.Principal, platform, username string) (app.BindingView, error)
	List(ctx context.Context, actor authz.Principal) ([]app.BindingView, error)
	Rebind(ctx context.Context, actor authz.Principal, id, username string) (app.BindingView, error)
	SyncState(ctx context.Context, actor authz.Principal, id string) (app.SyncState, error)
	Unbind(ctx context.Context, actor authz.Principal, id string) error
	UnbindPlatform(ctx context.Context, actor authz.Principal, platform string) error
}

// BindingHandler implements the oj-accounts operations, including the unified
// overview and the platform-scoped unbind command.
type BindingHandler struct {
	bindings BindingUseCase
	overview SyncOverviewUseCase
}

// NewBindingHandler builds the handler from narrow ports.
func NewBindingHandler(bindings BindingUseCase, overview SyncOverviewUseCase) *BindingHandler {
	return &BindingHandler{bindings: bindings, overview: overview}
}

// PostOJAccount binds a platform handle; 201 + Location.
func (h *BindingHandler) PostOJAccount(ctx context.Context,
	request privateapi.PostOJAccountRequestObject) (privateapi.PostOJAccountResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	view, err := h.bindings.Create(ctx, actor, string(request.Body.Platform), request.Body.Username)
	if err != nil {
		return nil, err
	}
	location := "/api/oj-accounts/" + view.Account.ID
	return privateapi.PostOJAccount201JSONResponse{
		Body:    accountJSON(view),
		Headers: privateapi.PostOJAccount201ResponseHeaders{Location: &location},
	}, nil
}

// GetOJAccounts lists the caller's bindings with sync summaries.
func (h *BindingHandler) GetOJAccounts(ctx context.Context,
	_ privateapi.GetOJAccountsRequestObject) (privateapi.GetOJAccountsResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	views, err := h.bindings.List(ctx, actor)
	if err != nil {
		return nil, err
	}
	items := make([]privateapi.OJAccount, 0, len(views))
	for _, view := range views {
		items = append(items, accountJSON(view))
	}
	return privateapi.GetOJAccounts200JSONResponse(privateapi.OJAccountList{Items: items}), nil
}

// PatchOJAccount rebinds one handle.
func (h *BindingHandler) PatchOJAccount(ctx context.Context,
	request privateapi.PatchOJAccountRequestObject) (privateapi.PatchOJAccountResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	view, err := h.bindings.Rebind(ctx, actor, request.Id.String(), request.Body.Username)
	if err != nil {
		return nil, err
	}
	return privateapi.PatchOJAccount200JSONResponse(accountJSON(view)), nil
}

// GetOJAccountSyncState returns the sync summary of one binding.
func (h *BindingHandler) GetOJAccountSyncState(ctx context.Context,
	request privateapi.GetOJAccountSyncStateRequestObject) (privateapi.GetOJAccountSyncStateResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.bindings.SyncState(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetOJAccountSyncState200JSONResponse(stateJSON(state, request.Id.String())), nil
}

// DeleteOJAccount unbinds an OJ account (204). The use case purges the OJD datasets and
// deletes the binding + sync_states in one transaction (《用户与登录》).
func (h *BindingHandler) DeleteOJAccount(ctx context.Context,
	request privateapi.DeleteOJAccountRequestObject) (privateapi.DeleteOJAccountResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.bindings.Unbind(ctx, actor, request.Id.String()); err != nil {
		return nil, err
	}
	return privateapi.DeleteOJAccount204Response{}, nil
}

// Mapping helpers between OJI app types and the generated contract types.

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
