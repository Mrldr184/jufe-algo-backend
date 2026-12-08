//go:build integration

package perfseed

// People / org / team fixture: 500 students + 1 teacher, 12 admin classes (every
// student gets a membership), 10 active teams of 10 (one team per user).

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func fixtureID(kind string, index int) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("perfseed/%s/%d", kind, index)))
}

func seedPeople(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	if err := seedUsers(ctx, pool, cfg, fx); err != nil {
		return err
	}
	if err := seedClasses(ctx, pool, cfg, fx); err != nil {
		return err
	}
	if err := seedMemberships(ctx, pool, cfg, fx); err != nil {
		return err
	}
	return seedTeams(ctx, pool, cfg, fx)
}

func seedUsers(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	fx.userIDs = make([]uuid.UUID, cfg.Users)
	columns := []string{"id", "username", "name", "role", "status", "password_hash", "is_test"}
	src := pgx.CopyFromSlice(cfg.Users, func(i int) ([]any, error) {
		id := fixtureID("user", i)
		fx.userIDs[i] = id
		return []any{
			id, fmt.Sprintf("perf_stu_%04d", i+1), fmt.Sprintf("perf学生%04d", i+1),
			"STUDENT", "ACTIVE", "perfseed", false,
		}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"iam", "users"}, columns, src); err != nil {
		return fmt.Errorf("perfseed: copy users: %w", err)
	}
	fx.teacherID = fixtureID("teacher", 0)
	if _, err := pool.Exec(ctx, `
INSERT INTO iam.users (id, username, name, role, status, password_hash)
VALUES ($1, 'perf_teacher_01', 'perf教师', 'TEACHER', 'ACTIVE', 'perfseed')
ON CONFLICT (id) DO NOTHING`, fx.teacherID); err != nil {
		return fmt.Errorf("perfseed: insert teacher: %w", err)
	}
	return nil
}

func seedClasses(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	fx.classIDs = make([]uuid.UUID, cfg.Classes)
	columns := []string{"id", "type", "name", "status"}
	src := pgx.CopyFromSlice(cfg.Classes, func(i int) ([]any, error) {
		id := fixtureID("class", i)
		fx.classIDs[i] = id
		return []any{id, "ADMIN", fmt.Sprintf("perf-班级%02d", i+1), "ACTIVE"}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"org", "classes"}, columns, src); err != nil {
		return fmt.Errorf("perfseed: copy classes: %w", err)
	}
	return nil
}

func seedMemberships(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	columns := []string{"user_id", "admin_class_id"}
	src := pgx.CopyFromSlice(len(fx.userIDs), func(i int) ([]any, error) {
		classID := fx.classIDs[i%cfg.Classes]
		fx.classMembers[classID] = append(fx.classMembers[classID], fx.userIDs[i])
		return []any{fx.userIDs[i], classID}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"org", "memberships"}, columns, src); err != nil {
		return fmt.Errorf("perfseed: copy memberships: %w", err)
	}
	return nil
}

func seedTeams(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	fx.teamIDs = make([]uuid.UUID, cfg.Teams)
	teamColumns := []string{"id", "name", "intro", "leader_id", "status"}
	memberColumns := []string{"team_id", "user_id", "role"}

	teamSrc := pgx.CopyFromSlice(cfg.Teams, func(i int) ([]any, error) {
		id := fixtureID("team", i)
		fx.teamIDs[i] = id
		leader := fx.userIDs[i*cfg.TeamSize]
		return []any{id, fmt.Sprintf("perf-战队%02d", i+1), "perfseed", leader, "ACTIVE"}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"team", "teams"}, teamColumns, teamSrc); err != nil {
		return fmt.Errorf("perfseed: copy teams: %w", err)
	}

	memberSrc := pgx.CopyFromSlice(cfg.Teams*cfg.TeamSize, func(i int) ([]any, error) {
		teamIdx := i / cfg.TeamSize
		memberIdx := i % cfg.TeamSize
		userID := fx.userIDs[teamIdx*cfg.TeamSize+memberIdx]
		role := "MEMBER"
		if memberIdx == 0 {
			role = "LEADER"
		}
		fx.teamMembers[fx.teamIDs[teamIdx]] = append(fx.teamMembers[fx.teamIDs[teamIdx]], userID)
		return []any{fx.teamIDs[teamIdx], userID, role}, nil
	})
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"team", "team_members"}, memberColumns, memberSrc); err != nil {
		return fmt.Errorf("perfseed: copy team members: %w", err)
	}
	return nil
}
