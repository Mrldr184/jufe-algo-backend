package app_test

import (
	"context"
	"sort"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

// fakeTx runs the callback directly (the purger only needs the seam).
type fakeTx struct{}

func (fakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

// fakeTeams embeds the full port and overrides only the purge methods.
type fakeTeams struct {
	app.TeamRepo
	teams map[string]*domain.Team
}

func (f *fakeTeams) ListByLeader(_ context.Context, leaderID string) ([]domain.Team, error) {
	out := make([]domain.Team, 0)
	for _, team := range f.teams {
		if team.LeaderID == leaderID {
			out = append(out, *team)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeTeams) Lock(_ context.Context, id string) (domain.Team, error) {
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	return *team, nil
}

func (f *fakeTeams) Disband(_ context.Context, id string) (domain.Team, error) {
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	if !team.IsActive() {
		return domain.Team{}, domain.FailedPrecondition("团队已解散。")
	}
	team.Status = domain.TeamStatusDisbanded
	return *team, nil
}

// fakeMembers keeps teamID -> userID -> role.
type fakeMembers struct {
	app.MemberRepo
	members map[string]map[string]string
}

func (f *fakeMembers) DeleteByTeam(_ context.Context, teamID string) (int64, error) {
	count := int64(len(f.members[teamID]))
	delete(f.members, teamID)
	return count, nil
}

func (f *fakeMembers) DeleteByUser(_ context.Context, userID string) (int64, error) {
	var count int64
	for _, rows := range f.members {
		if _, ok := rows[userID]; ok {
			delete(rows, userID)
			count++
		}
	}
	return count, nil
}

// fakeApplications keeps application id -> row.
type fakeApplications struct {
	app.ApplicationRepo
	applications map[string]*domain.Application
}

func (f *fakeApplications) DeleteByUser(_ context.Context, userID string) (int64, error) {
	var count int64
	for id, application := range f.applications {
		if application.UserID == userID {
			delete(f.applications, id)
			count++
		}
	}
	return count, nil
}

func (f *fakeApplications) CancelByTeam(_ context.Context, teamID string, at time.Time) (int64, error) {
	var count int64
	for _, application := range f.applications {
		if application.TeamID == teamID && application.Status == domain.ApplicationPending {
			application.Status = domain.ApplicationCancelled
			application.ReviewedAt = &at
			count++
		}
	}
	return count, nil
}

type purgeFixture struct {
	teams   *fakeTeams
	members *fakeMembers
	apps    *fakeApplications
	purger  *app.Purger
}

func newPurgeFixture() *purgeFixture {
	teams := &fakeTeams{teams: map[string]*domain.Team{
		"t1": {ID: "t1", Name: "Acme", LeaderID: "u1", Status: domain.TeamStatusActive},
		"t2": {ID: "t2", Name: "Other", LeaderID: "u2", Status: domain.TeamStatusActive},
	}}
	members := &fakeMembers{members: map[string]map[string]string{
		"t1": {"u1": domain.MemberRoleLeader, "u3": domain.MemberRoleMember},
		"t2": {"u2": domain.MemberRoleLeader, "u1": domain.MemberRoleMember, "u4": domain.MemberRoleMember},
	}}
	apps := &fakeApplications{applications: map[string]*domain.Application{
		"a1": {ID: "a1", TeamID: "t1", UserID: "u5", Status: domain.ApplicationPending},
		"a2": {ID: "a2", TeamID: "t2", UserID: "u1", Status: domain.ApplicationPending},
		"a3": {ID: "a3", TeamID: "t2", UserID: "u1", Status: domain.ApplicationRejected},
		"a4": {ID: "a4", TeamID: "t2", UserID: "u4", Status: domain.ApplicationPending},
		"a5": {ID: "a5", TeamID: "t2", UserID: "u3", Status: domain.ApplicationPending},
	}}
	clk := clock.NewFixed(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC))
	return &purgeFixture{
		teams: teams, members: members, apps: apps,
		purger: app.NewPurger(teams, members, apps, fakeTx{}, clk),
	}
}

func (f *purgeFixture) role(teamID, userID string) (string, bool) {
	rows, ok := f.members.members[teamID]
	if !ok {
		return "", false
	}
	role, ok := rows[userID]
	return role, ok
}

func TestPurgeLeaderDisbandsTeamAndClearsMembers(t *testing.T) {
	fixture := newPurgeFixture()
	if err := fixture.purger.PurgeUser(context.Background(), "u1"); err != nil {
		t.Fatalf("purge leader: %v", err)
	}
	if status := fixture.teams.teams["t1"].Status; status != domain.TeamStatusDisbanded {
		t.Fatalf("led team status = %q, want DISBANDED", status)
	}
	if _, ok := fixture.role("t1", "u1"); ok {
		t.Fatalf("leader membership in t1 not deleted")
	}
	if _, ok := fixture.role("t1", "u3"); ok {
		t.Fatalf("t1 other members not deleted")
	}
	if status := fixture.apps.applications["a1"].Status; status != domain.ApplicationCancelled {
		t.Fatalf("pending application in disbanded team = %q, want CANCELLED", status)
	}
	if _, ok := fixture.apps.applications["a2"]; ok {
		t.Fatalf("user's pending application to another team was not deleted")
	}
	if _, ok := fixture.apps.applications["a3"]; ok {
		t.Fatalf("user's processed application was not deleted")
	}
}

func TestPurgeLeaderLeavesOtherTeamUntouched(t *testing.T) {
	fixture := newPurgeFixture()
	if err := fixture.purger.PurgeUser(context.Background(), "u1"); err != nil {
		t.Fatalf("purge leader: %v", err)
	}
	if _, ok := fixture.role("t2", "u1"); ok {
		t.Fatalf("user's membership in t2 not deleted")
	}
	if _, ok := fixture.role("t2", "u2"); !ok {
		t.Fatalf("other team's leader was removed")
	}
	if _, ok := fixture.role("t2", "u4"); !ok {
		t.Fatalf("other team's member was removed")
	}
	if status := fixture.teams.teams["t2"].Status; status != domain.TeamStatusActive {
		t.Fatalf("other team status = %q, want ACTIVE", status)
	}
	if status := fixture.apps.applications["a4"].Status; status != domain.ApplicationPending {
		t.Fatalf("other team's pending application = %q, want PENDING", status)
	}
}

func TestPurgeRegularMemberOnlyLeaves(t *testing.T) {
	fixture := newPurgeFixture()
	if err := fixture.purger.PurgeUser(context.Background(), "u3"); err != nil {
		t.Fatalf("purge member: %v", err)
	}
	if _, ok := fixture.role("t1", "u3"); ok {
		t.Fatalf("member still in t1")
	}
	if role, ok := fixture.role("t1", "u1"); !ok || role != domain.MemberRoleLeader {
		t.Fatalf("team leader changed: %q, %v", role, ok)
	}
	if status := fixture.teams.teams["t1"].Status; status != domain.TeamStatusActive {
		t.Fatalf("team with only a member purge changed status: %q", status)
	}
	if _, ok := fixture.apps.applications["a5"]; ok {
		t.Fatalf("member's application not deleted")
	}
	if status := fixture.apps.applications["a4"].Status; status != domain.ApplicationPending {
		t.Fatalf("unrelated pending application = %q, want PENDING", status)
	}
}

func TestPurgeIsIdempotent(t *testing.T) {
	fixture := newPurgeFixture()
	if err := fixture.purger.PurgeUser(context.Background(), "u1"); err != nil {
		t.Fatalf("first purge: %v", err)
	}
	if err := fixture.purger.PurgeUser(context.Background(), "u1"); err != nil {
		t.Fatalf("second purge must be a no-op: %v", err)
	}
	if status := fixture.teams.teams["t1"].Status; status != domain.TeamStatusDisbanded {
		t.Fatalf("status after second purge = %q", status)
	}
	if len(fixture.members.members["t1"]) != 0 {
		t.Fatalf("t1 members resurrected: %v", fixture.members.members["t1"])
	}
	if len(fixture.apps.applications) != 3 {
		t.Fatalf("unexpected applications left: %v", len(fixture.apps.applications))
	}
}
