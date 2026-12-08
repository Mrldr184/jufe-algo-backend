package app_test

// W3 signals / class-statistics defect regression tests against the real PostgreSQL
// read model (GOLDEN-REPORT D3/D5/D6/D9). They skip when JUFE_TEST_POSTGRES_DSN is
// not set, so the PR tier stays database-free (04 §9).

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

const (
	fixUserA = "0192f0c4-7a3b-7c4d-8e9f-00000000f001"
	fixUserB = "0192f0c4-7a3b-7c4d-8e9f-00000000f002"
	fixUserC = "0192f0c4-7a3b-7c4d-8e9f-00000000f003"
	fixUserD = "0192f0c4-7a3b-7c4d-8e9f-00000000f004"
	fixTeam  = "0192f0c4-7a3b-7c4d-8e9f-00000000f0d1"
	fixAdmin = "0192f0c4-7a3b-7c4d-8e9f-00000000f0c1"
	fixElec  = "0192f0c4-7a3b-7c4d-8e9f-00000000f0c2"
)

func fixNewDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	pool, err := db.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func fixUser(t *testing.T, pool *pgxpool.Pool, id, username, role, status string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES ($1, $2, $3, $4, $5, 'x')`, id, username, username, role, status)
	if err != nil {
		t.Fatalf("insert user %s: %v", username, err)
	}
}

func fixSolved(t *testing.T, pool *pgxpool.Pool, user, platform, key string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
		VALUES ($1, $2, $3, $3, $4)`, user, platform, key, at)
	if err != nil {
		t.Fatalf("insert solved %s/%s: %v", user, key, err)
	}
}

func fixPlatformStats(t *testing.T, pool *pgxpool.Pool, user, platform string, totalAC, totalSubmits, acSubmits int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())`, user, platform, totalAC, totalSubmits, acSubmits)
	if err != nil {
		t.Fatalf("insert platform stats %s/%s: %v", user, platform, err)
	}
}

func fixSubmission(t *testing.T, pool *pgxpool.Pool, user, platform, externalID, key, verdict string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
		VALUES ($1, $2, $3, $4, $5, $5, $6, $7)`,
		uuid.New(), user, platform, externalID, key, verdict, at)
	if err != nil {
		t.Fatalf("insert submission %s/%s: %v", user, externalID, err)
	}
}

func fixSignalMap(t *testing.T, signals []achievement.Signals) map[string]achievement.Signals {
	t.Helper()
	out := make(map[string]achievement.Signals, len(signals))
	for i, id := range []string{fixUserA, fixUserB, fixUserC} {
		if i < len(signals) {
			out[id] = signals[i]
		}
	}
	return out
}

func fixSignalsService(t *testing.T, pool *pgxpool.Pool) []achievement.Signals {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := app.NewSignalsService(repo.New(pool), fixedGoldenClock{}, nil, logger)
	signals, err := service.ComputeAll(context.Background())
	if err != nil {
		t.Fatalf("ComputeAll: %v", err)
	}
	return signals
}

// TestFixSignalsKnownGapsClosed reproduces D1/D2/D3 end to end: the golden file's
// knownGaps are exactly the fields the old Signals job never filled. Asserting them
// (instead of skipping) proves all 8 WA-gated badges plus #11/#14 can now unlock.
func TestFixSignalsKnownGapsClosed(t *testing.T) {
	testutil.RequirePostgres(t, "achievement Signals aggregation (timezone/windows/gaps/daily)")
	var golden goldenSignalsFile
	loadGolden(t, "achievements_signals.json", &golden)

	pool := fixNewDB(t)
	seedSignalsFixture(t, pool)
	signals := fixSignalsService(t, pool)
	if len(signals) != len(golden.Users) {
		t.Fatalf("signals users = %d, want %d", len(signals), len(golden.Users))
	}
	for i, want := range golden.Users {
		got := signals[i]
		t.Run(want.Name, func(t *testing.T) {
			for field, value := range want.Expect {
				assertSignalField(t, got, field, value)
			}
			if len(want.KnownGaps) == 0 {
				return
			}
			// The former known gaps are now spec-required values, not skips. One
			// golden expectation is a hand-derivation slip and must not be copied:
			// buildSignalEvents() creates 35 WRONG_ANSWER rows at 10:00..10:34 on
			// 2026-09-10 (one per minute), so any 1-hour window contains 35 — the
			// golden file says 31 (derived from the 2-minute midnight batch only).
			// The JSON is intentionally left untouched (golden freeze); the correct
			// value is asserted here and reported.
			const correctedMaxWAIn1h = 35
			for _, gap := range want.KnownGaps {
				expected := gap.Expected
				if gap.Field == "MaxWAIn1h" {
					expected = float64(correctedMaxWAIn1h)
				}
				assertSignalField(t, got, gap.Field, expected)
			}
		})
	}
}

