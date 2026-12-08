package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
	teamrepo "jufe-algo/internal/team/internal/repo/db"
)

// ApplicationRepo implements app.ApplicationRepo on team.team_applications.
type ApplicationRepo struct {
	src func(context.Context) teamrepo.DBTX
}

// NewApplicationRepo binds the repo to a query source (pool or ambient tx).
func NewApplicationRepo(src func(context.Context) teamrepo.DBTX) *ApplicationRepo {
	return &ApplicationRepo{src: src}
}

func (r *ApplicationRepo) q(ctx context.Context) *teamrepo.Queries {
	return teamrepo.New(r.src(ctx))
}

// Create inserts a PENDING application; the partial unique index catches a
// duplicate pending request for the same team.
func (r *ApplicationRepo) Create(ctx context.Context, application domain.Application) (domain.Application, error) {
	id, err := parseUUID(application.ID)
	if err != nil {
		return domain.Application{}, err
	}
	team, err := parseUUID(application.TeamID)
	if err != nil {
		return domain.Application{}, err
	}
	user, err := parseUUID(application.UserID)
	if err != nil {
		return domain.Application{}, err
	}
	row, err := r.q(ctx).CreateTeamApplication(ctx, teamrepo.CreateTeamApplicationParams{
		ID: id, TeamID: team, UserID: user, Reason: application.Reason,
	})
	if err != nil {
		return domain.Application{}, uniqueMessage(err, "已提交过该团队的申请。")
	}
	return toApplication(row), nil
}

// Get loads one application; missing rows become NOT_FOUND.
func (r *ApplicationRepo) Get(ctx context.Context, id string) (domain.Application, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Application{}, err
	}
	row, err := r.q(ctx).GetTeamApplicationByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Application{}, domain.NotFound("申请不存在。")
	}
	if err != nil {
		return domain.Application{}, fmt.Errorf("team: get application: %w", err)
	}
	return toApplication(row), nil
}

