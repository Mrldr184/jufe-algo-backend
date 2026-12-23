package app

// L2：/api/contests 的 scope / q / from-to / joined 校验与游标筛选指纹。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/problem"
)

func contestQueryFixture() (*sortTestContestRepo, *ContestService, Principal) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := &sortTestContestRepo{}
	return repo, NewContestService(repo, nil, &sortTestClock{now: t0}), Principal{UserID: "user-1", Role: "STUDENT"}
}

func TestContestQueryDefaultScopeKeepsLegacyBehavior(t *testing.T) {
	repo, svc, principal := contestQueryFixture()
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: "user-1", Limit: 10}); err != nil {
		t.Fatalf("default scope: %v", err)
	}
	if repo.gotQuery.Scope != "MINE" || repo.gotQuery.UserID != "user-1" || repo.gotQuery.Joined {
		t.Fatalf("default normalized query = %+v", repo.gotQuery)
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: "user-2", Limit: 10}); err == nil {
		t.Fatal("student reading another user's contests must be refused")
	}
	staff := Principal{UserID: "staff-1", Role: "ASSISTANT"}
	if _, err := svc.ListContests(context.Background(), staff, ContestQuery{UserID: "user-2", Limit: 10}); err != nil {
		t.Fatalf("staff MINE user_id must keep working: %v", err)
	}
}

func TestContestQueryAllScopeUsesCallerAndRejectsUserID(t *testing.T) {
	repo, svc, principal := contestQueryFixture()
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "all", Limit: 10}); err != nil {
		t.Fatalf("scope=ALL: %v", err)
	}
	if repo.gotQuery.Scope != "ALL" || repo.gotQuery.UserID != principal.UserID {
		t.Fatalf("scope=ALL query = %+v, want ALL for caller %s", repo.gotQuery, principal.UserID)
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", UserID: principal.UserID, Limit: 10}); err != nil {
		t.Fatalf("scope=ALL with the caller's own user_id must be accepted: %v", err)
	}
	bad := []ContestQuery{
		{Scope: "ALL", UserID: "user-2", Limit: 10},
	}
	for _, query := range bad {
		if _, err := svc.ListContests(context.Background(), principal, query); err == nil {
			t.Errorf("scope=ALL with another user_id %q must be rejected", query.UserID)
		}
	}
	staff := Principal{UserID: "staff-1", Role: "ADMIN"}
	if _, err := svc.ListContests(context.Background(), staff, ContestQuery{Scope: "ALL", UserID: "user-2", Limit: 10}); err == nil {
		t.Fatal("staff scope=ALL with another user_id must be rejected")
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "OTHER", Limit: 10}); err == nil {
		t.Fatal("unknown scope must be rejected")
	}
}

func TestContestQueryFiltersValidation(t *testing.T) {
	repo, svc, principal := contestQueryFixture()
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: principal.UserID, Joined: true, Limit: 10}); err == nil {
		t.Fatal("joined=true without scope=ALL must be rejected")
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", Joined: true, Limit: 10}); err != nil {
		t.Fatalf("scope=ALL joined=true: %v", err)
	}
	if !repo.gotQuery.Joined {
		t.Fatal("joined=true was not forwarded to the repository")
	}
	from := time.Date(2026, 12, 1, 8, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	to := time.Date(2026, 12, 2, 8, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", Q: "  Codeforces  ", From: &from, To: &to, Limit: 10}); err != nil {
		t.Fatalf("filtered ALL query: %v", err)
	}
	if repo.gotQuery.Q != "Codeforces" || repo.gotQuery.From == nil || repo.gotQuery.To == nil ||
		repo.gotQuery.From.Location() != time.UTC || !repo.gotQuery.From.Equal(from) {
		t.Fatalf("normalized filters = %+v", repo.gotQuery)
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", Q: "", Limit: 10}); err != nil {
		t.Fatalf("empty q: %v", err)
	}
	longQ := make([]rune, 101)
	for i := range longQ {
		longQ[i] = '题'
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", Q: string(longQ), Limit: 10}); err == nil {
		t.Fatal("q longer than 100 runes must be rejected")
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{Scope: "ALL", From: &to, To: &from, Limit: 10}); err == nil {
		t.Fatal("from > to must be rejected")
	}
	if _, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: principal.UserID, Phase: "BOGUS", Limit: 10}); err == nil {
		t.Fatal("unknown phase must be rejected")
	}
}