// TestFixTeamAggregatesUseCareerAC reproduces D5: team AC must be the sum of member
// career AC (08 §1), not the number of AC submission rows; team WA must be the sum
// of member WRONG_ANSWER rows. The member fields must use the same sources.
func TestFixTeamAggregatesUseCareerAC(t *testing.T) {
	testutil.RequirePostgres(t, "signals team aggregates")
	pool := fixNewDB(t)
	ctx := context.Background()
	at := goldenNow

	fixUser(t, pool, fixUserA, "fixa", "STUDENT", "ACTIVE")
	fixUser(t, pool, fixUserB, "fixb", "STUDENT", "ACTIVE")
	fixUser(t, pool, fixUserC, "fixc", "STUDENT", "ACTIVE")

	// Career AC: A = 3 non-LeetCode + GREATEST(5, 2) = 8; B = 2; C = 1.
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-1", at)
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-2", at)
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-3", at)
	fixSolved(t, pool, fixUserA, "LEETCODE", "a-lc-1", at)
	fixSolved(t, pool, fixUserA, "LEETCODE", "a-lc-2", at)
	fixSolved(t, pool, fixUserB, "CODEFORCES", "b-1", at)
	fixSolved(t, pool, fixUserB, "CODEFORCES", "b-2", at)
	fixSolved(t, pool, fixUserC, "CODEFORCES", "c-1", at)
	fixPlatformStats(t, pool, fixUserA, "CODEFORCES", 3, 11, 3)
	fixPlatformStats(t, pool, fixUserA, "LEETCODE", 5, 30, 5)
	fixPlatformStats(t, pool, fixUserB, "CODEFORCES", 2, 4, 2)
	fixPlatformStats(t, pool, fixUserC, "CODEFORCES", 1, 1, 1)

	// Real submissions: 3 AC + 8 WA for A, 2 AC + 2 WA for B, 1 AC for C.
	day := time.Date(2026, 12, 1, 10, 0, 0, 0, domain.Shanghai)
	for i := 0; i < 3; i++ {
		fixSubmission(t, pool, fixUserA, "CODEFORCES", "a-ac-"+itoa(i), "a-"+itoa(i), "AC", day.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 8; i++ {
		fixSubmission(t, pool, fixUserA, "CODEFORCES", "a-wa-"+itoa(i), "a-x-"+itoa(i), "WRONG_ANSWER", day.Add(time.Duration(10+i)*time.Minute))
	}
	for i := 0; i < 2; i++ {
		fixSubmission(t, pool, fixUserB, "CODEFORCES", "b-ac-"+itoa(i), "b-"+itoa(i), "AC", day.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 2; i++ {
		fixSubmission(t, pool, fixUserB, "CODEFORCES", "b-wa-"+itoa(i), "b-x-"+itoa(i), "WRONG_ANSWER", day.Add(time.Duration(10+i)*time.Minute))
	}
	fixSubmission(t, pool, fixUserC, "CODEFORCES", "c-ac-1", "c-1", "AC", day)

	// One active team containing all three eligible members.
	if _, err := pool.Exec(ctx, `
		INSERT INTO team.teams (id, name, leader_id, status, created_at, updated_at)
		VALUES ($1, 'FixTeam', $2, 'ACTIVE', now(), now())`, fixTeam, fixUserA); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	for i, user := range []string{fixUserA, fixUserB, fixUserC} {
		role := "MEMBER"
		if i == 0 {
			role = "LEADER"
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO team.team_members (team_id, user_id, role, joined_at)
			VALUES ($1, $2, $3, now())`, fixTeam, user, role); err != nil {
			t.Fatalf("insert team member %s: %v", user, err)
		}
	}

	signals := fixSignalsService(t, pool)
	byID := fixSignalMap(t, signals)
	a, ok := byID[fixUserA]
	if !ok {
		t.Fatalf("no signals for user A")
	}
	// Team totals = sum of member career AC / lifetime WA (08 §1).
	if a.TeamAC != 11 {
		t.Errorf("TeamAC = %d, want 11 (8+2+1 career AC)", a.TeamAC)
	}
	if a.TeamWA != 10 {
		t.Errorf("TeamWA = %d, want 10 (8+2 WRONG_ANSWER rows)", a.TeamWA)
	}
	if a.MemberAC != 8 || a.MemberWA != 8 {
		t.Errorf("member A = AC %d / WA %d, want 8/8", a.MemberAC, a.MemberWA)
	}
	if a.MemberSubmit != 41 {
		t.Errorf("member A submits = %d, want 41 (11 CF + 30 LeetCode)", a.MemberSubmit)
	}

	sumAC := 0
	for _, user := range []string{fixUserA, fixUserB, fixUserC} {
		sumAC += byID[user].MemberAC
	}
	if sumAC != a.TeamAC {
		t.Errorf("sum(MemberAC) = %d, TeamAC = %d: numerator and denominator must be the same source", sumAC, a.TeamAC)
	}

	// 8/11 = 72.7% >= 70% (G#45); 8/10 = 80% >= 70% with TeamWA >= 10 (G#46).
	def, _ := achievement.DefinitionByKey("solo-carry-double-pit")
	if unlocked, progress := def.Evaluate(a); !unlocked {
		t.Errorf("solo-carry-double-pit unlocked = false (progress %d), want true", progress)
	}
	def, _ = achievement.DefinitionByKey("little-jail-bro")
	if unlocked, progress := def.Evaluate(a); !unlocked {
		t.Errorf("little-jail-bro unlocked = false (progress %d), want true", progress)
	}
	// C carries 1/11 = 9.09% < 10% of team AC and has a submit (G#47).
	def, _ = achievement.DefinitionByKey("ququ-chan")
	if unlocked, _ := def.Evaluate(byID[fixUserC]); !unlocked {
		t.Error("ququ-chan unlocked = false for the 1/11 member, want true")
	}
}

type fixClassSource struct {
	brief   app.ClassBrief
	members []string
}

func (s fixClassSource) ClassBrief(context.Context, string) (app.ClassBrief, bool, error) {
	return s.brief, true, nil
}

func (s fixClassSource) ListClassMembers(context.Context, string, string) ([]string, error) {
	return s.members, nil
}

// TestFixClassStatisticsElectiveMembers reproduces D6: GET class statistics joined
// org.memberships.admin_class_id unconditionally, so an ELECTIVE class returned zero
// members/summary while its 365-day series (elective_class_id) was non-empty. The
// member set must be chosen by class.type, exactly like the series and member table.
func TestFixClassStatisticsElectiveMembers(t *testing.T) {
	testutil.RequirePostgres(t, "class statistics elective membership")
	pool := fixNewDB(t)
	ctx := context.Background()
	now := goldenNow

	fixUser(t, pool, fixUserA, "fixa", "STUDENT", "ACTIVE")
	fixUser(t, pool, fixUserB, "fixb", "STUDENT", "ACTIVE")
	fixUser(t, pool, fixUserC, "fixc", "STUDENT", "ACTIVE")

	if _, err := pool.Exec(ctx, `
		INSERT INTO org.classes (id, type, name, status, created_at, updated_at) VALUES
		($1, 'ADMIN', 'FixAdmin', 'ACTIVE', now(), now()),
		($2, 'ELECTIVE', 'FixElective', 'ACTIVE', now(), now())`, fixAdmin, fixElec); err != nil {
		t.Fatalf("insert classes: %v", err)
	}
	// A: admin=fixAdmin + elective=fixElec. B: elective only. C: admin only.
	if _, err := pool.Exec(ctx, `
		INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id, updated_at) VALUES
		($1, $3, $4, now()), ($2, NULL, $4, now()), ($5, $3, NULL, now())`,
		fixUserA, fixUserB, fixAdmin, fixElec, fixUserC); err != nil {
		t.Fatalf("insert memberships: %v", err)
	}

	// Career AC: A=3, B=2, C=1. Weekly AC (2026-12-08): one distinct AC each.
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-1", now)
	fixSolved(t, pool, fixUserB, "CODEFORCES", "b-1", now)
	fixSolved(t, pool, fixUserC, "CODEFORCES", "c-1", now)
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-2", now)
	fixSolved(t, pool, fixUserA, "CODEFORCES", "a-3", now)
	fixSolved(t, pool, fixUserB, "CODEFORCES", "b-2", now)
	fixPlatformStats(t, pool, fixUserA, "CODEFORCES", 3, 1, 1)
	fixPlatformStats(t, pool, fixUserB, "CODEFORCES", 2, 1, 1)
	fixPlatformStats(t, pool, fixUserC, "CODEFORCES", 1, 1, 1)
	day := time.Date(2026, 12, 8, 9, 0, 0, 0, domain.Shanghai)
	fixSubmission(t, pool, fixUserA, "CODEFORCES", "a-ac", "a-1", "AC", day)
	fixSubmission(t, pool, fixUserB, "CODEFORCES", "b-ac", "b-1", "AC", day.Add(10*time.Minute))
	fixSubmission(t, pool, fixUserC, "CODEFORCES", "c-ac", "c-1", "AC", day.Add(20*time.Minute))
	// A stray trailing WA must not become AC.
	fixSubmission(t, pool, fixUserA, "CODEFORCES", "a-wa", "a-z", "WRONG_ANSWER", day.Add(30*time.Minute))

	store := repo.New(pool)

	elective := app.NewClassStatisticsService(
		fixClassSource{brief: app.ClassBrief{ID: fixElec, Name: "FixElective", Type: "ELECTIVE", Status: "ACTIVE"},
			members: []string{fixUserA, fixUserB}},
		store, store, store, fixedGoldenClock{})
	data, err := elective.Statistics(ctx, fixElec)
	if err != nil {
		t.Fatalf("elective Statistics: %v", err)
	}
	if data.Summary.Members != 2 || len(data.MemberRows) != 2 {
		t.Fatalf("elective members = %d/%d, want 2/2 (elective_class_id members)", data.Summary.Members, len(data.MemberRows))
	}
	if data.Summary.TotalAC != 5 {
		t.Errorf("elective total AC = %d, want 5 (3+2 career AC)", data.Summary.TotalAC)
	}
	if data.Summary.WeekAC != 2 {
		t.Errorf("elective week AC = %d, want 2 (distinct AC per member)", data.Summary.WeekAC)
	}
	gotMembers := map[string]bool{}
	for _, row := range data.MemberRows {
		gotMembers[row.UserID] = true
	}
	if !gotMembers[fixUserA] || !gotMembers[fixUserB] || gotMembers[fixUserC] {
		t.Errorf("elective member rows = %v, want exactly A and B", gotMembers)
	}
	// The 365-day series and the member summary must come from the same membership
	// source: the series has A+B activity (2 AC on 2026-12-08), never a contradiction.
	seriesAC := 0
	for _, point := range data.Daily {
		seriesAC += point.AC
	}
	if seriesAC != 2 {
		t.Errorf("elective series AC total = %d, want 2", seriesAC)
	}

	// ADMIN classes keep using admin_class_id (A + C).
	admin := app.NewClassStatisticsService(
		fixClassSource{brief: app.ClassBrief{ID: fixAdmin, Name: "FixAdmin", Type: "ADMIN", Status: "ACTIVE"},
			members: []string{fixUserA, fixUserC}},
		store, store, store, fixedGoldenClock{})
	adminData, err := admin.Statistics(ctx, fixAdmin)
	if err != nil {
		t.Fatalf("admin Statistics: %v", err)
	}
	if adminData.Summary.Members != 2 || adminData.Summary.TotalAC != 4 {
		t.Errorf("admin members/total = %d/%d, want 2/4", adminData.Summary.Members, adminData.Summary.TotalAC)
	}
}

// TestFixCareerActiveDays reproduces D9: CAREER returned active_days=0 even though
// the metric is "窗口内有提交的上海自然日数" (08 §1). It must count all history; the
// windowed periods keep their existing behaviour.
func TestFixCareerActiveDays(t *testing.T) {
	testutil.RequirePostgres(t, "statistics career active days")
	pool := fixNewDB(t)
	store := repo.New(pool)
	service := app.NewStatisticsService(store, fixedGoldenClock{})

	fixUser(t, pool, fixUserD, "fixd", "STUDENT", "ACTIVE")
	for i, day := range []time.Time{
		time.Date(2026, 11, 1, 10, 0, 0, 0, domain.Shanghai),
		time.Date(2026, 11, 2, 10, 0, 0, 0, domain.Shanghai),
		time.Date(2026, 12, 8, 10, 0, 0, 0, domain.Shanghai),
	} {
		fixSubmission(t, pool, fixUserD, "CODEFORCES", "d-"+itoa(i), "d-"+itoa(i), "AC", day)
	}
	principal := app.Principal{UserID: fixUserD, Role: "STUDENT"}

	career, err := service.Statistics(context.Background(), principal, fixUserD, "CAREER")
	if err != nil {
		t.Fatalf("career statistics: %v", err)
	}
	if career.ActiveDays != 3 {
		t.Errorf("CAREER active_days = %d, want 3 (11-01, 11-02, 12-08)", career.ActiveDays)
	}
	week, err := service.Statistics(context.Background(), principal, fixUserD, "WEEK")
	if err != nil {
		t.Fatalf("week statistics: %v", err)
	}
	if week.ActiveDays != 1 {
		t.Errorf("WEEK active_days = %d, want 1 (12-08 only)", week.ActiveDays)
	}
}

func itoa(value int) string {
	if value >= 0 && value < 10 {
		return string(rune('0' + value))
	}
	return "10"
}
