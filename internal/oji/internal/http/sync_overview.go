package http

// Unified OJ sync overview and platform-scoped unbind (《用户与登录》).

import (
	"context"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// SyncOverviewUseCase is the narrow overview surface this adapter needs.
type SyncOverviewUseCase interface {
	Overview(ctx context.Context, actor authz.Principal) (app.SyncOverviewView, error)
}

// GetOjSyncOverview returns the six-platform unified view (additive endpoint).
func (h *BindingHandler) GetOjSyncOverview(ctx context.Context,
	_ privateapi.GetOjSyncOverviewRequestObject) (privateapi.GetOjSyncOverviewResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.overview.Overview(ctx, actor)
	if err != nil {
		return nil, err
	}
	// Derive every authorization effective_status at the exact instant the service used
	// for bound/binding_state; reading the clock again here can cross an expiry boundary
	// and emit BOUND together with EXPIRED.
	now := view.GeneratedAt
	items := make([]privateapi.OjSyncPlatform, 0, len(view.Items))
	for _, row := range view.Items {
		items = append(items, overviewRowJSON(row, now))
	}
	return privateapi.GetOjSyncOverview200JSONResponse(privateapi.OjSyncOverview{
		Items: items, BoundCount: view.BoundCount, TotalCount: view.TotalCount,
		GeneratedAt: view.GeneratedAt,
	}), nil
}

// DeleteOjPlatformBinding removes every binding fact of one platform for the caller.
func (h *BindingHandler) DeleteOjPlatformBinding(ctx context.Context,
	request privateapi.DeleteOjPlatformBindingRequestObject) (privateapi.DeleteOjPlatformBindingResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.bindings.UnbindPlatform(ctx, actor, string(request.Platform)); err != nil {
		return nil, err
	}
	return privateapi.DeleteOjPlatformBinding204Response{}, nil
}

func overviewRowJSON(row domain.OverviewRow, now time.Time) privateapi.OjSyncPlatform {
	item := privateapi.OjSyncPlatform{
		Platform:        privateapi.Platform(row.Platform),
		Channel:         privateapi.SyncMode(row.Channel),
		Bound:           row.Bound,
		BindingState:    privateapi.OjBindingState(row.BindingState),
		PublicAccount:   row.PublicAccount,
		Sync:            overviewSyncJSON(row.Sync),
		FailureCode:     row.FailureCode,
		FailureMessage:  row.FailureMessage,
		SubmissionCount: int(row.SubmissionCount),
		Actions:         make([]privateapi.OjSyncAction, 0, len(row.Actions)),
	}
	if row.Account != nil {
		item.Account = &privateapi.OjSyncAccount{
			Id:       httpkit.MustUUID(row.Account.ID),
			Username: row.Account.Username,
			BoundAt:  row.Account.BoundAt,
		}
	}
	if row.Authorization != nil {
		authorization := pluginAuthorizationJSON(*row.Authorization, now)
		item.Authorization = &authorization
	}
	for _, action := range row.Actions {
		item.Actions = append(item.Actions, privateapi.OjSyncAction(action))
	}
	return item
}

func overviewSyncJSON(sync domain.SyncSummary) privateapi.OjSyncSummary {
	return privateapi.OjSyncSummary{
		Status:          privateapi.OjSyncStatus(sync.Status),
		LastSuccessAt:   sync.LastSuccessAt,
		LastAttemptAt:   sync.LastAttemptAt,
		LastFinishedAt:  sync.LastFinishedAt,
		PendingFullSync: sync.PendingFullSync,
		NeedsRebind:     sync.NeedsRebind,
	}
}
