//go:build integration

package app_test

// W4 独立测试（C1）· TEAM 域真 PG 测试基座。
//
// 真 PostgreSQL（testutil 一次性库 + 00001_init.sql）+ 真 team 仓储 +
// 真事务行锁。时间用 clock.Fixed；不 sleep；并发用 WaitGroup + channel gate。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 C/D 段。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
	teamdomain "jufe-algo/internal/team/internal/domain"
	teamrepo "jufe-algo/internal/team/internal/repo"
	teamdb "jufe-algo/internal/team/internal/repo/db"
	"jufe-algo/test/testutil"
)

// teamIDs adapts platform/ids to TEAM's IDGenerator port.
type teamIDs struct{ gen *ids.Generator }

func (a teamIDs) NewID() (string, error) {
	id, err := a.gen.New()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// teamStack is one isolated database + wired TEAM use cases.
type teamStack struct {
	DB           *db.DB
	Pool         *pgxpool.Pool
	Teams        *teamrepo.TeamRepo
	Members      *teamrepo.MemberRepo
	Applications *teamrepo.ApplicationRepo
	Service      *teamapp.Service
	Purger       *teamapp.Purger
	Reader       *teamapp.Reader
	Clock        *clock.Fixed
}

func newTeamStack(t *testing.T, now time.Time) *teamStack {
	t.Helper()
	_ = testutil.RequirePostgres(t, "TEAM W4 integration")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn, MaxConns: 20}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(database.Close)

	clk := clock.NewFixed(now)
	generator := ids.New(clk)
	src := func(ctx context.Context) teamdb.DBTX { return database.Querier(ctx) }
	teams := teamrepo.NewTeamRepo(src)
	members := teamrepo.NewMemberRepo(src)
	applications := teamrepo.NewApplicationRepo(src)
	service := teamapp.NewService(teamapp.Deps{
		Teams: teams, Members: members, Applications: applications,
		Tx: database, Clock: clk, IDs: teamIDs{gen: generator}, Logger: logger,
	})
	return &teamStack{
		DB: database, Pool: database.Pool(),
		Teams: teams, Members: members, Applications: applications,
		Service: service,
		Purger:  teamapp.NewPurger(teams, members, applications, database, clk),
		Reader:  teamapp.NewReader(teams, members),
		Clock:   clk,
	}
}

func teamActor(userID string, role authz.Role, name string) teamapp.Actor {
	return teamapp.Actor{Principal: authz.Principal{UserID: userID, Role: role}, Name: name}
}

func teamNewUserID() string { return uuid.NewString() }

// createTeam creates one team through the use case and returns its id.
func (s *teamStack) createTeam(t *testing.T, actor teamapp.Actor, name string) string {
	t.Helper()
	team, err := s.Service.CreateTeam(context.Background(), actor, teamapp.CreateTeamInput{Name: name})
	if err != nil {
		t.Fatalf("create team %q: %v", name, err)
	}
	return team.ID
}

// addMemberDirect inserts a membership row without the review flow (capacity
// fixtures need a deterministic team size).
func (s *teamStack) addMemberDirect(t *testing.T, teamID, userID string) {
	t.Helper()
	if err := s.Members.Insert(context.Background(), teamID, userID, teamdomain.MemberRoleMember); err != nil {
		t.Fatalf("direct member insert: %v", err)
	}
}

func (s *teamStack) teamStatus(t *testing.T, teamID string) string {
	t.Helper()
	team, err := s.Teams.Get(context.Background(), teamID)
	if err != nil {
		t.Fatalf("get team: %v", err)
	}
	return team.Status
}

func (s *teamStack) memberCount(t *testing.T, teamID string) int {
	t.Helper()
	count, err := s.Members.Count(context.Background(), teamID)
	if err != nil {
		t.Fatalf("count members: %v", err)
	}
	return count
}

func (s *teamStack) memberRole(t *testing.T, teamID, userID string) (string, bool) {
	t.Helper()
	member, found, err := s.Members.Get(context.Background(), teamID, userID)
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	return member.Role, found
}

func (s *teamStack) applicationStatus(t *testing.T, applicationID string) string {
	t.Helper()
	application, err := s.Applications.Get(context.Background(), applicationID)
	if err != nil {
		t.Fatalf("get application: %v", err)
	}
	return application.Status
}

func (s *teamStack) application(t *testing.T, applicationID string) teamdomain.Application {
	t.Helper()
	application, err := s.Applications.Get(context.Background(), applicationID)
	if err != nil {
		t.Fatalf("get application: %v", err)
	}
	return application
}

// requireTeamProblem asserts the app-boundary problem code/status.
func requireTeamProblem(t *testing.T, err error, wantCode problem.Code, wantStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a problem error %s/%d, got nil", wantCode, wantStatus)
	}
	asProblem := problem.AsError(teamapp.AsProblem(err))
	if asProblem == nil {
		t.Fatalf("error %v is not a team/app error", err)
	}
	if asProblem.Code != wantCode || asProblem.Status != wantStatus {
		t.Fatalf("problem = %s/%d, want %s/%d (%v)", asProblem.Code, asProblem.Status, wantCode, wantStatus, err)
	}
}

// requireTeamDomainCode asserts the raw team domain code.
func requireTeamDomainCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected domain code %s, got nil", want)
	}
	code, ok := teamdomain.CodeOf(err)
	if !ok || code != want {
		t.Fatalf("team domain code = %q (ok=%v), want %s: %v", code, ok, want, err)
	}
}

// requireNoError fails with context.
func requireNoError(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// addApplicationDirect inserts one PENDING application without the use-case
// rules (purge fixtures need rows that the state machine would otherwise block).
func (s *teamStack) addApplicationDirect(t *testing.T, teamID, userID string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := s.Applications.Create(context.Background(), teamdomain.Application{
		ID: id, TeamID: teamID, UserID: userID, Status: teamdomain.ApplicationPending,
	}); err != nil {
		t.Fatalf("direct application insert: %v", err)
	}
	return id
}

// teamTransient reports PostgreSQL transient errors worth a bounded retry.
func teamTransient(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "55P03", "40001", "40P01":
			return true
		}
	}
	return false
}
