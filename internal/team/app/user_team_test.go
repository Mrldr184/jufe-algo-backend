package app_test

// L2: 用户 → 团队反查（《团队》）的用例编排。
//
// 直接调 Service.GetUserTeam：有队（组长/成员）、无队、目标用户不存在（含软删，
// 由 IAM 目录回答为空表示）、IAM 出错上抛；不经过 HTTP。

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

// userTeamTeams is a TeamRepo stub that only answers Get.
type userTeamTeams struct {
	app.TeamRepo
	teams map[string]domain.Team
	fail  error
}

func (f *userTeamTeams) Get(_ context.Context, id string) (domain.Team, error) {
	if f.fail != nil {
		return domain.Team{}, f.fail
	}
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	return team, nil
}

// userTeamMembers is a MemberRepo stub that only answers GetByUser.
type userTeamMembers struct {
	app.MemberRepo
	byUser map[string]domain.Member
	fail   error
}

func (f *userTeamMembers) GetByUser(_ context.Context, userID string) (domain.Member, bool, error) {
	if f.fail != nil {
		return domain.Member{}, false, f.fail
	}
	member, ok := f.byUser[userID]
	return member, ok, nil
}

// userTeamUsers is a UserDirectory stub: only the listed ids exist (as IAM does,
// soft-deleted users are already absent).
type userTeamUsers struct {
	users map[string]app.UserSummary
	fail  error
}

func (f *userTeamUsers) GetUsersByIDs(_ context.Context, userIDs []string) ([]app.UserSummary, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	out := make([]app.UserSummary, 0, len(userIDs))
	for _, id := range userIDs {
		if user, ok := f.users[id]; ok {
			out = append(out, user)
		}
	}
	return out, nil
}

// newUserTeamService wires the three stubs around the real use case.
func newUserTeamService(teams map[string]domain.Team, members map[string]domain.Member, users *userTeamUsers) *app.Service {
	if users == nil {
		users = &userTeamUsers{users: map[string]app.UserSummary{}}
	}
	return app.NewService(app.Deps{
		Teams: &userTeamTeams{teams: teams}, Members: &userTeamMembers{byUser: members}, Users: users,
	})
}

func TestGetUserTeamLeaderAndMember(t *testing.T) {
	t.Parallel()
	joinedAt := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	service := newUserTeamService(
		map[string]domain.Team{"t1": {ID: "t1", Name: "Alpha", Status: domain.TeamStatusActive}},
		map[string]domain.Member{
			"leader": {TeamID: "t1", UserID: "leader", Role: domain.MemberRoleLeader, JoinedAt: joinedAt},
			"member": {TeamID: "t1", UserID: "member", Role: domain.MemberRoleMember, JoinedAt: joinedAt.Add(time.Hour)},
		},
		&userTeamUsers{users: map[string]app.UserSummary{
			"leader": {ID: "leader", Username: "leader"},
			"member": {ID: "member", Username: "member"},
		}},
	)

	leader, found, err := service.GetUserTeam(context.Background(), "leader")
	if err != nil || !found {
		t.Fatalf("leader team: found=%v err=%v", found, err)
	}
	if leader.ID != "t1" || leader.Name != "Alpha" || leader.Role != domain.MemberRoleLeader || !leader.JoinedAt.Equal(joinedAt) {
		t.Fatalf("leader view = %+v", leader)
	}

	member, found, err := service.GetUserTeam(context.Background(), "member")
	if err != nil || !found {
		t.Fatalf("member team: found=%v err=%v", found, err)
	}
	if member.Role != domain.MemberRoleMember || !member.JoinedAt.Equal(joinedAt.Add(time.Hour)) {
		t.Fatalf("member view = %+v", member)
	}
}

func TestGetUserTeamWithoutTeam(t *testing.T) {
	t.Parallel()
	service := newUserTeamService(
		map[string]domain.Team{},
		map[string]domain.Member{},
		&userTeamUsers{users: map[string]app.UserSummary{"lonely": {ID: "lonely"}}},
	)
	view, found, err := service.GetUserTeam(context.Background(), "lonely")
	if err != nil || found || view != (app.UserTeamView{}) {
		t.Fatalf("user without team = %+v found=%v err=%v, want zero + false", view, found, err)
	}
}

func TestGetUserTeamUnknownUserIsNotFound(t *testing.T) {
	t.Parallel()
	// 软删/不存在的用户在 IAM 目录里查不到，必须 404 而不是 200 team=null。
	service := newUserTeamService(nil, nil, &userTeamUsers{users: map[string]app.UserSummary{}})
	_, found, err := service.GetUserTeam(context.Background(), "ghost")
	if code, ok := domain.CodeOf(err); !ok || code != domain.CodeNotFound {
		t.Fatalf("code = %q/%v, want NOT_FOUND (err=%v)", code, ok, err)
	}
	if found {
		t.Fatal("unknown user must not report a team")
	}
}

func TestGetUserTeamDependencyErrorsPropagate(t *testing.T) {
	t.Parallel()
	iam := newUserTeamService(nil, nil, &userTeamUsers{fail: errors.New("iam unavailable")})
	if _, _, err := iam.GetUserTeam(context.Background(), "someone"); err == nil {
		t.Fatal("IAM error must not be swallowed")
	}

	teamsDown := app.NewService(app.Deps{
		Teams:   &userTeamTeams{teams: map[string]domain.Team{"t1": {ID: "t1", Name: "Alpha", Status: domain.TeamStatusActive}}, fail: errors.New("teams down")},
		Members: &userTeamMembers{byUser: map[string]domain.Member{"u1": {TeamID: "t1", UserID: "u1", Role: domain.MemberRoleMember}}},
		Users:   &userTeamUsers{users: map[string]app.UserSummary{"u1": {ID: "u1"}}},
	})
	if _, _, err := teamsDown.GetUserTeam(context.Background(), "u1"); err == nil {
		t.Fatal("team repo error must not be swallowed")
	}

	membersDown := app.NewService(app.Deps{
		Teams:   &userTeamTeams{teams: map[string]domain.Team{"t1": {ID: "t1", Name: "Alpha", Status: domain.TeamStatusActive}}},
		Members: &userTeamMembers{byUser: map[string]domain.Member{}, fail: errors.New("members down")},
		Users:   &userTeamUsers{users: map[string]app.UserSummary{"u1": {ID: "u1"}}},
	})
	if _, _, err := membersDown.GetUserTeam(context.Background(), "u1"); err == nil {
		t.Fatal("member repo error must not be swallowed")
	}
}