// ListAll returns every application (admin REVIEW scope).
func (r *ApplicationRepo) ListAll(ctx context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	rows, err := r.q(ctx).ListTeamApplications(ctx, teamrepo.ListTeamApplicationsParams{
		Status: optionalText(filter.Status), CursorCreatedAt: filter.CursorCreatedAt,
		CursorID: optionalUUID(filter.CursorID), RowLimit: int32(filter.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("team: list applications: %w", err)
	}
	return toApplications(rows), nil
}

// ListByTeam returns a team's applications (leader REVIEW scope).
func (r *ApplicationRepo) ListByTeam(ctx context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	team, err := parseUUID(filter.TeamID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTeamApplicationsByTeam(ctx, teamrepo.ListTeamApplicationsByTeamParams{
		TeamID: team, Status: optionalText(filter.Status), CursorCreatedAt: filter.CursorCreatedAt,
		CursorID: optionalUUID(filter.CursorID), RowLimit: int32(filter.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("team: list team applications: %w", err)
	}
	return toApplications(rows), nil
}

// ListByUser returns the caller's own applications (MINE scope).
func (r *ApplicationRepo) ListByUser(ctx context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	user, err := parseUUID(filter.UserID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTeamApplicationsByUser(ctx, teamrepo.ListTeamApplicationsByUserParams{
		UserID: user, Status: optionalText(filter.Status), CursorCreatedAt: filter.CursorCreatedAt,
		CursorID: optionalUUID(filter.CursorID), RowLimit: int32(filter.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("team: list user applications: %w", err)
	}
	return toApplications(rows), nil
}

// Decide applies one reviewer decision (CAS on PENDING).
func (r *ApplicationRepo) Decide(ctx context.Context, in app.ApplicationDecision) (domain.Application, error) {
	id, err := parseUUID(in.ID)
	if err != nil {
		return domain.Application{}, err
	}
	reviewer, err := parseUUID(in.ReviewerID)
	if err != nil {
		return domain.Application{}, err
	}
	row, err := r.q(ctx).DecideTeamApplication(ctx, teamrepo.DecideTeamApplicationParams{
		Status: in.Status, Reason: in.Reason, ReviewerID: reviewer,
		ReviewedAt: reviewedAtPtr(in.At), ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Application{}, domain.FailedPrecondition("该申请已处理。")
	}
	if err != nil {
		return domain.Application{}, fmt.Errorf("team: decide application: %w", err)
	}
	return toApplication(row), nil
}

// Cancel lets the applicant withdraw a PENDING application (CAS on PENDING).
func (r *ApplicationRepo) Cancel(ctx context.Context, id, userID string, at time.Time) (domain.Application, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Application{}, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return domain.Application{}, err
	}
	row, err := r.q(ctx).CancelTeamApplication(ctx, teamrepo.CancelTeamApplicationParams{
		ReviewedAt: reviewedAtPtr(at), ID: uid, UserID: user,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Application{}, domain.FailedPrecondition("该申请已处理。")
	}
	if err != nil {
		return domain.Application{}, fmt.Errorf("team: cancel application: %w", err)
	}
	return toApplication(row), nil
}

// CancelOthers cancels the user's other PENDING applications after approval.
func (r *ApplicationRepo) CancelOthers(ctx context.Context, userID, exceptTeamID string, at time.Time) (int64, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	team, err := parseUUID(exceptTeamID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).CancelOtherPendingApplications(ctx, teamrepo.CancelOtherPendingApplicationsParams{
		ReviewedAt: reviewedAtPtr(at), UserID: user, ExceptTeamID: team,
	})
	if err != nil {
		return 0, fmt.Errorf("team: cancel other applications: %w", err)
	}
	return rows, nil
}

// CancelByTeam cancels every PENDING application of a disbanded team.
func (r *ApplicationRepo) CancelByTeam(ctx context.Context, teamID string, at time.Time) (int64, error) {
	team, err := parseUUID(teamID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).CancelPendingApplicationsByTeam(ctx, teamrepo.CancelPendingApplicationsByTeamParams{
		ReviewedAt: reviewedAtPtr(at), TeamID: team,
	})
	if err != nil {
		return 0, fmt.Errorf("team: cancel team applications: %w", err)
	}
	return rows, nil
}

// DeleteByUser removes all of the user's applications (account purge, 08 §2.18).
func (r *ApplicationRepo) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteTeamApplicationsByUser(ctx, user)
	if err != nil {
		return 0, fmt.Errorf("team: delete applications by user: %w", err)
	}
	return rows, nil
}

// MarkViewed clears the applicant's unread flag (R-W4-11).
func (r *ApplicationRepo) MarkViewed(ctx context.Context, id, userID string) (domain.Application, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Application{}, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return domain.Application{}, err
	}
	row, err := r.q(ctx).MarkTeamApplicationViewed(ctx, teamrepo.MarkTeamApplicationViewedParams{ID: uid, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Application{}, domain.NotFound("申请不存在。")
	}
	if err != nil {
		return domain.Application{}, fmt.Errorf("team: mark application viewed: %w", err)
	}
	return toApplication(row), nil
}

// CountPendingByLeader is the leader red dot (R-W4-11).
func (r *ApplicationRepo) CountPendingByLeader(ctx context.Context, leaderID string) (int, error) {
	leader, err := parseUUID(leaderID)
	if err != nil {
		return 0, err
	}
	count, err := r.q(ctx).CountPendingApplicationsByLeader(ctx, leader)
	if err != nil {
		return 0, fmt.Errorf("team: count pending applications: %w", err)
	}
	return int(count), nil
}

// CountUnreadProcessedByUser is the non-leader red dot (R-W4-11).
func (r *ApplicationRepo) CountUnreadProcessedByUser(ctx context.Context, userID string) (int, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	count, err := r.q(ctx).CountUnreadProcessedApplicationsByUser(ctx, user)
	if err != nil {
		return 0, fmt.Errorf("team: count unread applications: %w", err)
	}
	return int(count), nil
}

func toApplications(rows []teamrepo.TeamTeamApplication) []domain.Application {
	out := make([]domain.Application, 0, len(rows))
	for _, row := range rows {
		out = append(out, toApplication(row))
	}
	return out
}

// app.ApplicationRepo assertion.
var _ app.ApplicationRepo = (*ApplicationRepo)(nil)
