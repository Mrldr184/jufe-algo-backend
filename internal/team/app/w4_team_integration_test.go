//go:build integration

package app_test

// W4 独立测试（C1）· TEAM 建队/一人一队/队名/pending/审批/容量/成员治理
// （06 W4-07；08 §2.12-1~3、§6-8；07 §3.4）。
//
// 全部走真 PG + 真行锁；并发用例用 WaitGroup + channel gate，不 sleep。
// 规范条款见 .tmp/lead/TEST-PLAN-W4.md 的 T-C01~C08。

import (
	"context"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
	teamdomain "jufe-algo/internal/team/internal/domain"
)

// TestW4TeamCreateAndOneTeamPerUser covers T-C01/C02.
func TestW4TeamCreateAndOneTeamPerUser(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leaderID, memberID := teamNewUserID(), teamNewUserID()
	leader := teamActor(leaderID, authz.RoleStudent, "Leader")
	member := teamActor(memberID, authz.RoleStudent, "Member")

	teamID := stack.createTeam(t, leader, "Alpha")
	team, err := stack.Teams.Get(ctx, teamID)
	if err != nil {
		t.Fatalf("get team: %v", err)
	}
	if team.LeaderID != leaderID || team.Status != teamdomain.TeamStatusActive {
		t.Fatalf("team = %+v, want leader=%s ACTIVE", team, leaderID)
	}
	if role, ok := stack.memberRole(t, teamID, leaderID); !ok || role != teamdomain.MemberRoleLeader {
		t.Fatalf("leader membership = %q ok=%v, want LEADER", role, ok)
	}

	// One team per user: creating another team fails (409 ALREADY_EXISTS).
	if _, err := stack.Service.CreateTeam(ctx, leader, teamapp.CreateTeamInput{Name: "Beta"}); err == nil {
		t.Fatal("second team for the same user must fail")
	} else {
		requireTeamProblem(t, err, problem.AlreadyExists, 409)
	}

	// Apply + approve: the member now has a team and cannot create one.
	applied, err := stack.Service.JoinApplication(ctx, member, teamapp.JoinApplicationInput{TeamID: teamID, Reason: "想加入"})
	requireNoError(t, err, "apply")
	if applied.Application.Status != teamdomain.ApplicationPending {
		t.Fatalf("application status = %q", applied.Application.Status)
	}
	approved, err := stack.Service.ReviewApplication(ctx, leader, applied.Application.ID, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
	requireNoError(t, err, "approve")
	if approved.Application.Status != teamdomain.ApplicationApproved {
		t.Fatalf("approved status = %q", approved.Application.Status)
	}
	if role, ok := stack.memberRole(t, teamID, memberID); !ok || role != teamdomain.MemberRoleMember {
		t.Fatalf("member role = %q ok=%v", role, ok)
	}
	if _, err := stack.Service.CreateTeam(ctx, member, teamapp.CreateTeamInput{Name: "Gamma"}); err == nil {
		t.Fatal("member of a team cannot create another")
	} else {
		requireTeamProblem(t, err, problem.AlreadyExists, 409)
	}
}

// TestW4TeamNameUniqueCaseInsensitive covers T-C03.
func TestW4TeamNameUniqueCaseInsensitive(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	u1, u2 := teamNewUserID(), teamNewUserID()
	actor1 := teamActor(u1, authz.RoleStudent, "U1")
	actor2 := teamActor(u2, authz.RoleStudent, "U2")

	teamID := stack.createTeam(t, actor1, "Alpha")
	for _, name := range []string{"alpha", "ALPHA", " Alpha "} {
		if _, err := stack.Service.CreateTeam(ctx, actor2, teamapp.CreateTeamInput{Name: name}); err == nil {
			t.Fatalf("duplicate active name %q must fail", name)
		} else {
			requireTeamProblem(t, err, problem.AlreadyExists, 409)
		}
	}

	if _, err := stack.Service.Disband(ctx, actor1, teamID, "Alpha"); err != nil {
		t.Fatalf("disband: %v", err)
	}
	// Only ACTIVE names are unique: the same name can be reused after disbanding.
	recreated := stack.createTeam(t, actor2, "alpha")
	team, err := stack.Teams.Get(ctx, recreated)
	if err != nil {
		t.Fatalf("get recreated team: %v", err)
	}
	if team.Name != "alpha" {
		t.Fatalf("recreated name = %q, want trimmed alpha", team.Name)
	}
}

// TestW4TeamApplicationLifecycle covers T-C04/C06 (pending unique, reject then
// reapply, approve cancels other pending, applicant reason preserved).
func TestW4TeamApplicationLifecycle(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leaderAID, leaderBID, applicantID := teamNewUserID(), teamNewUserID(), teamNewUserID()
	leaderA := teamActor(leaderAID, authz.RoleStudent, "LeaderA")
	leaderB := teamActor(leaderBID, authz.RoleStudent, "LeaderB")
	applicant := teamActor(applicantID, authz.RoleStudent, "Applicant")

	teamA := stack.createTeam(t, leaderA, "Alpha")
	teamB := stack.createTeam(t, leaderB, "Beta")

	const reason = "想一起训练"
	first, err := stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamA, Reason: reason})
	requireNoError(t, err, "apply to Alpha")
	// Pending unique: a second pending request to the same team is 409.
	if _, err := stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamA}); err == nil {
		t.Fatal("duplicate pending application must fail")
	} else {
		requireTeamProblem(t, err, problem.AlreadyExists, 409)
	}
	// Leader red dot = pending applications of their own team.
	badge, err := stack.Service.BadgeCounts(ctx, leaderA)
	requireNoError(t, err, "leader badge")
	if badge.PendingApplications != 1 || badge.ApplicationUpdates != 0 {
		t.Fatalf("leader badge = %+v, want pending=1", badge)
	}

	// Reject -> applicant sees one unread processed update; reason is preserved.
	rejected, err := stack.Service.ReviewApplication(ctx, leaderA, first.Application.ID, teamapp.ReviewInput{
		Decision: teamdomain.ApplicationRejected, Reason: "本次名额已满",
	})
	requireNoError(t, err, "reject")
	if rejected.Application.Status != teamdomain.ApplicationRejected {
		t.Fatalf("status = %q", rejected.Application.Status)
	}
	if stored := stack.application(t, first.Application.ID); stored.Reason != reason {
		t.Fatalf("applicant reason overwritten: %q, want %q", stored.Reason, reason)
	}
	applicantBadge, err := stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge")
	if applicantBadge.ApplicationUpdates != 1 || applicantBadge.PendingApplications != 0 {
		t.Fatalf("applicant badge = %+v, want updates=1", applicantBadge)
	}
	if _, err := stack.Service.MarkViewed(ctx, applicant, first.Application.ID); err != nil {
		t.Fatalf("mark viewed: %v", err)
	}
	applicantBadge, err = stack.Service.BadgeCounts(ctx, applicant)
	requireNoError(t, err, "applicant badge after viewed")
	if applicantBadge.ApplicationUpdates != 0 {
		t.Fatalf("viewed application still unread: %+v", applicantBadge)
	}

	// Rejected can reapply; leader approves and the other team's pending request
	// is cancelled in the same transaction.
	second, err := stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamA, Reason: "再试一次"})
	requireNoError(t, err, "reapply to Alpha")
	pendingB, err := stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamB, Reason: "也申请 Beta"})
	requireNoError(t, err, "apply to Beta")
	if _, err := stack.Service.ReviewApplication(ctx, leaderA, second.Application.ID, teamapp.ReviewInput{
		Decision: teamdomain.ApplicationApproved, Reason: "通过",
	}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if status := stack.applicationStatus(t, pendingB.Application.ID); status != teamdomain.ApplicationCancelled {
		t.Fatalf("other pending application = %q, want CANCELLED", status)
	}
	if status := stack.applicationStatus(t, second.Application.ID); status != teamdomain.ApplicationApproved {
		t.Fatalf("approved application = %q", status)
	}
	badge, err = stack.Service.BadgeCounts(ctx, leaderA)
	requireNoError(t, err, "leader badge after approval")
	if badge.PendingApplications != 0 {
		t.Fatalf("pending badge after approval = %d, want 0", badge.PendingApplications)
	}
	// A member of Alpha applying to Beta is rejected by the state rule:
	// 08 §2.12-2 / private.yaml 均定稿为 409 FAILED_PRECONDITION（状态冲突），
	// 只有「目标队已有 PENDING 重复申请」才是 409 ALREADY_EXISTS。
	_, err = stack.Service.JoinApplication(ctx, applicant, teamapp.JoinApplicationInput{TeamID: teamB})
	if err == nil {
		t.Fatal("member of another team must not apply")
	}
	requireTeamProblem(t, err, problem.FailedPrecondition, 409)
}