func TestContestQueryCursorRejectsChangedFilters(t *testing.T) {
	_, svc, principal := contestQueryFixture()
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	base := ContestQuery{Scope: "ALL", Q: "round", Platform: "CODEFORCES", Limit: 10}
	normalized, err := NormalizeContestQuery(principal, base)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	cursor := &ContestCursor{Snapshot: t0, StartAt: t0, ID: "0192f0c4-7a3b-7c4d-8e9f-0000000000e1",
		Filters: ContestFilterFingerprint(normalized)}
	base.After = cursor
	if _, err := svc.ListContests(context.Background(), principal, base); err != nil {
		t.Fatalf("matching cursor filters: %v", err)
	}
	changed := base
	changed.Q = "round 2"
	if _, err := svc.ListContests(context.Background(), principal, changed); err == nil {
		t.Fatal("cursor reused with a different q must be rejected")
	}
	changed = base
	changed.Scope = "MINE"
	changed.UserID = principal.UserID
	if _, err := svc.ListContests(context.Background(), principal, changed); err == nil {
		t.Fatal("cursor reused with a different scope must be rejected")
	}
	legacy := base
	legacy.After = &ContestCursor{Snapshot: t0, StartAt: t0, ID: cursor.ID}
	if _, err := svc.ListContests(context.Background(), principal, legacy); err != nil {
		t.Fatalf("direct caller cursor without fingerprint must stay accepted: %v", err)
	}
}

// TestContestQueryRejectsInvalidLimit pins the contract bound (1..100): an
// invalid limit is 400 INVALID_ARGUMENT, never silently replaced by 20.
func TestContestQueryRejectsInvalidLimit(t *testing.T) {
	_, svc, principal := contestQueryFixture()
	for _, limit := range []int{0, -1, 101} {
		_, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: principal.UserID, Limit: limit})
		if err == nil || problem.AsError(err) == nil || problem.AsError(err).Status != 400 ||
			problem.AsError(err).Code != problem.InvalidArgument {
			t.Fatalf("limit=%d err = %v, want 400 INVALID_ARGUMENT", limit, err)
		}
	}
	for _, limit := range []int{1, 100} {
		if _, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: principal.UserID, Limit: limit}); err != nil {
			t.Fatalf("limit=%d must be accepted: %v", limit, err)
		}
	}
}

func TestContestFilterFingerprintCoversEveryFilter(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	base := ContestQuery{Scope: "ALL", UserID: "u1", Platform: "CODEFORCES", Phase: "RUNNING", Q: "abc", From: &from, To: &to, Joined: true}
	basePrint := ContestFilterFingerprint(base)
	if len(basePrint) != 64 {
		t.Fatalf("fingerprint length = %d, want 64 hex", len(basePrint))
	}
	mutations := []ContestQuery{
		func() ContestQuery { q := base; q.Scope = "MINE"; return q }(),
		func() ContestQuery { q := base; q.UserID = "u2"; return q }(),
		func() ContestQuery { q := base; q.Platform = "ATCODER"; return q }(),
		func() ContestQuery { q := base; q.Phase = "FINISHED"; return q }(),
		func() ContestQuery { q := base; q.Q = "abcd"; return q }(),
		func() ContestQuery { q := base; later := from.Add(time.Hour); q.From = &later; return q }(),
		func() ContestQuery { q := base; later := to.Add(time.Hour); q.To = &later; return q }(),
		func() ContestQuery { q := base; q.Joined = false; return q }(),
	}
	for i, mutated := range mutations {
		if got := ContestFilterFingerprint(mutated); got == basePrint {
			t.Errorf("mutation %d did not change the fingerprint", i)
		}
	}
}
