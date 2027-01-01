// Package http adapts TEAM use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): resolve principal -> decode -> use
// case -> generated response type. No SQL, no business rules; domain errors are
// translated once by mapError and rendered by the composition root's encoder.
package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
)

// PrivateHandler implements the 16 TEAM operations of the private contract.
type PrivateHandler struct {
	service *teamapp.Service
}

// NewPrivateHandler wires the TEAM private handler; the caller of each request
// is read from the request context (authz.FromContext).
func NewPrivateHandler(service *teamapp.Service) *PrivateHandler {
	return &PrivateHandler{service: service}
}

// principalOf returns the caller the platform router resolved for this request.
func (h *PrivateHandler) principalOf(ctx context.Context) (authz.Principal, error) {
	return authz.FromContext(ctx)
}

// actor resolves the caller plus the display name snapshot used by audit rows.
// The name travels with the principal (resolved once per request by the
// platform router, username as the fallback), so no extra lookup happens here.
func (h *PrivateHandler) actor(ctx context.Context) (teamapp.Actor, error) {
	principal, err := h.principalOf(ctx)
	if err != nil {
		return teamapp.Actor{}, err
	}
	return teamapp.Actor{Principal: principal, Name: principal.Name, RequestID: problem.TraceID(ctx)}, nil
}

// privateTeamOperations is the TEAM slice of privateapi.StrictServerInterface.
// The assertion makes a contract/generated-signature drift a compile error here
// instead of a broken composition root later.
type privateTeamOperations interface {
	GetTeams(context.Context, privateapi.GetTeamsRequestObject) (privateapi.GetTeamsResponseObject, error)
	PostTeam(context.Context, privateapi.PostTeamRequestObject) (privateapi.PostTeamResponseObject, error)
	GetTeam(context.Context, privateapi.GetTeamRequestObject) (privateapi.GetTeamResponseObject, error)
	PatchTeam(context.Context, privateapi.PatchTeamRequestObject) (privateapi.PatchTeamResponseObject, error)
	PostTeamDisband(context.Context, privateapi.PostTeamDisbandRequestObject) (privateapi.PostTeamDisbandResponseObject, error)
	GetTeamMembers(context.Context, privateapi.GetTeamMembersRequestObject) (privateapi.GetTeamMembersResponseObject, error)
	DeleteTeamMember(context.Context, privateapi.DeleteTeamMemberRequestObject) (privateapi.DeleteTeamMemberResponseObject, error)
	PostTeamLeave(context.Context, privateapi.PostTeamLeaveRequestObject) (privateapi.PostTeamLeaveResponseObject, error)
	PostTeamOwnershipTransfer(context.Context, privateapi.PostTeamOwnershipTransferRequestObject) (privateapi.PostTeamOwnershipTransferResponseObject, error)
	GetTeamApplications(context.Context, privateapi.GetTeamApplicationsRequestObject) (privateapi.GetTeamApplicationsResponseObject, error)
	PostTeamApplication(context.Context, privateapi.PostTeamApplicationRequestObject) (privateapi.PostTeamApplicationResponseObject, error)
	PatchTeamApplication(context.Context, privateapi.PatchTeamApplicationRequestObject) (privateapi.PatchTeamApplicationResponseObject, error)
	DeleteTeamApplication(context.Context, privateapi.DeleteTeamApplicationRequestObject) (privateapi.DeleteTeamApplicationResponseObject, error)
	PostTeamApplicationViewed(context.Context, privateapi.PostTeamApplicationViewedRequestObject) (privateapi.PostTeamApplicationViewedResponseObject, error)
	GetTeamBadgeCounts(context.Context, privateapi.GetTeamBadgeCountsRequestObject) (privateapi.GetTeamBadgeCountsResponseObject, error)
	GetUserTeam(context.Context, privateapi.GetUserTeamRequestObject) (privateapi.GetUserTeamResponseObject, error)
}

// derefString unwraps an optional JSON string ("" when absent).
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// Compile-time contract assertion (kept after the interface to keep the file readable).
var _ privateTeamOperations = (*PrivateHandler)(nil)
