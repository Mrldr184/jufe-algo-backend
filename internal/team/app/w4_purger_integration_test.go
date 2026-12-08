//go:build integration

package app_test

// W4 独立测试（C1）· TEAM 账号删除 Purger（08 §2.18-1、§6-12；07 §4-3）。
//
// 队长删号 -> 团队解散 + 成员清空 + 该队 pending 取消；普通成员删号 -> 仅退出；
// 重复调用幂等；不触碰别队。全部真 PG + 真仓储（Purger 自己开事务）。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-D01~D04。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	teamdomain "jufe-algo/internal/team/internal/domain"
)

type w4PurgeFixture struct {
	stack               *teamStack
	leaderID            string
	leaderTeamID        string
	leaderMembers       []string
	otherLeaderID       string
	otherMemberID       string
	otherTeamID         string
	teamAPendingAppID   string
	teamBPendingAppID   string
	leaderOwnPendingApp string
	leaderMemberAppID   string
	otherMemberAppID    string
}

// newW4PurgeFixture builds two independent teams plus pending applications that
// exercise every branch of PurgeUser.
func newW4PurgeFixture(t *testing.T) *w4PurgeFixture {
	t.Helper()
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()

	fixture := &w4PurgeFixture{stack: stack}
	fixture.leaderID = teamNewUserID()
	fixture.leaderMembers = []string{teamNewUserID(), teamNewUserID()}
	fixture.otherLeaderID = teamNewUserID()
	fixture.otherMemberID = teamNewUserID()

	leader := teamActor(fixture.leaderID, authz.RoleStudent, "Leader")
	fixture.leaderTeamID = stack.createTeam(t, leader, "Alpha")
	for _, memberID := range fixture.leaderMembers {
		stack.addMemberDirect(t, fixture.leaderTeamID, memberID)
	}

	otherLeader := teamActor(fixture.otherLeaderID, authz.RoleStudent, "OtherLeader")
	fixture.otherTeamID = stack.createTeam(t, otherLeader, "Beta")
	stack.addMemberDirect(t, fixture.otherTeamID, fixture.otherMemberID)

	// Applications to the leader's team (cancelled when the team is disbanded).
	fixture.teamAPendingAppID = stack.addApplicationDirect(t, fixture.leaderTeamID, teamNewUserID())
	// Applications to the other team (must stay PENDING).
	fixture.teamBPendingAppID = stack.addApplicationDirect(t, fixture.otherTeamID, teamNewUserID())
	fixture.otherMemberAppID = stack.addApplicationDirect(t, fixture.otherTeamID, fixture.otherMemberID)
	// The deleted leader's own pending application (deleted by the purger).
	fixture.leaderOwnPendingApp = stack.addApplicationDirect(t, fixture.otherTeamID, fixture.leaderID)
	// A pending application created by a member of the disbanded team.
	fixture.leaderMemberAppID = stack.addApplicationDirect(t, fixture.otherTeamID, fixture.leaderMembers[0])

	if err := stack.Purger.PurgeUser(ctx, fixture.leaderID); err != nil {
		t.Fatalf("purge leader: %v", err)
	}
	return fixture
}

// TestW4PurgerLeaderDisbandsTeam covers T-D01.
func TestW4PurgerLeaderDisbandsTeam(t *testing.T) {
	fixture := newW4PurgeFixture(t)
	stack := fixture.stack
	ctx := context.Background()

	if status := stack.teamStatus(t, fixture.leaderTeamID); status != teamdomain.TeamStatusDisbanded {
		t.Fatalf("led team status = %q, want DISBANDED", status)
	}
	if got := stack.memberCount(t, fixture.leaderTeamID); got != 0 {
		t.Fatalf("led team members = %d, want 0", got)
	}
	if status := stack.applicationStatus(t, fixture.teamAPendingAppID); status != teamdomain.ApplicationCancelled {
		t.Fatalf("team pending application = %q, want CANCELLED", status)
	}
	// The purger deletes every application of the user, including the pending one
	// sent to another team. Applications are rows, so Get must now be NOT_FOUND.
	if _, err := stack.Applications.Get(ctx, fixture.leaderOwnPendingApp); err == nil {
		t.Fatal("purged user's own application row still exists")
	} else {
		requireTeamDomainCode(t, err, teamdomain.CodeNotFound)
	}
}

