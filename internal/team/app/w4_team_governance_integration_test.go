//go:build integration

package app_test

// W4 独立测试（C1）· TEAM 解散/管理员治理/教师只读/红点/跨域读口
// （08 §2.12-3/4/5、§6-8、§6-11；07 §3.4）。
//
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-C09~C14。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
	teamdomain "jufe-algo/internal/team/internal/domain"
)

// TestW4TeamDisband covers T-C09/C14.
func TestW4TeamDisband(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leaderID, memberID, applicantID := teamNewUserID(), teamNewUserID(), teamNewUserID()
	leader := teamActor(leaderID, authz.RoleStudent, "Leader")
	member := teamActor(memberID, authz.RoleStudent, "Member")
	applicant := teamActor(applicantID, authz.RoleStudent, "Applicant")

	teamID := stack.createTeam(t, leader, "Alpha")
	stack.addMemberDirect(t, teamID, memberID)
	applied, err := stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamID, Reason: "求收留"})
	requireNoError(t, err, "apply")

	// confirmName mismatch is 422 and changes nothing.
	if _, err := stack.Service.Disband(ctx, leader, teamID, "alpha"); err == nil {
		t.Fatal("wrong confirmName must fail")
	} else {
		requireTeamProblem(t, err, problem.Unprocessable, 422)
	}
	if status := stack.teamStatus(t, teamID); status != teamdomain.TeamStatusActive {
		t.Fatalf("team status after wrong confirm = %q", status)
	}
	if got := stack.memberCount(t, teamID); got != 2 {
		t.Fatalf("members after wrong confirm = %d, want 2", got)
	}

	// Correct confirmation: members cleared, pending applications cancelled, status DISBANDED.
	if _, err := stack.Service.Disband(ctx, leader, teamID, "Alpha"); err != nil {
		t.Fatalf("disband: %v", err)
	}
	if status := stack.teamStatus(t, teamID); status != teamdomain.TeamStatusDisbanded {
		t.Fatalf("team status = %q, want DISBANDED", status)
	}
	if got := stack.memberCount(t, teamID); got != 0 {
		t.Fatalf("members after disband = %d, want 0", got)
	}
	if status := stack.applicationStatus(t, applied.Application.ID); status != teamdomain.ApplicationCancelled {
		t.Fatalf("pending application after disband = %q, want CANCELLED", status)
	}
	// The cancelled application counts as an unread processed update; viewed clears it.
	badge, err := stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge")
	if badge.ApplicationUpdates != 1 {
		t.Fatalf("applicant updates = %d, want 1", badge.ApplicationUpdates)
	}
	if _, err := stack.Service.MarkViewed(ctx, applicant, applied.Application.ID); err != nil {
		t.Fatalf("mark viewed: %v", err)
	}
	badge, err = stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge viewed")
	if badge.ApplicationUpdates != 0 {
		t.Fatalf("updates after viewed = %d, want 0", badge.ApplicationUpdates)
	}
	// Disbanded teams no longer accept applications.
	if _, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "Late"), teamapp.JoinApplicationInput{TeamID: teamID}); err == nil {
		t.Fatal("application to a disbanded team must fail")
	} else {
		requireTeamProblem(t, err, problem.FailedPrecondition, 409)
	}

	// Everyone is free: the old leader can recreate the same name, the old member
	// can join a new team immediately.
	newTeam := stack.createTeam(t, leader, "Alpha")
	if got := stack.memberCount(t, newTeam); got != 1 {
		t.Fatalf("recreated team members = %d, want 1", got)
	}
	if _, err := stack.Service.JoinApplication(ctx, member, teamapp.JoinApplicationInput{TeamID: newTeam, Reason: "回归"}); err != nil {
		t.Fatalf("former member apply to new team: %v", err)
	}
}

