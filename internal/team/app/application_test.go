package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

// fixedIDs returns a deterministic application id for JoinApplication tests.
type fixedIDs struct{}

func (fixedIDs) NewID() (string, error) { return "app-1", nil }

// reviewTeams overrides only the lookup used by apply/review.
type reviewTeams struct {
	app.TeamRepo
	teams map[string]*domain.Team
}

func (f *reviewTeams) ListByIDs(_ context.Context, ids []string) ([]domain.Team, error) {
	out := make([]domain.Team, 0, len(ids))
	for _, id := range ids {
		if team, ok := f.teams[id]; ok {
			out = append(out, *team)
		}
	}
	return out, nil
}

func (f *reviewTeams) Lock(_ context.Context, id string) (domain.Team, error) {
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	return *team, nil
}

// reviewMembers keeps teamID -> userID -> role.
type reviewMembers struct {
	app.MemberRepo
	members map[string]map[string]string
}

func (f *reviewMembers) GetByUser(_ context.Context, userID string) (domain.Member, bool, error) {
	for teamID, rows := range f.members {
		if role, ok := rows[userID]; ok {
			return domain.Member{TeamID: teamID, UserID: userID, Role: role}, true, nil
		}
	}
	return domain.Member{}, false, nil
}

func (f *reviewMembers) Count(_ context.Context, teamID string) (int, error) {
	return len(f.members[teamID]), nil
}

func (f *reviewMembers) Insert(_ context.Context, teamID, userID, role string) error {
	if f.members[teamID] == nil {
		f.members[teamID] = map[string]string{}
	}
	f.members[teamID][userID] = role
	return nil
}

// reviewApplications keeps application id -> row and can simulate a unique
// pending conflict from the partial index.
type reviewApplications struct {
	app.ApplicationRepo
	rows      map[string]*domain.Application
	createErr error
}

func (f *reviewApplications) Get(_ context.Context, id string) (domain.Application, error) {
	row, ok := f.rows[id]
	if !ok {
		return domain.Application{}, domain.NotFound("申请不存在。")
	}
	return *row, nil
}

func (f *reviewApplications) Create(_ context.Context, application domain.Application) (domain.Application, error) {
	if f.createErr != nil {
		return domain.Application{}, f.createErr
	}
	stored := application
	f.rows[stored.ID] = &stored
	return stored, nil
}

func (f *reviewApplications) Decide(_ context.Context, in app.ApplicationDecision) (domain.Application, error) {
	row, ok := f.rows[in.ID]
	if !ok || row.Status != domain.ApplicationPending {
		return domain.Application{}, domain.FailedPrecondition("该申请已处理。")
	}
	row.Status = in.Status
	row.ReviewerID = in.ReviewerID
	row.ReviewedAt = &in.At
	return *row, nil
}

func (f *reviewApplications) CancelOthers(_ context.Context, _, _ string, _ time.Time) (int64, error) {
	return 0, nil
}

func (f *reviewApplications) ListByTeam(_ context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	return f.list(filter), nil
}

func (f *reviewApplications) ListAll(_ context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	return f.list(filter), nil
}

func (f *reviewApplications) ListByUser(_ context.Context, filter app.ApplicationFilter) ([]domain.Application, error) {
	return f.list(filter), nil
}

func (f *reviewApplications) list(filter app.ApplicationFilter) []domain.Application {
	out := make([]domain.Application, 0, len(f.rows))
	for _, row := range f.rows {
		if filter.TeamID != "" && row.TeamID != filter.TeamID {
			continue
		}
		if filter.UserID != "" && row.UserID != filter.UserID {
			continue
		}
		if filter.Status != "" && row.Status != filter.Status {
			continue
		}
		out = append(out, *row)
	}
	return out
}

func newApplicationService(teams *reviewTeams, members *reviewMembers, applications *reviewApplications) *app.Service {
	return app.NewService(app.Deps{
		Teams: teams, Members: members, Applications: applications,
		Tx: fakeTx{}, Clock: clock.NewFixed(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)),
		IDs: fixedIDs{},
	})
}

func newReviewFixture() (*reviewTeams, *reviewMembers, *reviewApplications) {
	teams := &reviewTeams{teams: map[string]*domain.Team{
		"t1": {ID: "t1", Name: "Acme", LeaderID: "leader", Status: domain.TeamStatusActive},
	}}
	members := &reviewMembers{members: map[string]map[string]string{
		"t1": {"leader": domain.MemberRoleLeader},
	}}
	applications := &reviewApplications{rows: map[string]*domain.Application{
		"a1": {
			ID: "a1", TeamID: "t1", UserID: "applicant", Status: domain.ApplicationPending,
			Reason: "我想加入算法队",
		},
	}}
	return teams, members, applications
}

func TestReviewApplicationKeepsApplicantReason(t *testing.T) {
	teams, members, applications := newReviewFixture()
	service := newApplicationService(teams, members, applications)
	actor := app.Actor{Principal: authz.Principal{UserID: "leader", Role: authz.RoleStudent}}

	view, err := service.ReviewApplication(context.Background(), actor, "a1", app.ReviewInput{
		Decision: domain.ApplicationApproved, Reason: "表现不错，通过",
	})
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if view.Application.Reason != "我想加入算法队" {
		t.Fatalf("applicant reason overwritten: %q", view.Application.Reason)
	}
	if stored := applications.rows["a1"]; stored.Reason != "我想加入算法队" {
		t.Fatalf("stored reason overwritten: %q", stored.Reason)
	}
	if view.Application.Status != domain.ApplicationApproved {
		t.Fatalf("status = %q", view.Application.Status)
	}
}

