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

// DeleteOJAccount stubs the contract-only operation.
func (u *unimplementedPrivate) DeleteOJAccount(ctx context.Context, request privateapi.DeleteOJAccountRequestObject) (privateapi.DeleteOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// DeletePluginAuthorization stubs the contract-only operation.
func (u *unimplementedPrivate) DeletePluginAuthorization(ctx context.Context, request privateapi.DeletePluginAuthorizationRequestObject) (privateapi.DeletePluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}

// GetAchievements stubs the contract-only operation.
func (u *unimplementedPrivate) GetAchievements(ctx context.Context, request privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return nil, notImplemented()
}

// GetClassStatistics stubs the contract-only operation.
func (u *unimplementedPrivate) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return nil, notImplemented()
}

// GetOJAccountSyncState stubs the contract-only operation.
func (u *unimplementedPrivate) GetOJAccountSyncState(ctx context.Context, request privateapi.GetOJAccountSyncStateRequestObject) (privateapi.GetOJAccountSyncStateResponseObject, error) {
	return nil, notImplemented()
}

// GetOJAccounts stubs the contract-only operation.
func (u *unimplementedPrivate) GetOJAccounts(ctx context.Context, request privateapi.GetOJAccountsRequestObject) (privateapi.GetOJAccountsResponseObject, error) {
	return nil, notImplemented()
}

// GetPluginAuthorizations stubs the contract-only operation.
func (u *unimplementedPrivate) GetPluginAuthorizations(ctx context.Context, request privateapi.GetPluginAuthorizationsRequestObject) (privateapi.GetPluginAuthorizationsResponseObject, error) {
	return nil, notImplemented()
}

// GetSyncJob stubs the contract-only operation.
func (u *unimplementedPrivate) GetSyncJob(ctx context.Context, request privateapi.GetSyncJobRequestObject) (privateapi.GetSyncJobResponseObject, error) {
	return nil, notImplemented()
}

// GetSyncJobs stubs the contract-only operation.
func (u *unimplementedPrivate) GetSyncJobs(ctx context.Context, request privateapi.GetSyncJobsRequestObject) (privateapi.GetSyncJobsResponseObject, error) {
	return nil, notImplemented()
}

// GetTeamStatistics stubs the contract-only operation.
func (u *unimplementedPrivate) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return nil, notImplemented()
}

// PatchOJAccount stubs the contract-only operation.
func (u *unimplementedPrivate) PatchOJAccount(ctx context.Context, request privateapi.PatchOJAccountRequestObject) (privateapi.PatchOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// PostOJAccount stubs the contract-only operation.
func (u *unimplementedPrivate) PostOJAccount(ctx context.Context, request privateapi.PostOJAccountRequestObject) (privateapi.PostOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginAuthorization stubs the contract-only operation.
func (u *unimplementedPrivate) PostPluginAuthorization(ctx context.Context, request privateapi.PostPluginAuthorizationRequestObject) (privateapi.PostPluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}

// PostSyncJob stubs the contract-only operation.
func (u *unimplementedPrivate) PostSyncJob(ctx context.Context, request privateapi.PostSyncJobRequestObject) (privateapi.PostSyncJobResponseObject, error) {
	return nil, notImplemented()
}
