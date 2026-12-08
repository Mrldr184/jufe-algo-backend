package main

// W3 temporary adapter for the PUBLIC plugin endpoints (contract first, implementation
// later). Same rules as the private adapter: every method answers 503 UNAVAILABLE as
// problem+json — never a fake success — and a gate test fails if a method is added.
//
// Protocol version gate (X-Plugin-Protocol-Version → 426 UPGRADE_REQUIRED) is declared in
// the contract; the real gate lands with the implementation in W3d (tracked as W3d-04).
//
// LIFECYCLE: deleted when OJI lands the plugin handlers; W3 close-out must grep for
// `unimplementedPublicPlugin` and find nothing.

import (
	"context"

	publicapi "jufe-algo/api/gen/go/public"
)

// unimplementedPublicPlugin satisfies the plugin slice of the public interface.
type unimplementedPublicPlugin struct{}

// newUnimplementedPublicPlugin builds the temporary adapter.
func newUnimplementedPublicPlugin() *unimplementedPublicPlugin { return &unimplementedPublicPlugin{} }

// PostPluginClaim stubs POST /api/plugin/claims.
func (u *unimplementedPublicPlugin) PostPluginClaim(ctx context.Context, request publicapi.PostPluginClaimRequestObject) (publicapi.PostPluginClaimResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginToken stubs POST /api/plugin/tokens.
func (u *unimplementedPublicPlugin) PostPluginToken(ctx context.Context, request publicapi.PostPluginTokenRequestObject) (publicapi.PostPluginTokenResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginSyncSession stubs POST /api/plugin/sync-sessions.
func (u *unimplementedPublicPlugin) PostPluginSyncSession(ctx context.Context, request publicapi.PostPluginSyncSessionRequestObject) (publicapi.PostPluginSyncSessionResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginSyncSessionPage stubs POST /api/plugin/sync-sessions/{id}/pages.
func (u *unimplementedPublicPlugin) PostPluginSyncSessionPage(ctx context.Context, request publicapi.PostPluginSyncSessionPageRequestObject) (publicapi.PostPluginSyncSessionPageResponseObject, error) {
	return nil, notImplemented()
}

// GetPluginSyncSession stubs GET /api/plugin/sync-sessions/{id}.
func (u *unimplementedPublicPlugin) GetPluginSyncSession(ctx context.Context, request publicapi.GetPluginSyncSessionRequestObject) (publicapi.GetPluginSyncSessionResponseObject, error) {
	return nil, notImplemented()
}
