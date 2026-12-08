package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func codeOf(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error, got nil")
	}
	code, ok := CodeOf(err)
	if !ok {
		t.Fatalf("expected a domain error, got %v", err)
	}
	return code
}

func TestValidateTeamName(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{name: "trims surrounding spaces", raw: "  Acm  ", want: "Acm"},
		{name: "single character", raw: "A", want: "A"},
		{name: "exactly 32", raw: strings.Repeat("名", 32), want: strings.Repeat("名", 32)},
		{name: "empty", raw: "   ", wantErr: CodeUnprocessable},
		{name: "too long", raw: strings.Repeat("名", 33), wantErr: CodeUnprocessable},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := ValidateTeamName(testCase.raw)
			if testCase.wantErr != "" {
				if codeOf(t, err) != testCase.wantErr {
					t.Fatalf("code = %v", err)
				}
				return
			}
			if err != nil || got != testCase.want {
				t.Fatalf("got %q, err %v; want %q", got, err, testCase.want)
			}
		})
	}
}

func TestValidateIntroAndAnnouncement(t *testing.T) {
	if _, err := ValidateIntro(strings.Repeat("a", MaxIntroLength)); err != nil {
		t.Fatalf("intro at limit: %v", err)
	}
	if code := codeOf(t, func() error { _, err := ValidateIntro(strings.Repeat("a", MaxIntroLength+1)); return err }()); code != CodeUnprocessable {
		t.Fatalf("intro over limit code = %s", code)
	}
	if _, err := ValidateAnnouncement(strings.Repeat("a", MaxAnnouncementLength)); err != nil {
		t.Fatalf("announcement at limit: %v", err)
	}
	if code := codeOf(t, func() error { _, err := ValidateAnnouncement(strings.Repeat("a", MaxAnnouncementLength+1)); return err }()); code != CodeUnprocessable {
		t.Fatalf("announcement over limit code = %s", code)
	}
	intro, err := ValidateIntro("  hi  ")
	if err != nil || intro != "hi" {
		t.Fatalf("intro trim = %q, %v", intro, err)
	}
}

func TestValidateTeamStatusFilter(t *testing.T) {
	for _, raw := range []string{"", TeamStatusActive, TeamStatusDisbanded} {
		if _, err := ValidateTeamStatusFilter(raw); err != nil {
			t.Fatalf("status %q: %v", raw, err)
		}
	}
	if code := codeOf(t, func() error { _, err := ValidateTeamStatusFilter("DELETED"); return err }()); code != CodeInvalidArgument {
		t.Fatalf("invalid status code = %s", code)
	}
}

func TestCheckTeamActive(t *testing.T) {
	if err := CheckTeamActive(Team{Status: TeamStatusActive}); err != nil {
		t.Fatalf("active: %v", err)
	}
	if code := codeOf(t, CheckTeamActive(Team{Status: TeamStatusDisbanded})); code != CodeFailedPrecondition {
		t.Fatalf("disbanded code = %s", code)
	}
}

func TestCheckCapacity(t *testing.T) {
	for _, count := range []int{0, MaxMembers - 1} {
		if err := CheckCapacity(count); err != nil {
			t.Fatalf("count %d: %v", count, err)
		}
	}
	if code := codeOf(t, CheckCapacity(MaxMembers)); code != CodeFailedPrecondition {
		t.Fatalf("full team code = %s", code)
	}
}

func TestMembershipRules(t *testing.T) {
	leader := Member{UserID: "u1", Role: MemberRoleLeader}
	member := Member{UserID: "u2", Role: MemberRoleMember}
	if code := codeOf(t, CheckLeaderCanLeave(leader)); code != CodeFailedPrecondition {
		t.Fatalf("leader leave code = %s", code)
	}
	if err := CheckLeaderCanLeave(member); err != nil {
		t.Fatalf("member leave: %v", err)
	}
	if code := codeOf(t, CheckKickable(leader)); code != CodeFailedPrecondition {
		t.Fatalf("kick leader code = %s", code)
	}
	if err := CheckKickable(member); err != nil {
		t.Fatalf("kick member: %v", err)
	}
}

