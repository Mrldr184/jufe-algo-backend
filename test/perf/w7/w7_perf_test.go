package w7perf_test

// W7-03 performance baseline entry point.
//
// Run against the dedicated 127.0.0.1:15433/algo_w7perf database:
//
//	$env:JUFE_PERF_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo_w7perf?sslmode=disable'
//	$env:JUFE_PERF_REPORT_DIR='<workspace>.tmpleadcloseoutw7-perf'
//	go test -count=1 -run TestW7PerformanceBaseline -v -timeout 30m ./test/perf/w7/
//
// Without the DSN the test skips (PR CI has no database); with a wrong database it
// fails instead of touching a shared one.

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestW7PerformanceBaseline(t *testing.T) {
	if testing.Short() {
		t.Skip("performance baseline skipped in -short mode")
	}
	stack := newPerfStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	stack.Fixture = buildFixture()
	facts, err := stack.seedFixture(ctx)
	if err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	assertFixtureScale(t, facts)
	sessions, err := stack.loginSessions(ctx)
	if err != nil {
		t.Fatalf("login fixture accounts: %v", err)
	}

	refreshStart := time.Now()
	if err := stack.OJD.Rankings.RefreshAll(ctx); err != nil {
		t.Fatalf("refresh ranking snapshots: %v", err)
	}
	refreshMS := milliseconds(time.Since(refreshStart))
	if err := stack.Pool.QueryRow(ctx, "SELECT count(*) FROM ojdata.ranking_snapshots").Scan(&facts.Snapshots); err != nil {
		t.Fatalf("count ranking snapshots: %v", err)
	}

	results := stack.measureReadPaths(ctx, sessions.student, sessions.teacher)
	results = append(results, stack.measureSnapshotLifecycle(ctx, sessions.student)...)
	exportResults, evidence := stack.measureExport(ctx, sessions.admins)
	results = append(results, exportResults...)
	results = append(results, stack.measureConcurrency(ctx, sessions.ranks)...)

	plans := stack.capturePlans(ctx)
	report := buildReport(stack, facts, refreshMS, results, evidence, plans)
	dir, err := writeReport(reportDir(stack.ModuleRoot), report)
	if err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("report: %s/PERF-REPORT.md (+ perf-w7.json, explain.md)", dir)
	logResults(t, results)

	failed := 0
	for _, result := range results {
		if !result.Pass {
			failed++
			t.Errorf("%s: P95=%.2fms exceeds budget %.0fms (%s) %s",
				result.Name, result.P95MS, result.BudgetMS, failureSuffix(result), extraLabel(result.Extra))
		}
	}
	t.Logf("scenario summary: %d/%d PASS, %d FAIL", len(results)-failed, len(results), failed)
}

type perfSessions struct {
	student sessionState
	teacher sessionState
	admins  []sessionState
	ranks   []sessionState
}

func (s *perfStack) loginSessions(ctx context.Context) (perfSessions, error) {
	fx := s.Fixture
	student, err := s.login(ctx, fx.Usernames[0])
	if err != nil {
		return perfSessions{}, err
	}
	teacher, err := s.login(ctx, fx.TeacherUser)
	if err != nil {
		return perfSessions{}, fmt.Errorf("teacher login: %w", err)
	}
	admins := make([]sessionState, 0, len(fx.AdminUsernames))
	for _, username := range fx.AdminUsernames {
		session, err := s.login(ctx, username)
		if err != nil {
			return perfSessions{}, fmt.Errorf("admin %s login: %w", username, err)
		}
		admins = append(admins, session)
	}
	// 100 concurrent ranking readers authenticate as 20 distinct students: one shared
	// cookie would serialize on the same scs session row and measure contention instead
	// of the read path.
	ranks := make([]sessionState, 0, 20)
	for i := 0; i < 20; i++ {
		session, err := s.login(ctx, fx.Usernames[i])
		if err != nil {
			return perfSessions{}, fmt.Errorf("ranking session %s login: %w", fx.Usernames[i], err)
		}
		ranks = append(ranks, session)
	}
	return perfSessions{student: student, teacher: teacher, admins: admins, ranks: ranks}, nil
}

// measureExport bundles the three export scenarios (precheck / create / generate).
func (s *perfStack) measureExport(ctx context.Context, admins []sessionState) ([]scenarioResult, exportEvidence) {
	precheck := s.measureExportPrecheck(ctx)
	create, jobID := s.measureExportCreate(ctx, admins)
	generate, evidence := s.measureExportGeneration(ctx, admins[0], jobID)
	return []scenarioResult{precheck, create, generate}, evidence
}

func assertFixtureScale(t *testing.T, facts seedFacts) {
	t.Helper()
	checks := []struct {
		label string
		got   int64
		want  int64
	}{
		{"students", facts.Students, perfUsers},
		{"users (students+teacher+admins)", facts.Users, perfUsers + perfAdmins + 1},
		{"classes", facts.Classes, perfClasses},
		{"memberships", facts.Memberships, perfUsers},
		{"teams", facts.Teams, perfTeams},
		{"team_members", facts.TeamMembers, perfTeams * perfTeamSize},
		{"submissions", facts.Submissions, perfSubmissions},
		{"solved_problems", facts.SolvedProblems, perfUsers * perfSolvedEach},
		{"platform_stats", facts.PlatformStats, perfUsers*perfPlatforms + 100},
		{"tasks", facts.Tasks, 3},
		{"task_targets", facts.TaskTargets, 3},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("fixture %s = %d, want %d", check.label, check.got, check.want)
		}
	}
	if facts.ACSubmissions <= 0 || facts.ACSubmissions >= facts.Submissions {
		t.Errorf("fixture AC submissions = %d, want 0 < AC < %d", facts.ACSubmissions, facts.Submissions)
	}
}

func logResults(t *testing.T, results []scenarioResult) {
	t.Helper()
	for _, result := range results {
		t.Logf("%-10s %-36s n=%-4d p50=%8.2fms p95=%8.2fms p99=%8.2fms max=%8.2fms budget=%6.0fms %s",
			result.Group, result.Name, result.N, result.P50MS, result.P95MS, result.P99MS,
			result.MaxMS, result.BudgetMS, passLabel(result.Pass))
	}
}
