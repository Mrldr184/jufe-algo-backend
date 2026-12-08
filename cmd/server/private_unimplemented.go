package main

// W3 temporary adapter for the OJD endpoints that the contract already defines but no
// domain implements yet.
//
// Every method answers 503 UNAVAILABLE as problem+json — never a fake success — so the
// contract can land before the implementation without freezing the repository: the tree
// keeps building, CI keeps running, and callers get an honest "not yet" instead of a
// panic or an empty object.
//
// LIFECYCLE: this file disappears operation by operation as OJD/OJI land their handlers.
// `unimplemented_gate_test.go` fails if anyone ADDS a method here. W3 close-out must delete
// this file and grep for `unimplementedPrivate` to be zero.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

// unimplementedPrivate satisfies the OJD slice of privateapi.StrictServerInterface.
type unimplementedPrivate struct{}

// newUnimplementedPrivate builds the temporary adapter.
func newUnimplementedPrivate() *unimplementedPrivate { return &unimplementedPrivate{} }

// notImplemented is the single response for every stubbed operation.
func notImplemented() error {
	return problem.ErrUnavailable("该接口将在本期实现。")
}

// GetSubmissions stubs GET /api/submissions.
func (u *unimplementedPrivate) GetSubmissions(ctx context.Context, request privateapi.GetSubmissionsRequestObject) (privateapi.GetSubmissionsResponseObject, error) {
	return nil, notImplemented()
}

// GetSubmission stubs GET /api/submissions/{id}.
func (u *unimplementedPrivate) GetSubmission(ctx context.Context, request privateapi.GetSubmissionRequestObject) (privateapi.GetSubmissionResponseObject, error) {
	return nil, notImplemented()
}

// GetUserStatistics stubs GET /api/users/{id}/statistics.
func (u *unimplementedPrivate) GetUserStatistics(ctx context.Context, request privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	return nil, notImplemented()
}

// GetUserStatisticsHeatmap stubs GET /api/users/{id}/statistics/heatmap.
func (u *unimplementedPrivate) GetUserStatisticsHeatmap(ctx context.Context, request privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	return nil, notImplemented()
}

// GetUserStatisticsPlatforms stubs GET /api/users/{id}/statistics/platforms.
func (u *unimplementedPrivate) GetUserStatisticsPlatforms(ctx context.Context, request privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	return nil, notImplemented()
}

// GetClassStatistics stubs GET /api/classes/{id}/statistics.
func (u *unimplementedPrivate) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return nil, notImplemented()
}

// GetTeamStatistics stubs GET /api/teams/{id}/statistics.
func (u *unimplementedPrivate) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return nil, notImplemented()
}

// GetRankings stubs GET /api/rankings.
func (u *unimplementedPrivate) GetRankings(ctx context.Context, request privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	return nil, notImplemented()
}

// GetAchievements stubs GET /api/achievements.
func (u *unimplementedPrivate) GetAchievements(ctx context.Context, request privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return nil, notImplemented()
}

// GetContests stubs GET /api/contests.
func (u *unimplementedPrivate) GetContests(ctx context.Context, request privateapi.GetContestsRequestObject) (privateapi.GetContestsResponseObject, error) {
	return nil, notImplemented()
}

// GetContestMatrix stubs GET /api/contests/{id}/matrix.
func (u *unimplementedPrivate) GetContestMatrix(ctx context.Context, request privateapi.GetContestMatrixRequestObject) (privateapi.GetContestMatrixResponseObject, error) {
	return nil, notImplemented()
}

// GetContestCalendar stubs GET /api/contest-calendar.
func (u *unimplementedPrivate) GetContestCalendar(ctx context.Context, request privateapi.GetContestCalendarRequestObject) (privateapi.GetContestCalendarResponseObject, error) {
	return nil, notImplemented()
}

// PostProblemsResolve stubs POST /api/problems/resolve.
func (u *unimplementedPrivate) PostProblemsResolve(ctx context.Context, request privateapi.PostProblemsResolveRequestObject) (privateapi.PostProblemsResolveResponseObject, error) {
	return nil, notImplemented()
}

// GetOJAccounts stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) GetOJAccounts(ctx context.Context, request privateapi.GetOJAccountsRequestObject) (privateapi.GetOJAccountsResponseObject, error) {
	return nil, notImplemented()
}

// PostOJAccount stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) PostOJAccount(ctx context.Context, request privateapi.PostOJAccountRequestObject) (privateapi.PostOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// PatchOJAccount stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) PatchOJAccount(ctx context.Context, request privateapi.PatchOJAccountRequestObject) (privateapi.PatchOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// DeleteOJAccount stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) DeleteOJAccount(ctx context.Context, request privateapi.DeleteOJAccountRequestObject) (privateapi.DeleteOJAccountResponseObject, error) {
	return nil, notImplemented()
}

// GetOJAccountSyncState stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) GetOJAccountSyncState(ctx context.Context, request privateapi.GetOJAccountSyncStateRequestObject) (privateapi.GetOJAccountSyncStateResponseObject, error) {
	return nil, notImplemented()
}

// GetSyncJobs stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) GetSyncJobs(ctx context.Context, request privateapi.GetSyncJobsRequestObject) (privateapi.GetSyncJobsResponseObject, error) {
	return nil, notImplemented()
}

// PostSyncJob stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) PostSyncJob(ctx context.Context, request privateapi.PostSyncJobRequestObject) (privateapi.PostSyncJobResponseObject, error) {
	return nil, notImplemented()
}

// GetSyncJob stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) GetSyncJob(ctx context.Context, request privateapi.GetSyncJobRequestObject) (privateapi.GetSyncJobResponseObject, error) {
	return nil, notImplemented()
}

// GetPluginAuthorizations stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) GetPluginAuthorizations(ctx context.Context, request privateapi.GetPluginAuthorizationsRequestObject) (privateapi.GetPluginAuthorizationsResponseObject, error) {
	return nil, notImplemented()
}

// PostPluginAuthorization stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) PostPluginAuthorization(ctx context.Context, request privateapi.PostPluginAuthorizationRequestObject) (privateapi.PostPluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}

// DeletePluginAuthorization stubs the OJI/plugin operation from the second contract batch.
func (u *unimplementedPrivate) DeletePluginAuthorization(ctx context.Context, request privateapi.DeletePluginAuthorizationRequestObject) (privateapi.DeletePluginAuthorizationResponseObject, error) {
	return nil, notImplemented()
}