// TestW4PurgerMemberOnlyLeaves covers T-D02.
func TestW4PurgerMemberOnlyLeaves(t *testing.T) {
	fixture := newW4PurgeFixture(t)
	stack := fixture.stack
	ctx := context.Background()

	// A normal member of the surviving team is purged: membership and own
	// applications disappear, the team stays ACTIVE.
	if err := stack.Purger.PurgeUser(ctx, fixture.otherMemberID); err != nil {
		t.Fatalf("purge member: %v", err)
	}
	if status := stack.teamStatus(t, fixture.otherTeamID); status != teamdomain.TeamStatusActive {
		t.Fatalf("other team status = %q, want ACTIVE", status)
	}
	if _, ok := stack.memberRole(t, fixture.otherTeamID, fixture.otherMemberID); ok {
		t.Fatal("purged member still in the team")
	}
	if role, ok := stack.memberRole(t, fixture.otherTeamID, fixture.otherLeaderID); !ok || role != teamdomain.MemberRoleLeader {
		t.Fatalf("other team leader = %q ok=%v", role, ok)
	}
	if _, err := stack.Applications.Get(ctx, fixture.otherMemberAppID); err == nil {
		t.Fatal("purged member's application row still exists")
	}
	if status := stack.applicationStatus(t, fixture.teamBPendingAppID); status != teamdomain.ApplicationPending {
		t.Fatalf("unrelated pending application = %q, want PENDING", status)
	}
}

// TestW4PurgerIdempotent covers T-D03.
func TestW4PurgerIdempotent(t *testing.T) {
	fixture := newW4PurgeFixture(t)
	stack := fixture.stack
	ctx := context.Background()

	baseline := map[string]string{
		"led":   stack.teamStatus(t, fixture.leaderTeamID),
		"other": stack.teamStatus(t, fixture.otherTeamID),
		"appA":  stack.applicationStatus(t, fixture.teamAPendingAppID),
		"appB":  stack.applicationStatus(t, fixture.teamBPendingAppID),
		"appM":  stack.applicationStatus(t, fixture.leaderMemberAppID),
	}
	if err := stack.Purger.PurgeUser(ctx, fixture.leaderID); err != nil {
		t.Fatalf("second purge must be a no-op: %v", err)
	}
	after := map[string]string{
		"led":   stack.teamStatus(t, fixture.leaderTeamID),
		"other": stack.teamStatus(t, fixture.otherTeamID),
		"appA":  stack.applicationStatus(t, fixture.teamAPendingAppID),
		"appB":  stack.applicationStatus(t, fixture.teamBPendingAppID),
		"appM":  stack.applicationStatus(t, fixture.leaderMemberAppID),
	}
	for key, want := range baseline {
		if after[key] != want {
			t.Fatalf("second purge changed %s: %q -> %q", key, want, after[key])
		}
	}
	if got := stack.memberCount(t, fixture.leaderTeamID); got != 0 {
		t.Fatalf("members after repeated purge = %d, want 0", got)
	}
}

// TestW4PurgerDoesNotTouchOtherTeams covers T-D04.
func TestW4PurgerDoesNotTouchOtherTeams(t *testing.T) {
	fixture := newW4PurgeFixture(t)
	stack := fixture.stack
	ctx := context.Background()

	if status := stack.teamStatus(t, fixture.otherTeamID); status != teamdomain.TeamStatusActive {
		t.Fatalf("other team status = %q, want ACTIVE", status)
	}
	if _, ok := stack.memberRole(t, fixture.otherTeamID, fixture.otherLeaderID); !ok {
		t.Fatal("other team leader was removed")
	}
	if _, ok := stack.memberRole(t, fixture.otherTeamID, fixture.otherMemberID); !ok {
		t.Fatal("other team member was removed")
	}
	if status := stack.applicationStatus(t, fixture.teamBPendingAppID); status != teamdomain.ApplicationPending {
		t.Fatalf("other team pending application = %q, want PENDING", status)
	}
	// The purged leader's membership row is gone from every team.
	if _, found, err := stack.Members.Get(ctx, fixture.otherTeamID, fixture.leaderID); err != nil || found {
		t.Fatalf("purged user has a membership in the other team: found=%v err=%v", found, err)
	}
	// The member of the disbanded team keeps their own application to the other team.
	if status := stack.applicationStatus(t, fixture.leaderMemberAppID); status != teamdomain.ApplicationPending {
		t.Fatalf("disbanded team member's own application = %q, want PENDING", status)
	}
	// The purge does not disband the other team even if the deleted user applied there.
	if _, err := stack.Teams.Get(ctx, fixture.otherTeamID); err != nil {
		t.Fatalf("other team missing: %v", err)
	}
}
