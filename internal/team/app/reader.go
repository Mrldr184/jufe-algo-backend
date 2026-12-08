package app

import (
	"context"

	"jufe-algo/internal/team/internal/domain"
)

// TeamBrief is the cross-domain team projection (no member PII).
//
// LeaderID is required by TASK's task.create_team authorization
// (authz.Attrs{LeaderID: ...}, SelfOrLeader — 08 §0.1).
type TeamBrief struct {
	ID       string
	Name     string
	Status   string
	LeaderID string
}

// Reader implements TEAM's cross-domain read port (R-W4-3, exactly 3 methods):
// OJD team statistics and TASK member resolution read through it.
type Reader struct {
	teams   TeamRepo
	members MemberRepo
}

// NewReader wires the cross-domain reader.
func NewReader(teams TeamRepo, members MemberRepo) *Reader {
	return &Reader{teams: teams, members: members}
}

// TeamBrief returns one team; ok is false when it does not exist.
func (r *Reader) TeamBrief(ctx context.Context, teamID string) (TeamBrief, bool, error) {
	team, err := r.teams.Get(ctx, teamID)
	if err != nil {
		if code, ok := domain.CodeOf(err); ok && code == domain.CodeNotFound {
			return TeamBrief{}, false, nil
		}
		return TeamBrief{}, false, err
	}
	return TeamBrief{ID: team.ID, Name: team.Name, Status: team.Status, LeaderID: team.LeaderID}, true, nil
}

// ListTeamMembers returns the member user ids of one team.
func (r *Reader) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	members, err := r.members.List(ctx, teamID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids, nil
}

// GetUserTeam returns the user's current team; ok is false when they are in none.
func (r *Reader) GetUserTeam(ctx context.Context, userID string) (TeamBrief, bool, error) {
	member, found, err := r.members.GetByUser(ctx, userID)
	if err != nil {
		return TeamBrief{}, false, err
	}
	if !found {
		return TeamBrief{}, false, nil
	}
	return r.TeamBrief(ctx, member.TeamID)
}