// TestW4TeamAdminGovernance covers T-C10 (admin force disband/kick; cannot kick leader).
func TestW4TeamAdminGovernance(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	admin := teamActor(teamNewUserID(), authz.RoleAdmin, "Admin")

	// Force disband works for an administrator (second confirmation still required).
	leaderOne := teamActor(teamNewUserID(), authz.RoleStudent, "LeaderOne")
	teamOne := stack.createTeam(t, leaderOne, "Alpha")
	if _, err := stack.Service.Disband(ctx, admin, teamOne, "Alpha"); err != nil {
		t.Fatalf("admin force disband: %v", err)
	}
	if status := stack.teamStatus(t, teamOne); status != teamdomain.TeamStatusDisbanded {
		t.Fatalf("team after admin disband = %q", status)
	}

	// Admin may kick a normal member but never the leader.
	leaderTwoID := teamNewUserID()
	memberTwoID := teamNewUserID()
	leaderTwo := teamActor(leaderTwoID, authz.RoleStudent, "LeaderTwo")
	teamTwo := stack.createTeam(t, leaderTwo, "Beta")
	stack.addMemberDirect(t, teamTwo, memberTwoID)
	if err := stack.Service.KickMember(ctx, admin, teamTwo, memberTwoID); err != nil {
		t.Fatalf("admin kick member: %v", err)
	}
	if _, ok := stack.memberRole(t, teamTwo, memberTwoID); ok {
		t.Fatal("admin kick did not remove the member")
	}
	if err := stack.Service.KickMember(ctx, admin, teamTwo, leaderTwoID); err == nil {
		t.Fatal("admin must not kick the leader")
	} else {
		requireTeamProblem(t, err, problem.FailedPrecondition, 409)
	}

	// 08 §2.12-4: administrators may also take part in ordinary create/join.
	adminTeam := stack.createTeam(t, admin, "AdminTeam")
	if got := stack.memberCount(t, adminTeam); got != 1 {
		t.Fatalf("admin team members = %d, want 1", got)
	}
	leaderThree := teamActor(teamNewUserID(), authz.RoleStudent, "LeaderThree")
	teamThree := stack.createTeam(t, leaderThree, "Gamma")
	// A *different* administrator (not already leading a team) may join normally.
	adminJoin := teamActor(teamNewUserID(), authz.RoleAdmin, "AdminJoin")
	applied, err := stack.Service.JoinApplication(ctx, adminJoin, teamapp.JoinApplicationInput{TeamID: teamThree, Reason: "管理员也参加"})
	requireNoError(t, err, "admin apply")
	_, err = stack.Service.ReviewApplication(ctx, leaderThree, applied.Application.ID, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
	requireNoError(t, err, "approve admin")
	if _, ok := stack.memberRole(t, teamThree, adminJoin.Principal.UserID); !ok {
		t.Fatal("administrator was not added to the team")
	}
}

// TestW4TeamTeacherReadOnly covers T-C11 (08 §2.12-4: teachers are read-only).
func TestW4TeamTeacherReadOnly(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	teacher := teamActor(teamNewUserID(), authz.RoleTeacher, "Teacher")
	leader := teamActor(teamNewUserID(), authz.RoleStudent, "Leader")
	memberID := teamNewUserID()
	leaderID := leader.Principal.UserID
	teamID := stack.createTeam(t, leader, "Alpha")
	stack.addMemberDirect(t, teamID, memberID)
	applied, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "Applicant"), teamapp.JoinApplicationInput{TeamID: teamID, Reason: "申请"})
	requireNoError(t, err, "apply fixture")

	cases := []struct {
		name string
		call func() error
	}{
		{"create", func() error {
			_, err := stack.Service.CreateTeam(ctx, teacher, teamapp.CreateTeamInput{Name: "TeacherTeam"})
			return err
		}},
		{"apply", func() error {
			_, err := stack.Service.JoinApplication(ctx, teacher, teamapp.JoinApplicationInput{TeamID: teamID})
			return err
		}},
		{"review", func() error {
			_, err := stack.Service.ReviewApplication(ctx, teacher, applied.Application.ID, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
			return err
		}},
		{"kick", func() error {
			return stack.Service.KickMember(ctx, teacher, teamID, memberID)
		}},
		{"transfer", func() error {
			_, err := stack.Service.TransferOwnership(ctx, teacher, teamID, leaderID)
			return err
		}},
		{"disband", func() error {
			_, err := stack.Service.Disband(ctx, teacher, teamID, "Alpha")
			return err
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.call()
			if err == nil {
				t.Fatalf("teacher %s must be forbidden", testCase.name)
			}
			requireTeamProblem(t, err, problem.PermissionDenied, 403)
		})
	}

	// Read-only access still works.
	if _, err := stack.Service.GetTeam(ctx, teacher, teamID); err != nil {
		t.Fatalf("teacher get team: %v", err)
	}
	page, err := stack.Service.ListTeams(ctx, teacher, teamapp.ListTeamsInput{Status: teamdomain.TeamStatusActive})
	requireNoError(t, err, "teacher list teams")
	if len(page.Items) == 0 {
		t.Fatal("teacher list returned no active teams")
	}
	if badge, err := stack.Service.BadgeCounts(ctx, teacher); err != nil {
		t.Fatalf("teacher badge: %v", err)
	} else if badge.PendingApplications != 0 || badge.ApplicationUpdates != 0 {
		t.Fatalf("teacher badge = %+v, want zero", badge)
	}
	// No writes leaked from the rejected calls.
	if got := stack.memberCount(t, teamID); got != 2 {
		t.Fatalf("member count after teacher attempts = %d, want 2", got)
	}
	if status := stack.applicationStatus(t, applied.Application.ID); status != teamdomain.ApplicationPending {
		t.Fatalf("application after teacher review = %q, want PENDING", status)
	}
}

