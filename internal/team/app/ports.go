// Package app holds TEAM use cases (create/apply/review/members/transfer/
// disband/admin governance, badge counts, cross-domain Reader). Ports are
// defined here and implemented by internal/team/internal/repo (PostgreSQL),
// IAM (UserDirectory) and cmd/server (tx runner, clock, ids, audit).
package app

import (
	"context"
	"errors"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team/internal/domain"
)

// UserSummary is IAM's cross-domain user projection (no student id, no email).
// It is an ALIAS so TEAM cannot drift from IAM's visibility rules.
type UserSummary = iamapp.UserSummary

// TeamFilter is the keyset list query (newest first).
type TeamFilter struct {
	Keyword string
	Status  string
	// CursorCreatedAt/CursorID are the exclusive keyset cursor (nil = first page).
	CursorCreatedAt *time.Time
	CursorID        string
	Limit           int
}

// TeamUpdate is the mutable team profile (name/intro/announcement).
type TeamUpdate struct {
	ID           string
	Name         string
	Intro        string
	Announcement string
}

// TeamRepo persists team.teams.
type TeamRepo interface {
	Create(ctx context.Context, team domain.Team) (domain.Team, error)
	Get(ctx context.Context, id string) (domain.Team, error)
	Lock(ctx context.Context, id string) (domain.Team, error)
	List(ctx context.Context, filter TeamFilter) ([]domain.Team, error)
	ListByIDs(ctx context.Context, ids []string) ([]domain.Team, error)
	ListByLeader(ctx context.Context, leaderID string) ([]domain.Team, error)
	Update(ctx context.Context, update TeamUpdate) (domain.Team, error)
	UpdateLeader(ctx context.Context, teamID, leaderID string) (domain.Team, error)
	Disband(ctx context.Context, id string) (domain.Team, error)
}

// MemberRepo persists team.team_members.
type MemberRepo interface {
	Insert(ctx context.Context, teamID, userID, role string) error
	Delete(ctx context.Context, teamID, userID string) (bool, error)
	DeleteByTeam(ctx context.Context, teamID string) (int64, error)
	DeleteByUser(ctx context.Context, userID string) (int64, error)
	List(ctx context.Context, teamID string) ([]domain.Member, error)
	Count(ctx context.Context, teamID string) (int, error)
	CountByTeams(ctx context.Context, teamIDs []string) (map[string]int, error)
	Get(ctx context.Context, teamID, userID string) (domain.Member, bool, error)
	GetByUser(ctx context.Context, userID string) (domain.Member, bool, error)
	SetRole(ctx context.Context, teamID, userID, role string) error
}

// ApplicationFilter selects a keyset page of applications.
type ApplicationFilter struct {
	// TeamID/UserID narrow the query (one of them is set by the use case).
	TeamID string
	UserID string
	Status string
	// CursorCreatedAt/CursorID are the exclusive keyset cursor (nil = first page).
	CursorCreatedAt *time.Time
	CursorID        string
	Limit           int
}

// ApplicationDecision is one reviewer decision (CAS on PENDING).
// The reviewer's note is validated by the use case but intentionally NOT
// persisted (no extra column; 《团队》).
type ApplicationDecision struct {
	ID         string
	Status     string
	ReviewerID string
	At         time.Time
}

// ApplicationRepo persists team.team_applications.
type ApplicationRepo interface {
	Create(ctx context.Context, application domain.Application) (domain.Application, error)
	Get(ctx context.Context, id string) (domain.Application, error)
	ListAll(ctx context.Context, filter ApplicationFilter) ([]domain.Application, error)
	ListByTeam(ctx context.Context, filter ApplicationFilter) ([]domain.Application, error)
	ListByUser(ctx context.Context, filter ApplicationFilter) ([]domain.Application, error)
	Decide(ctx context.Context, in ApplicationDecision) (domain.Application, error)
	Cancel(ctx context.Context, id, userID string, at time.Time) (domain.Application, error)
	CancelOthers(ctx context.Context, userID, exceptTeamID string, at time.Time) (int64, error)
	CancelByTeam(ctx context.Context, teamID string, at time.Time) (int64, error)
	DeleteByUser(ctx context.Context, userID string) (int64, error)
	MarkViewed(ctx context.Context, id, userID string) (domain.Application, error)
	CountPendingByLeader(ctx context.Context, leaderID string) (int, error)
	CountUnreadProcessedByUser(ctx context.Context, userID string) (int, error)
}

// AsProblem translates TEAM domain errors into problem+json errors.
//
// Uniqueness -> 409 ALREADY_EXISTS; state/capacity -> 409
// FAILED_PRECONDITION; out-of-range parameters/limits -> 422 UNPROCESSABLE.
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	switch de.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(de.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(de.Message)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, de.Message)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, de.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(de.Message)
	default:
		return err
	}
}
