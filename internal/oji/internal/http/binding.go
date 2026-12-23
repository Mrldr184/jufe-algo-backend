package http

// OJI binding endpoints: create / list / rebind / sync-state (《用户与登录》).

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
)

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
	sessions SessionReader
	roles    RoleReader
	bindings BindingUseCase
	overview SyncOverviewUseCase
	clock    app.Clock
}

// NewBindingHandler builds the handler from narrow ports.
func NewBindingHandler(sessions SessionReader, roles RoleReader, bindings BindingUseCase,
	overview SyncOverviewUseCase, clk app.Clock) *BindingHandler {
	if clk == nil {
		clk = clock.System{}
	}
	return &BindingHandler{sessions: sessions, roles: roles, bindings: bindings, overview: overview, clock: clk}
}

// principal resolves the caller from the session.
func (h *BindingHandler) principal(ctx context.Context) (authz.Principal, error) {
	userID := h.sessions.UserID(ctx)
	return h.roles.Principal(ctx, userID)
}

// PostOJAccount binds a platform handle; 201 + Location.
func (h *BindingHandler) PostOJAccount(ctx context.Context,
	request privateapi.PostOJAccountRequestObject) (privateapi.PostOJAccountResponseObject, error) {
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, errMissingBody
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
	actor, err := h.principal(ctx)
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
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, errMissingBody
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
	actor, err := h.principal(ctx)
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
	actor, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.bindings.Unbind(ctx, actor, request.Id.String()); err != nil {
		return nil, err
	}
	return privateapi.DeleteOJAccount204Response{}, nil
}
