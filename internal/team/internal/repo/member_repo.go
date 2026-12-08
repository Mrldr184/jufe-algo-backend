package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
	teamrepo "jufe-algo/internal/team/internal/repo/db"
)

// MemberRepo implements app.MemberRepo on team.team_members.
type MemberRepo struct {
	src func(context.Context) teamrepo.DBTX
}

// NewMemberRepo binds the repo to a query source (pool or ambient tx).
func NewMemberRepo(src func(context.Context) teamrepo.DBTX) *MemberRepo {
	return &MemberRepo{src: src}
}

func (r *MemberRepo) q(ctx context.Context) *teamrepo.Queries {
	return teamrepo.New(r.src(ctx))
}

// Insert adds one member; the unique user index is the one-team-per-user rule.
func (r *MemberRepo) Insert(ctx context.Context, teamID, userID, role string) error {
	team, err := parseUUID(teamID)
	if err != nil {
		return err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return err
	}
	err = r.q(ctx).CreateTeamMember(ctx, teamrepo.CreateTeamMemberParams{TeamID: team, UserID: user, Role: role})
	return uniqueMessage(err, "该用户已在团队中，一人只能加入一个团队。")
}

// Delete removes one member and reports whether a row was deleted.
func (r *MemberRepo) Delete(ctx context.Context, teamID, userID string) (bool, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return false, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return false, err
	}
	rows, err := r.q(ctx).DeleteTeamMember(ctx, teamrepo.DeleteTeamMemberParams{TeamID: team, UserID: user})
	if err != nil {
		return false, fmt.Errorf("team: delete member: %w", err)
	}
	return rows > 0, nil
}

// DeleteByTeam removes every member (disband).
func (r *MemberRepo) DeleteByTeam(ctx context.Context, teamID string) (int64, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteTeamMembersByTeam(ctx, team)
	if err != nil {
		return 0, fmt.Errorf("team: delete members: %w", err)
	}
	return rows, nil
}

// DeleteByUser removes the user's remaining membership rows (account purge).
func (r *MemberRepo) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteTeamMembersByUser(ctx, user)
	if err != nil {
		return 0, fmt.Errorf("team: delete memberships by user: %w", err)
	}
	return rows, nil
}

// List returns the members of one team (leader first, then join order).
func (r *MemberRepo) List(ctx context.Context, teamID string) ([]domain.Member, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTeamMembers(ctx, team)
	if err != nil {
		return nil, fmt.Errorf("team: list members: %w", err)
	}
	out := make([]domain.Member, 0, len(rows))
	for _, row := range rows {
		out = append(out, toMember(row))
	}
	return out, nil
}

// Count returns the member count including the leader (capacity check).
func (r *MemberRepo) Count(ctx context.Context, teamID string) (int, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return 0, err
	}
	count, err := r.q(ctx).CountTeamMembers(ctx, team)
	if err != nil {
		return 0, fmt.Errorf("team: count members: %w", err)
	}
	return int(count), nil
}

// CountByTeams returns member counts for a batch of teams (no N+1).
func (r *MemberRepo) CountByTeams(ctx context.Context, teamIDs []string) (map[string]int, error) {
	counts := make(map[string]int, len(teamIDs))
	if len(teamIDs) == 0 {
		return counts, nil
	}
	parsed := make([]uuid.UUID, 0, len(teamIDs))
	for _, id := range teamIDs {
		uid, err := parseUUID(id)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, uid)
	}
	rows, err := r.q(ctx).CountTeamMembersByTeamIDs(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("team: count members by team ids: %w", err)
	}
	for _, row := range rows {
		counts[uuidString(row.TeamID)] = int(row.MemberCount)
	}
	return counts, nil
}

// Get returns one membership row.
func (r *MemberRepo) Get(ctx context.Context, teamID, userID string) (domain.Member, bool, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return domain.Member{}, false, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return domain.Member{}, false, err
	}
	row, err := r.q(ctx).GetTeamMember(ctx, teamrepo.GetTeamMemberParams{TeamID: team, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Member{}, false, nil
	}
	if err != nil {
		return domain.Member{}, false, fmt.Errorf("team: get member: %w", err)
	}
	return toMember(row), true, nil
}

// GetByUser returns the user's membership (unique: one team per user).
func (r *MemberRepo) GetByUser(ctx context.Context, userID string) (domain.Member, bool, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return domain.Member{}, false, err
	}
	row, err := r.q(ctx).GetTeamMembershipByUser(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Member{}, false, nil
	}
	if err != nil {
		return domain.Member{}, false, fmt.Errorf("team: get membership: %w", err)
	}
	return toMember(row), true, nil
}

// SetRole updates one member's role (ownership transfer).
func (r *MemberRepo) SetRole(ctx context.Context, teamID, userID, role string) error {
	team, err := parseUUID(teamID)
	if err != nil {
		return err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return err
	}
	err = r.q(ctx).UpdateTeamMemberRole(ctx, teamrepo.UpdateTeamMemberRoleParams{
		Role: role, TeamID: team, UserID: user,
	})
	if err != nil {
		return fmt.Errorf("team: update member role: %w", err)
	}
	return nil
}

// app.MemberRepo assertion.
var _ app.MemberRepo = (*MemberRepo)(nil)
