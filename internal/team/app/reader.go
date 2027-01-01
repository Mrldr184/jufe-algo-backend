package app

import (
	"context"
	"time"

	"jufe-algo/internal/team/internal/domain"
)

// TeamBrief is the cross-domain team projection (no member PII).
//
// LeaderID is required by TASK's task.create_team authorization
// (authz.Attrs{LeaderID: ...}, SelfOrLeader — 《权限与可见性》).
type TeamBrief struct {
	ID       string
	Name     string
	Status   string
	LeaderID string
}

// Reader implements TEAM's cross-domain read port (exactly 3 methods):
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

// GetUserTeam returns the user's current team with their role and join time;
// ok is false when they are in none (《团队》).
func (r *Reader) GetUserTeam(ctx context.Context, userID string) (UserTeamView, bool, error) {
	member, found, err := r.members.GetByUser(ctx, userID)
	if err != nil {
		return UserTeamView{}, false, err
	}
	if !found {
		return UserTeamView{}, false, nil
	}
	brief, ok, err := r.TeamBrief(ctx, member.TeamID)
	if err != nil || !ok {
		return UserTeamView{}, false, err
	}
	return UserTeamView{ID: brief.ID, Name: brief.Name, Role: member.Role, JoinedAt: member.JoinedAt}, true, nil
}

// ReportTeamActivity is TEAM's read-only projection for the admin period report.
type ReportTeamActivity struct {
	TeamsActive, TeamsCreated                                int64
	MembersJoined, ApplicationsCreated, ApplicationsApproved int64
}

type ReportStore interface {
	TeamActivity(ctx context.Context, from, to time.Time) (ReportTeamActivity, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportTeamActivity(ctx context.Context, from, to time.Time) (ReportTeamActivity, error) {
	return s.store.TeamActivity(ctx, from, to)
}