// TestW4TeamBadgeAndViewed covers T-C12 (leader vs non-leader red dots).
func TestW4TeamBadgeAndViewed(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leader := teamActor(teamNewUserID(), authz.RoleStudent, "Leader")
	memberID := teamNewUserID()
	teamID := stack.createTeam(t, leader, "Alpha")
	stack.addMemberDirect(t, teamID, memberID)

	// Two pending applications: leader sees 2, ordinary members still see 0.
	firstApp, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "A1"), teamapp.JoinApplicationInput{TeamID: teamID})
	requireNoError(t, err, "apply A1")
	secondApp, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "A2"), teamapp.JoinApplicationInput{TeamID: teamID})
	requireNoError(t, err, "apply A2")
	leaderBadge, err := stack.Service.BadgeCounts(ctx, leader)
	requireNoError(t, err, "leader badge")
	if leaderBadge.PendingApplications != 2 || leaderBadge.ApplicationUpdates != 0 {
		t.Fatalf("leader badge = %+v, want pending=2", leaderBadge)
	}
	memberBadge, err := stack.Service.BadgeCounts(ctx, teamActor(memberID, authz.RoleStudent, "Member"))
	requireNoError(t, err, "member badge")
	if memberBadge.PendingApplications != 0 || memberBadge.ApplicationUpdates != 0 {
		t.Fatalf("member badge = %+v, want zero (pending is leader-only)", memberBadge)
	}

	// Applicant-side red dot: processed + unread, cleared by viewed.
	if _, err := stack.Service.ReviewApplication(ctx, leader, firstApp.Application.ID, teamapp.ReviewInput{
		Decision: teamdomain.ApplicationRejected, Reason: "名额已满",
	}); err != nil {
		t.Fatalf("reject: %v", err)
	}
	applicant := teamActor(firstApp.Application.UserID, authz.RoleStudent, "A1")
	applicantBadge, err := stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge")
	if applicantBadge.ApplicationUpdates != 1 {
		t.Fatalf("applicant updates = %d, want 1", applicantBadge.ApplicationUpdates)
	}
	if _, err := stack.Service.MarkViewed(ctx, applicant, firstApp.Application.ID); err != nil {
		t.Fatalf("mark viewed: %v", err)
	}
	applicantBadge, err = stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge after viewed")
	if applicantBadge.ApplicationUpdates != 0 {
		t.Fatalf("applicant updates after viewed = %d, want 0", applicantBadge.ApplicationUpdates)
	}
	// Leader badge now reflects only the remaining pending request.
	leaderBadge, err = stack.Service.BadgeCounts(ctx, leader)
	requireNoError(t, err, "leader badge after review")
	if leaderBadge.PendingApplications != 1 {
		t.Fatalf("leader pending = %d, want 1", leaderBadge.PendingApplications)
	}
	// Cancel own pending application removes it from the leader's red dot.
	if _, err := stack.Service.CancelApplication(ctx, teamActor(secondApp.Application.UserID, authz.RoleStudent, "A2"), secondApp.Application.ID); err != nil {
		t.Fatalf("cancel application: %v", err)
	}
	leaderBadge, err = stack.Service.BadgeCounts(ctx, leader)
	requireNoError(t, err, "leader badge after cancel")
	if leaderBadge.PendingApplications != 0 {
		t.Fatalf("leader pending after cancel = %d, want 0", leaderBadge.PendingApplications)
	}
}

// TestW4TeamReader covers T-C13.
func TestW4TeamReader(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leaderID, memberID := teamNewUserID(), teamNewUserID()
	leader := teamActor(leaderID, authz.RoleStudent, "Leader")
	teamID := stack.createTeam(t, leader, "Alpha")
	stack.addMemberDirect(t, teamID, memberID)

	brief, ok, err := stack.Reader.TeamBrief(ctx, teamID)
	requireNoError(t, err, "team brief")
	if !ok || brief.Name != "Alpha" || brief.Status != teamdomain.TeamStatusActive || brief.LeaderID != leaderID {
		t.Fatalf("brief = %+v ok=%v", brief, ok)
	}
	members, err := stack.Reader.ListTeamMembers(ctx, teamID)
	requireNoError(t, err, "list members")
	if len(members) != 2 {
		t.Fatalf("members = %v, want 2", members)
	}
	userTeam, ok, err := stack.Reader.GetUserTeam(ctx, leaderID)
	requireNoError(t, err, "get user team")
	if !ok || userTeam.ID != teamID {
		t.Fatalf("user team = %+v ok=%v", userTeam, ok)
	}
	if _, ok, err := stack.Reader.TeamBrief(ctx, teamNewUserID()); err != nil || ok {
		t.Fatalf("missing team brief ok=%v err=%v", ok, err)
	}
	if _, ok, err := stack.Reader.GetUserTeam(ctx, teamNewUserID()); err != nil || ok {
		t.Fatalf("user without team ok=%v err=%v", ok, err)
	}

	if _, err := stack.Service.Disband(ctx, leader, teamID, "Alpha"); err != nil {
		t.Fatalf("disband: %v", err)
	}
	if members, err := stack.Reader.ListTeamMembers(ctx, teamID); err != nil || len(members) != 0 {
		t.Fatalf("disbanded team members = %v err=%v, want empty", members, err)
	}
	if _, ok, err := stack.Reader.GetUserTeam(ctx, leaderID); err != nil || ok {
		t.Fatalf("disbanded leader still has a team: ok=%v err=%v", ok, err)
	}
	brief, ok, err = stack.Reader.TeamBrief(ctx, teamID)
	if err != nil || !ok || brief.Status != teamdomain.TeamStatusDisbanded {
		t.Fatalf("disbanded brief = %+v ok=%v err=%v", brief, ok, err)
	}
}