func TestTransferRules(t *testing.T) {
	member := Member{UserID: "u2", Role: MemberRoleMember}
	if err := CheckTransferTarget("u1", member); err != nil {
		t.Fatalf("valid target: %v", err)
	}
	if code := codeOf(t, CheckTransferTarget("u1", Member{})); code != CodeUnprocessable {
		t.Fatalf("non-member target code = %s", code)
	}
	if code := codeOf(t, CheckTransferTarget("u1", Member{UserID: "u1"})); code != CodeUnprocessable {
		t.Fatalf("self transfer code = %s", code)
	}
	if code := codeOf(t, CheckAlreadyLeader(Member{UserID: "u2", Role: MemberRoleLeader})); code != CodeUnprocessable {
		t.Fatalf("already leader code = %s", code)
	}
}

func TestCheckDisbandConfirm(t *testing.T) {
	if err := CheckDisbandConfirm("Acm", "Acm"); err != nil {
		t.Fatalf("matching confirm: %v", err)
	}
	if code := codeOf(t, CheckDisbandConfirm("Acm", "acm")); code != CodeUnprocessable {
		t.Fatalf("mismatch code = %s", code)
	}
}

func TestApplicationRules(t *testing.T) {
	pending := Application{Status: ApplicationPending}
	if err := CheckPending(pending); err != nil {
		t.Fatalf("pending: %v", err)
	}
	if code := codeOf(t, CheckPending(Application{Status: ApplicationApproved})); code != CodeFailedPrecondition {
		t.Fatalf("processed code = %s", code)
	}
	for _, decision := range []string{ApplicationApproved, ApplicationRejected} {
		got, err := ValidateDecision(decision)
		if err != nil || got != decision {
			t.Fatalf("decision %q: %q, %v", decision, got, err)
		}
	}
	for _, decision := range []string{"", ApplicationPending, ApplicationCancelled, "X"} {
		if code := codeOf(t, func() error { _, err := ValidateDecision(decision); return err }()); code != CodeUnprocessable {
			t.Fatalf("invalid decision %q code = %s", decision, code)
		}
	}
	if _, err := ValidateApplicationReason(""); err != nil {
		t.Fatalf("empty reason: %v", err)
	}
	if _, err := ValidateApplicationReason(" 满员 "); err != nil {
		t.Fatalf("reason: %v", err)
	}
	if code := codeOf(t, func() error {
		_, err := ValidateApplicationReason(strings.Repeat("a", MaxApplicationReasonLength+1))
		return err
	}()); code != CodeUnprocessable {
		t.Fatalf("over-long reason code = %s", code)
	}
}

func TestValidateApplicationStatusFilter(t *testing.T) {
	for _, raw := range []string{"", ApplicationPending, ApplicationApproved, ApplicationRejected, ApplicationCancelled} {
		if _, err := ValidateApplicationStatusFilter(raw); err != nil {
			t.Fatalf("status %q: %v", raw, err)
		}
	}
	if code := codeOf(t, func() error { _, err := ValidateApplicationStatusFilter("DELETED"); return err }()); code != CodeInvalidArgument {
		t.Fatalf("invalid status code = %s", code)
	}
}

func TestDomainErrorFormatting(t *testing.T) {
	err := NotFound("团队 %s 不存在", "abc")
	if code, ok := CodeOf(err); !ok || code != CodeNotFound {
		t.Fatalf("not found code = %s, ok=%v", code, ok)
	}
	if !strings.Contains(err.Error(), "abc") {
		t.Fatalf("message lost args: %v", err)
	}
	if _, ok := CodeOf(errors.New("plain")); ok {
		t.Fatalf("plain error must not be a domain error")
	}
	if code := codeOf(t, AlreadyExists("dup")); code != CodeAlreadyExists {
		t.Fatalf("already exists code = %s", code)
	}
	if code := codeOf(t, FailedPrecondition("state")); code != CodeFailedPrecondition {
		t.Fatalf("failed precondition code = %s", code)
	}
	if code := codeOf(t, InvalidArgument("bad")); code != CodeInvalidArgument {
		t.Fatalf("invalid argument code = %s", code)
	}
	_ = time.Time{}
}