// w4TeamMaxMembersLiteral pins the contract ceiling (08 §2.12-1 / 07 §3.4:
// 含队长 ≤10). Fixtures AND expectations use this literal instead of
// domain.MaxMembers, so mutating the constant cannot turn every assertion green.
const w4TeamMaxMembersLiteral = 10

// TestW4TeamReviewCapacity covers T-C07 (concurrent approvals with real row locks).
func TestW4TeamReviewCapacity(t *testing.T) {
	if teamdomain.MaxMembers != w4TeamMaxMembersLiteral {
		t.Fatalf("domain.MaxMembers = %d, want literal %d (08 §2.12-1)", teamdomain.MaxMembers, w4TeamMaxMembersLiteral)
	}
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()

	setup := func(t *testing.T, membersBefore int) (leader teamapp.Actor, teamID string, appA, appB string) {
		t.Helper()
		leaderID := teamNewUserID()
		leader = teamActor(leaderID, authz.RoleStudent, "Leader")
		teamID = stack.createTeam(t, leader, "Team-"+leaderID[:8])
		for i := 1; i < membersBefore; i++ {
			stack.addMemberDirect(t, teamID, teamNewUserID())
		}
		if got := stack.memberCount(t, teamID); got != membersBefore {
			t.Fatalf("fixture members = %d, want %d", got, membersBefore)
		}
		appOne, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "A1"), teamapp.JoinApplicationInput{TeamID: teamID})
		requireNoError(t, err, "apply A1")
		appTwo, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "A2"), teamapp.JoinApplicationInput{TeamID: teamID})
		requireNoError(t, err, "apply A2")
		return leader, teamID, appOne.Application.ID, appTwo.Application.ID
	}

	// reviewPair releases both goroutines through one channel barrier. The
	// explicit ready handshake makes both transactions reach teams.Lock as close
	// to simultaneously as possible without sleeping; under a mutant that removes
	// FOR UPDATE the two approvals can both observe 9 members and both commit.
	reviewPair := func(leader teamapp.Actor, appA, appB string) (errA, errB error) {
		var wg sync.WaitGroup
		ready := make(chan struct{}, 2)
		gate := make(chan struct{})
		wg.Add(2)
		run := func(appID string, target *error) {
			defer wg.Done()
			ready <- struct{}{}
			<-gate
			_, *target = stack.Service.ReviewApplication(context.Background(), leader, appID, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
		}
		go run(appA, &errA)
		go run(appB, &errB)
		<-ready
		<-ready
		close(gate)
		wg.Wait()
		// Bounded retry for PostgreSQL transient errors only (no sleep).
		for attempt := 0; attempt < 3 && (teamTransient(errA) || teamTransient(errB)); attempt++ {
			if teamTransient(errA) {
				_, errA = stack.Service.ReviewApplication(context.Background(), leader, appA, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
			}
			if teamTransient(errB) {
				_, errB = stack.Service.ReviewApplication(context.Background(), leader, appB, teamapp.ReviewInput{Decision: teamdomain.ApplicationApproved})
			}
		}
		return errA, errB
	}

	// Five independent rounds: removing FOR UPDATE must break at least 3 of 5
	// (the real row lock is deterministic: exactly one approval wins every round).
	t.Run("9 members x 5 rounds: exactly one of two concurrent approvals wins", func(t *testing.T) {
		const rounds = 5
		successRounds := 0
		for round := 0; round < rounds; round++ {
			leader, teamID, appA, appB := setup(t, w4TeamMaxMembersLiteral-1)
			errA, errB := reviewPair(leader, appA, appB)
			successes, failures := 0, 0
			for _, err := range []error{errA, errB} {
				if err == nil {
					successes++
					continue
				}
				failures++
				requireTeamProblem(t, err, problem.FailedPrecondition, 409)
			}
			if successes != 1 || failures != 1 {
				t.Fatalf("round %d: approvals = success:%d failure:%d, want 1/1 (team row lock lost)", round, successes, failures)
			}
			if got := stack.memberCount(t, teamID); got != w4TeamMaxMembersLiteral {
				t.Fatalf("round %d: member count = %d, want literal %d", round, got, w4TeamMaxMembersLiteral)
			}
			statuses := []string{stack.applicationStatus(t, appA), stack.applicationStatus(t, appB)}
			approved, pending := 0, 0
			for _, status := range statuses {
				switch status {
				case teamdomain.ApplicationApproved:
					approved++
				case teamdomain.ApplicationPending:
					pending++
				default:
					t.Fatalf("round %d: unexpected application status %q", round, status)
				}
			}
			if approved != 1 || pending != 1 {
				t.Fatalf("round %d: application statuses = %v, want one APPROVED one PENDING", round, statuses)
			}
			successRounds++
		}
		if successRounds != rounds {
			t.Fatalf("serialized approval rounds = %d/%d", successRounds, rounds)
		}
	})

	// Literal 11th-person intent: fill to exactly 10 (literal), then approving an
	// existing pending application must be rejected; a fresh application is also
	// rejected because the team is already full.
	t.Run("10 members: 11th approval and fresh application are rejected", func(t *testing.T) {
		leader, teamID, appA, appB := setup(t, w4TeamMaxMembersLiteral-1)
		// Fill the last seat after the pending applications were created (10 literal).
		stack.addMemberDirect(t, teamID, teamNewUserID())
		if got := stack.memberCount(t, teamID); got != w4TeamMaxMembersLiteral {
			t.Fatalf("fixture members = %d, want literal %d", got, w4TeamMaxMembersLiteral)
		}
		errA, errB := reviewPair(leader, appA, appB)
		for _, err := range []error{errA, errB} {
			requireTeamProblem(t, err, problem.FailedPrecondition, 409)
		}
		if got := stack.memberCount(t, teamID); got != w4TeamMaxMembersLiteral {
			t.Fatalf("member count after rejected approvals = %d, want literal %d", got, w4TeamMaxMembersLiteral)
		}
		for _, appID := range []string{appA, appB} {
			if status := stack.applicationStatus(t, appID); status != teamdomain.ApplicationPending {
				t.Fatalf("full-team application = %q, want PENDING", status)
			}
		}
		// The 11th person cannot even create a pending application.
		_, err := stack.Service.JoinApplication(ctx, teamActor(teamNewUserID(), authz.RoleStudent, "11th"), teamapp.JoinApplicationInput{TeamID: teamID})
		requireTeamProblem(t, err, problem.FailedPrecondition, 409)
	})
}

// TestW4TeamMembershipRules covers T-C08 (kick/leave/transfer).
func TestW4TeamMembershipRules(t *testing.T) {
	stack := newTeamStack(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	leaderID, memberID, otherID, outsiderID := teamNewUserID(), teamNewUserID(), teamNewUserID(), teamNewUserID()
	leader := teamActor(leaderID, authz.RoleStudent, "Leader")
	member := teamActor(memberID, authz.RoleStudent, "Member")

	teamID := stack.createTeam(t, leader, "Alpha")
	stack.addMemberDirect(t, teamID, memberID)
	stack.addMemberDirect(t, teamID, otherID)
	if got := stack.memberCount(t, teamID); got != 3 {
		t.Fatalf("members = %d, want 3", got)
	}

	// Kick: member cannot kick; leader cannot kick themselves (the leader row).
	if err := stack.Service.KickMember(ctx, member, teamID, otherID); err == nil {
		t.Fatal("member kick must be forbidden")
	} else {
		requireTeamProblem(t, err, problem.PermissionDenied, 403)
	}
	if err := stack.Service.KickMember(ctx, leader, teamID, leaderID); err == nil {
		t.Fatal("kicking the leader must fail")
	} else {
		requireTeamProblem(t, err, problem.FailedPrecondition, 409)
	}
	if err := stack.Service.KickMember(ctx, leader, teamID, memberID); err != nil {
		t.Fatalf("leader kick: %v", err)
	}
	if _, ok := stack.memberRole(t, teamID, memberID); ok {
		t.Fatal("kicked member still present")
	}
	// Kicked members can immediately join/create another team.
	if _, err := stack.Service.CreateTeam(ctx, member, teamapp.CreateTeamInput{Name: "MemberTeam"}); err != nil {
		t.Fatalf("kicked member create team: %v", err)
	}

	// Leader must transfer before leaving; a non-leader can leave directly.
	if err := stack.Service.Leave(ctx, leader, teamID); err == nil {
		t.Fatal("leader leave without transfer must fail")
	} else {
		requireTeamProblem(t, err, problem.FailedPrecondition, 409)
	}
	// Invite another member back for the leave test.
	stack.addMemberDirect(t, teamID, outsiderID)
	if err := stack.Service.Leave(ctx, teamActor(outsiderID, authz.RoleStudent, "Outsider"), teamID); err != nil {
		t.Fatalf("member leave: %v", err)
	}
	if err := stack.Service.Leave(ctx, teamActor(outsiderID, authz.RoleStudent, "Outsider"), teamID); err == nil {
		t.Fatal("leaving twice must fail")
	} else {
		requireTeamProblem(t, err, problem.NotFound, 404)
	}

	// Transfer: roles swap and teams.leader_id follows; then the old leader may leave.
	transferTargetID := teamNewUserID()
	transferTarget := teamActor(transferTargetID, authz.RoleStudent, "TransferTarget")
	stack.addMemberDirect(t, teamID, transferTargetID)
	if _, err := stack.Service.TransferOwnership(ctx, leader, teamID, transferTargetID); err != nil {
		t.Fatalf("transfer: %v", err)
	}
	team, err := stack.Teams.Get(ctx, teamID)
	requireNoError(t, err, "get team after transfer")
	if team.LeaderID != transferTargetID {
		t.Fatalf("leader_id = %s, want %s", team.LeaderID, transferTargetID)
	}
	if role, _ := stack.memberRole(t, teamID, leaderID); role != teamdomain.MemberRoleMember {
		t.Fatalf("old leader role = %q, want MEMBER", role)
	}
	if role, _ := stack.memberRole(t, teamID, transferTargetID); role != teamdomain.MemberRoleLeader {
		t.Fatalf("new leader role = %q, want LEADER", role)
	}
	if err := stack.Service.Leave(ctx, leader, teamID); err != nil {
		t.Fatalf("old leader leave after transfer: %v", err)
	}

	// Transfer edge cases: to self -> 422, to a non-member -> 422, by a non-leader -> 403.
	newLeader := transferTarget
	if _, err := stack.Service.TransferOwnership(ctx, newLeader, teamID, transferTargetID); err == nil {
		t.Fatal("transfer to self must fail")
	} else {
		requireTeamProblem(t, err, problem.Unprocessable, 422)
	}
	if _, err := stack.Service.TransferOwnership(ctx, newLeader, teamID, teamNewUserID()); err == nil {
		t.Fatal("transfer to non-member must fail")
	} else {
		requireTeamProblem(t, err, problem.Unprocessable, 422)
	}
	nonLeaderID := teamNewUserID()
	stack.addMemberDirect(t, teamID, nonLeaderID)
	if _, err := stack.Service.TransferOwnership(ctx, teamActor(nonLeaderID, authz.RoleStudent, "N"), teamID, newLeader.Principal.UserID); err == nil {
		t.Fatal("non-leader transfer must fail")
	} else {
		requireTeamProblem(t, err, problem.PermissionDenied, 403)
	}
}
