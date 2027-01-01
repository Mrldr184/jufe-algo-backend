package http

import (
	"context"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"

	"jufe-algo/internal/platform/authz"
)

// GetUserTeam implements GET /api/users/{id}/team (《团队》).
//
// Any signed-in caller may read it (team names are public). A missing or
// soft-deleted target is 404; a user without a team is 200 with team=null.
func (h *PrivateHandler) GetUserTeam(ctx context.Context, request privateapi.GetUserTeamRequestObject) (privateapi.GetUserTeamResponseObject, error) {
	if _, err := authz.FromContext(ctx); err != nil {
		return nil, err
	}
	view, found, err := h.service.GetUserTeam(ctx, request.Id.String())
	if err != nil {
		return nil, mapError(err)
	}
	out := privateapi.UserTeamResponse{}
	if found {
		team, mapErr := mapUserTeam(view)
		if mapErr != nil {
			return nil, mapErr
		}
		out.Team = &team
	}
	return privateapi.GetUserTeam200JSONResponse(out), nil
}

// mapUserTeam renders the contract user→team projection (no student id/email).
func mapUserTeam(view teamapp.UserTeamView) (privateapi.UserTeam, error) {
	id, err := uuid.Parse(view.ID)
	if err != nil {
		return privateapi.UserTeam{}, problem.ErrInternal("团队 ID 非法。")
	}
	return privateapi.UserTeam{
		Id:       openapi_types.UUID(id),
		Name:     view.Name,
		Role:     privateapi.TeamRole(view.Role),
		JoinedAt: view.JoinedAt,
	}, nil
}
