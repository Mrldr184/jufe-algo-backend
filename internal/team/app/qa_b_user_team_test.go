package app_test

// 独立验证（t34）：用户 → 团队反查的用例编排（08 §2.12-7、ADR-026）。
// 期望：目标用户存在时返回团队/角色/加入时间；无队 found=false；
// 目标不存在（含软删由 IAM 目录隐藏）→ NOT_FOUND；IAM/仓储错误必须上抛。

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

type qabTeamRepo struct {
	app.TeamRepo
	teams map[string]domain.Team
	err   error
}

func (f *qabTeamRepo) Get(_ context.Context, id string) (domain.Team, error) {
	if f.err != nil {
		return domain.Team{}, f.err
	}
	team, ok := f.teams[id]
	if !ok {
		return domain.Team{}, domain.NotFound("团队不存在。")
	}
	return team, nil
}

type qabMemberRepo struct {
	app.MemberRepo
	members map[string]domain.Member
	err     error
}

func (f *qabMemberRepo) GetByUser(_ context.Context, userID string) (domain.Member, bool, error) {
	if f.err != nil {
		return domain.Member{}, false, f.err
	}
	member, ok := f.members[userID]
	return member, ok, nil
}

type qabDirectory struct {
	users map[string]app.UserSummary
	err   error
}

func (f *qabDirectory) GetUsersByIDs(_ context.Context, ids []string) ([]app.UserSummary, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]app.UserSummary, 0, len(ids))
	for _, id := range ids {
		if user, ok := f.users[id]; ok {
			out = append(out, user)
		}
	}
	return out, nil
}

func qabTeamService(teams map[string]domain.Team, members map[string]domain.Member, dir *qabDirectory) *app.Service {
	if dir == nil {
		dir = &qabDirectory{users: map[string]app.UserSummary{}}
	}
	return app.NewService(app.Deps{
		Teams:   &qabTeamRepo{teams: teams},
		Members: &qabMemberRepo{members: members},
		Users:   dir,
	})
}

func TestQABUserTeamLeaderAndMember(t *testing.T) {
	joined := time.Date(2026, 4, 1, 8, 30, 0, 0, time.UTC)
	svc := qabTeamService(
		map[string]domain.Team{"t1": {ID: "t1", Name: "QA 队", Status: domain.TeamStatusActive}},
		map[string]domain.Member{
			"leader": {TeamID: "t1", UserID: "leader", Role: domain.MemberRoleLeader, JoinedAt: joined},
			"member": {TeamID: "t1", UserID: "member", Role: domain.MemberRoleMember, JoinedAt: joined.Add(time.Hour)},
		},
		&qabDirectory{users: map[string]app.UserSummary{
			"leader": {ID: "leader", Username: "leader"},
			"member": {ID: "member", Username: "member"},
		}},
	)
	view, found, err := svc.GetUserTeam(context.Background(), "leader")
	if err != nil || !found {
		t.Fatalf("leader found=%v err=%v", found, err)
	}
	if view.ID != "t1" || view.Name != "QA 队" || view.Role != domain.MemberRoleLeader || !view.JoinedAt.Equal(joined) {
		t.Fatalf("leader view = %+v", view)
	}
	view, found, err = svc.GetUserTeam(context.Background(), "member")
	if err != nil || !found || view.Role != domain.MemberRoleMember || !view.JoinedAt.Equal(joined.Add(time.Hour)) {
		t.Fatalf("member view=%+v found=%v err=%v", view, found, err)
	}
}

func TestQABUserTeamNoTeamUnknownAndErrors(t *testing.T) {
	noTeam := qabTeamService(nil, nil, &qabDirectory{users: map[string]app.UserSummary{"lonely": {ID: "lonely"}}})
	if view, found, err := noTeam.GetUserTeam(context.Background(), "lonely"); err != nil || found || view != (app.UserTeamView{}) {
		t.Fatalf("no-team = %+v found=%v err=%v", view, found, err)
	}

	unknown := qabTeamService(nil, nil, &qabDirectory{users: map[string]app.UserSummary{}})
	if _, _, err := unknown.GetUserTeam(context.Background(), "ghost"); err == nil {
		t.Fatal("unknown user must be 404")
	} else if code, ok := domain.CodeOf(err); !ok || code != domain.CodeNotFound {
		t.Fatalf("unknown user code = %q/%v, want NOT_FOUND", code, ok)
	}

	iamDown := qabTeamService(nil, nil, &qabDirectory{err: errors.New("iam down")})
	if _, _, err := iamDown.GetUserTeam(context.Background(), "u1"); err == nil {
		t.Fatal("IAM error swallowed")
	}

	memberDown := app.NewService(app.Deps{
		Teams:   &qabTeamRepo{teams: map[string]domain.Team{"t1": {ID: "t1", Name: "QA 队", Status: domain.TeamStatusActive}}},
		Members: &qabMemberRepo{err: errors.New("members down")},
		Users:   &qabDirectory{users: map[string]app.UserSummary{"u1": {ID: "u1"}}},
	})
	if _, _, err := memberDown.GetUserTeam(context.Background(), "u1"); err == nil {
		t.Fatal("member repo error swallowed")
	}
}
