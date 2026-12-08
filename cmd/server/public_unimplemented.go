package main

// W3 temporary adapter for the PUBLIC plugin endpoints that are still contract-only.
//
// Slice A landed claim + token (OJI's PublicOJIEventHandler). The three sync-session
// operations are slice B and keep answering 503 UNAVAILABLE as problem+json — never a
// fake success — so the contract can stay ahead of the implementation.
//
// LIFECYCLE: deleted together with this file when slice B lands; W3 close-out must
// grep for `unimplementedPublicPlugin` and find nothing.

import (
	"context"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/platform/problem"
)

// unimplementedPublicPlugin satisfies the sync-session slice of the public interface.
type unimplementedPublicPlugin struct{}

// newUnimplementedPublicPlugin builds the temporary adapter.
func newUnimplementedPublicPlugin() *unimplementedPublicPlugin { return &unimplementedPublicPlugin{} }

// notImplemented is the single response for every stubbed operation.
func notImplemented() error {
	return problem.ErrUnavailable("该接口将在本期实现。")
}

// PostPluginSyncSession stubs POST /api/plugin/sync-sessions (slice B).
func (u *unimplementedPublicPlugin) PostPluginSyncSession(ctx context.Context, request publicapi.PostPluginSyncSessionRequestObject) (publicapi.PostPluginSyncSessionResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginSyncSessionPage stubs POST /api/plugin/sync-sessions/{id}/pages (slice B).
func (u *unimplementedPublicPlugin) PostPluginSyncSessionPage(ctx context.Context, request publicapi.PostPluginSyncSessionPageRequestObject) (publicapi.PostPluginSyncSessionPageResponseObject, error) {
	return nil, notImplemented()
}

// GetPluginSyncSession stubs GET /api/plugin/sync-sessions/{id} (slice B).
func (u *unimplementedPublicPlugin) GetPluginSyncSession(ctx context.Context, request publicapi.GetPluginSyncSessionRequestObject) (publicapi.GetPluginSyncSessionResponseObject, error) {
	return nil, notImplemented()
}
