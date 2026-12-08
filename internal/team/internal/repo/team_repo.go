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

// TeamRepo implements app.TeamRepo on team.teams.
type TeamRepo struct {
	src func(context.Context) teamrepo.DBTX
}

// NewTeamRepo binds the repo to a query source (pool or ambient tx).
func NewTeamRepo(src func(context.Context) teamrepo.DBTX) *TeamRepo {
	return &TeamRepo{src: src}
}

func (r *TeamRepo) q(ctx context.Context) *teamrepo.Queries {
	return teamrepo.New(r.src(ctx))
}

// Create inserts one ACTIVE team.
func (r *TeamRepo) Create(ctx context.Context, team domain.Team) (domain.Team, error) {
	id, err := parseUUID(team.ID)
	if err != nil {
		return domain.Team{}, err
	}
	leaderID, err := parseUUID(team.LeaderID)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).CreateTeam(ctx, teamrepo.CreateTeamParams{
		ID: id, Name: team.Name, Intro: team.Intro, Announcement: team.Announcement, LeaderID: leaderID,
	})
	if err != nil {
		return domain.Team{}, uniqueMessage(err, "团队名称已被使用。")
	}
	return toTeam(row), nil
}

// Get loads a team by id; missing rows become domain.NotFound.
func (r *TeamRepo) Get(ctx context.Context, id string) (domain.Team, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).GetTeamByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	if err != nil {
		return domain.Team{}, fmt.Errorf("team: get team: %w", err)
	}
	return toTeam(row), nil
}

// Lock loads a team FOR UPDATE for every governance write (08 §2.12 #2).
func (r *TeamRepo) Lock(ctx context.Context, id string) (domain.Team, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).LockTeamByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	if err != nil {
		return domain.Team{}, fmt.Errorf("team: lock team: %w", err)
	}
	return toTeam(row), nil
}

// List returns teams filtered by optional status/keyword with a keyset cursor.
func (r *TeamRepo) List(ctx context.Context, filter app.TeamFilter) ([]domain.Team, error) {
	rows, err := r.q(ctx).ListTeams(ctx, teamrepo.ListTeamsParams{
		Status:          optionalText(filter.Status),
		Keyword:         optionalText(filter.Keyword),
		CursorCreatedAt: filter.CursorCreatedAt,
		CursorID:        optionalUUID(filter.CursorID),
		RowLimit:        int32(filter.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("team: list teams: %w", err)
	}
	out := make([]domain.Team, 0, len(rows))
	for _, row := range rows {
		out = append(out, toTeam(row))
	}
	return out, nil
}

// ListByIDs loads teams by id in one query (application list projections).
func (r *TeamRepo) ListByIDs(ctx context.Context, ids []string) ([]domain.Team, error) {
	if len(ids) == 0 {
		return []domain.Team{}, nil
	}
	parsed := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		uid, err := parseUUID(id)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, uid)
	}
	rows, err := r.q(ctx).ListTeamsByIDs(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("team: list teams by ids: %w", err)
	}
	out := make([]domain.Team, 0, len(rows))
	for _, row := range rows {
		out = append(out, toTeam(row))
	}
	return out, nil
}

// Update writes name/intro/announcement of an ACTIVE team.
func (r *TeamRepo) Update(ctx context.Context, update app.TeamUpdate) (domain.Team, error) {
	id, err := parseUUID(update.ID)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).UpdateTeam(ctx, teamrepo.UpdateTeamParams{
		Name: update.Name, Intro: update.Intro, Announcement: update.Announcement, ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Team{}, domain.FailedPrecondition("团队状态不允许该操作。")
	}
	if err != nil {
		return domain.Team{}, uniqueMessage(err, "团队名称已被使用。")
	}
	return toTeam(row), nil
}

// UpdateLeader repoints teams.leader_id inside the transfer transaction.
func (r *TeamRepo) UpdateLeader(ctx context.Context, teamID, leaderID string) (domain.Team, error) {
	id, err := parseUUID(teamID)
	if err != nil {
		return domain.Team{}, err
	}
	newLeader, err := parseUUID(leaderID)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).UpdateTeamLeader(ctx, teamrepo.UpdateTeamLeaderParams{LeaderID: newLeader, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Team{}, domain.FailedPrecondition("团队状态不允许该操作。")
	}
	if err != nil {
		return domain.Team{}, fmt.Errorf("team: update leader: %w", err)
	}
	return toTeam(row), nil
}

// ListByLeader returns every team a user leads (account purge, any status).
func (r *TeamRepo) ListByLeader(ctx context.Context, leaderID string) ([]domain.Team, error) {
	leader, err := parseUUID(leaderID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTeamsByLeader(ctx, leader)
	if err != nil {
		return nil, fmt.Errorf("team: list teams by leader: %w", err)
	}
	out := make([]domain.Team, 0, len(rows))
	for _, row := range rows {
		out = append(out, toTeam(row))
	}
	return out, nil
}

// Disband flips ACTIVE -> DISBANDED (CAS on status).
func (r *TeamRepo) Disband(ctx context.Context, id string) (domain.Team, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Team{}, err
	}
	row, err := r.q(ctx).DisbandTeam(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Team{}, domain.FailedPrecondition("团队状态不允许解散。")
	}
	if err != nil {
		return domain.Team{}, fmt.Errorf("team: disband team: %w", err)
	}
	return toTeam(row), nil
}

// app.TeamRepo assertion.
var _ app.TeamRepo = (*TeamRepo)(nil)