func TestJoinApplicationErrorCodes(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		actor     authz.Principal
		members   map[string]map[string]string
		createErr error
		wantCode  string
	}{
		{
			name:     "already member of target team",
			actor:    authz.Principal{UserID: "u1", Role: authz.RoleStudent},
			members:  map[string]map[string]string{"t1": {"u1": domain.MemberRoleMember}},
			wantCode: domain.CodeFailedPrecondition,
		},
		{
			name:     "member of another team",
			actor:    authz.Principal{UserID: "u1", Role: authz.RoleStudent},
			members:  map[string]map[string]string{"t2": {"u1": domain.MemberRoleMember}},
			wantCode: domain.CodeFailedPrecondition,
		},
		{
			name:      "duplicate pending application",
			actor:     authz.Principal{UserID: "u1", Role: authz.RoleStudent},
			members:   map[string]map[string]string{},
			createErr: domain.AlreadyExists("已提交过该团队的申请。"),
			wantCode:  domain.CodeAlreadyExists,
		},
		{
			name:     "teacher cannot apply",
			actor:    authz.Principal{UserID: "u1", Role: authz.RoleTeacher},
			members:  map[string]map[string]string{},
			wantCode: problem.PermissionDenied,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			teams, members, applications := newReviewFixture()
			members.members = testCase.members
			applications.createErr = testCase.createErr
			service := newApplicationService(teams, members, applications)
			_, err := service.JoinApplication(ctx, app.Actor{Principal: testCase.actor}, app.JoinApplicationInput{
				TeamID: "t1", Reason: "申请理由",
			})
			if err == nil {
				t.Fatalf("expected an error")
			}
			if got := problemCode(err); got != testCase.wantCode {
				t.Fatalf("code = %s, want %s (err=%v)", got, testCase.wantCode, err)
			}
		})
	}
}

func TestJoinApplicationFullTeam(t *testing.T) {
	teams, members, applications := newReviewFixture()
	full := map[string]string{"leader": domain.MemberRoleLeader}
	for i := 1; i < domain.MaxMembers; i++ {
		full["member"+string(rune('0'+i))] = domain.MemberRoleMember
	}
	members.members = map[string]map[string]string{"t1": full}
	service := newApplicationService(teams, members, applications)
	_, err := service.JoinApplication(context.Background(),
		app.Actor{Principal: authz.Principal{UserID: "u1", Role: authz.RoleStudent}},
		app.JoinApplicationInput{TeamID: "t1"})
	if code := problemCode(err); code != domain.CodeFailedPrecondition {
		t.Fatalf("full team code = %s, want %s (err=%v)", code, domain.CodeFailedPrecondition, err)
	}
}

// problemCode extracts the domain or problem code from err.
func problemCode(err error) string {
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Code
	}
	if boundary := problem.AsError(err); boundary != nil {
		return boundary.Code
	}
	return ""
}
func TestReviewApplicationsDefaultPending(t *testing.T) {
	teams, members, applications := newReviewFixture()
	members.members = map[string]map[string]string{"t1": {"leader": domain.MemberRoleLeader}}
	applications.rows = map[string]*domain.Application{
		"a1": {ID: "a1", TeamID: "t1", UserID: "u2", Status: domain.ApplicationPending},
		"a2": {ID: "a2", TeamID: "t1", UserID: "u2", Status: domain.ApplicationApproved},
		"a3": {ID: "a3", TeamID: "t1", UserID: "u2", Status: domain.ApplicationRejected},
	}
	service := newApplicationService(teams, members, applications)
	actor := app.Actor{Principal: authz.Principal{UserID: "leader", Role: authz.RoleStudent}}

	page, err := service.ListApplications(context.Background(), actor, app.ListApplicationsInput{Scope: "REVIEW"})
	if err != nil {
		t.Fatalf("default REVIEW: %v", err)
	}
	assertApplicationIDs(t, page.Items, "a1")

	page, err = service.ListApplications(context.Background(), actor, app.ListApplicationsInput{Scope: "REVIEW", Status: "APPROVED"})
	if err != nil {
		t.Fatalf("explicit APPROVED: %v", err)
	}
	assertApplicationIDs(t, page.Items, "a2")

	page, err = service.ListApplications(context.Background(), actor, app.ListApplicationsInput{Scope: "REVIEW", Status: "ALL"})
	if err != nil {
		t.Fatalf("ALL: %v", err)
	}
	assertApplicationIDs(t, page.Items, "a1", "a2", "a3")
}

func assertApplicationIDs(t *testing.T, items []app.ApplicationView, want ...string) {
	t.Helper()
	if len(items) != len(want) {
		t.Fatalf("got %d applications, want %d", len(items), len(want))
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		seen[item.Application.ID] = true
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("missing application %s (got %v)", id, seen)
		}
	}
}
