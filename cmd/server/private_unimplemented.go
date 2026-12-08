package main

// W3 temporary adapter for private operations whose contract exists but whose domain
// handler does not (yet). Every method answers 503 UNAVAILABLE as problem+json, never a
// fake success, so the contract can land before the implementation without freezing the
// tree. The gate test fails if a method is ADDED; shrinking is the expected direction.
//
// LIFECYCLE: this file disappears when every remaining operation is implemented.
// W3 close-out must grep for unimplementedPrivate and find nothing.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

// unimplementedPrivate satisfies the not-yet-implemented slice of the generated interface.
type unimplementedPrivate struct{}

// newUnimplementedPrivate builds the temporary adapter.
func newUnimplementedPrivate() *unimplementedPrivate { return &unimplementedPrivate{} }

// notImplemented is the single response for every stubbed operation.
func notImplemented() error {
	return problem.ErrUnavailable("该接口将在本期实现。")
}

// DeletePluginAuthorization stubs the contract-only operation.
func (u *unimplementedPrivate) DeletePluginAuthorization(ctx context.Context, request privateapi.DeletePluginAuthorizationRequestObject) (privateapi.DeletePluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}

// GetPluginAuthorizations stubs the contract-only operation.
func (u *unimplementedPrivate) GetPluginAuthorizations(ctx context.Context, request privateapi.GetPluginAuthorizationsRequestObject) (privateapi.GetPluginAuthorizationsResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginAuthorization stubs the contract-only operation.
func (u *unimplementedPrivate) PostPluginAuthorization(ctx context.Context, request privateapi.PostPluginAuthorizationRequestObject) (privateapi.PostPluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}
