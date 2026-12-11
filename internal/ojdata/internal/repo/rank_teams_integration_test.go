//go:build integration

package repo_test

// Equivalence evidence for the class-statistics N+1 fix: the new batch query
// (RankTeams) must return, per team, exactly the rows (and order) of the existing
// per-team RankTeam query. Covered cases: score tie -> u.id tiebreak, WEEK vs
// CAREER period, teacher exclusion, empty team, unknown team.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
)

func TestIntegrationRankTeamsMatchesRankTeam(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.FixedZone("CST", 8*3600)) // Monday
	_, store, pool := newStack(t, now)
	ctx := context.Background()

	alice, bob, carol, dave := newUser(t, pool), newUser(t, pool), newUser(t, pool), newUser(t, pool)
	teacher := insertRtbTeacher(t, pool)
	team1 := insertRtbTeam(t, pool, "rtb-team-one", alice)
	team2 := insertRtbTeam(t, pool, "rtb-team-two", dave)
	emptyTeam := insertRtbTeam(t, pool, "rtb-team-empty", alice)
	for _, member := range []struct {
		team   string
		user   string
		leader bool
	}{{team1, alice, true}, {team1, bob, false}, {team1, carol, false}, {team1, teacher, false}, {team2, dave, true}} {
		insertRtbMember(t, pool, member.team, member.user, member.leader)
	}

	weekStart := time.Date(2026, 1, 5, 0, 0, 0, 0, time.FixedZone("CST", 8*3600)).UTC()
	// Career scores（视图 distinct AC 题数；历史 AC 也是 submission 事实）：
	// alice 2+2=4, bob 2+2=4（并列 -> u.id order）, carol 1, dave 3+2+LL 5=10。
	for i := 0; i < 2; i++ {
		insertRtbSolved(t, pool, alice, "rtb-a-"+itoa(i))
		insertRtbSolved(t, pool, bob, "rtb-b-"+itoa(i))
	}
	insertRtbSolved(t, pool, carol, "rtb-c-0")
	for i := 0; i < 3; i++ {
		insertRtbSolved(t, pool, dave, "rtb-d-"+itoa(i))
	}
	for i := 0; i < 10; i++ {
		insertRtbSolved(t, pool, teacher, "rtb-t-"+itoa(i))
	}
	insertRtbPlatformStats(t, pool, dave, "LEETCODE", 5)

	// This-week AC: alice 2, bob 2, carol 0, dave 2 (distinct platform+key).
	insertRtbSubmission(t, pool, alice, "rtb-wa-0", "rtb-w-key-0", now.Add(-2*time.Hour))
	insertRtbSubmission(t, pool, alice, "rtb-wa-1", "rtb-w-key-1", now.Add(-90*time.Minute))
	insertRtbSubmission(t, pool, bob, "rtb-wb-0", "rtb-w-key-2", now.Add(-3*time.Hour))
	insertRtbSubmission(t, pool, bob, "rtb-wb-1", "rtb-w-key-6", now.Add(-2*time.Hour))
	insertRtbSubmission(t, pool, dave, "rtb-wd-0", "rtb-w-key-3", now.Add(-40*time.Minute))
	insertRtbSubmission(t, pool, dave, "rtb-wd-1", "rtb-w-key-4", now.Add(-30*time.Minute))
	// carol has a non-AC submission in the window (last_submit_at only, no week AC).
	if _, err := pool.Exec(ctx, `INSERT INTO ojdata.submissions
        (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
        VALUES ($1, $2::uuid, 'CODEFORCES', 'rtb-wc-0', 'rtb-w-key-5', 'x', 'WRONG_ANSWER', 'Go', $3)`,
		uuid.New(), carol, now.Add(-4*time.Hour)); err != nil {
		t.Fatalf("insert carol submission: %v", err)
	}

	unknown := uuid.New().String()
	teamIDs := []string{team1, team2, emptyTeam, unknown}
	for _, period := range []string{"CAREER", "WEEK"} {
		single := make(map[string][]app.RankSourceRow, len(teamIDs))
		for _, teamID := range teamIDs {
			rows, err := store.RankTeam(ctx, teamID, period, weekStart, now)
			if err != nil {
				t.Fatalf("RankTeam(%s,%s): %v", teamID, period, err)
			}
			single[teamID] = rows
		}
		batch, err := store.RankTeams(ctx, teamIDs, period, weekStart, now)
		if err != nil {
			t.Fatalf("RankTeams(%s): %v", period, err)
		}
		if len(single[team1]) != 3 {
			t.Fatalf("%s team1 rows = %d, want 3 (teacher excluded)", period, len(single[team1]))
		}
		for _, teamID := range teamIDs {
			assertRtbRowsEqual(t, period+"/"+teamID, batch[teamID], single[teamID])
		}
		if rows := batch[emptyTeam]; len(rows) != 0 {
			t.Fatalf("%s empty team rows = %d, want 0", period, len(rows))
		}
		if rows := batch[unknown]; len(rows) != 0 {
			t.Fatalf("%s unknown team rows = %d, want 0", period, len(rows))
		}
	}

	// The tie between alice and bob must keep RankTeam's u.id ASC tiebreak.
	career, err := store.RankTeams(ctx, []string{team1}, "CAREER", weekStart, now)
	if err != nil {
		t.Fatalf("RankTeams career: %v", err)
	}
	rows := career[team1]
	if len(rows) != 3 || rows[0].Score != 4 || rows[1].Score != 4 || rows[2].Score != 1 {
		t.Fatalf("career scores = %+v, want 4,4,1", rows)
	}
	first, second := uuid.MustParse(rows[0].UserID), uuid.MustParse(rows[1].UserID)
	if first.String() == second.String() || uuidCompare(first, second) > 0 {
		t.Fatalf("tiebreak order = %s then %s, want ascending u.id", first, second)
	}
}

func insertRtbTeacher(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO iam.users
        (id, username, name, role, status, password_hash) VALUES ($1, $2, 'RTB Teacher', 'TEACHER', 'ACTIVE', 'x')`,
		id, "rtb_teacher_"+id.String()[:8]); err != nil {
		t.Fatalf("insert teacher: %v", err)
	}
	return id.String()
}

func insertRtbTeam(t *testing.T, pool *pgxpool.Pool, name, leaderID string) string {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO team.teams (id, name, leader_id, status)
        VALUES ($1, $2, $3::uuid, 'ACTIVE')`, id, name, leaderID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	return id.String()
}

func insertRtbMember(t *testing.T, pool *pgxpool.Pool, teamID, userID string, leader bool) {
	t.Helper()
	role := "MEMBER"
	if leader {
		role = "LEADER"
	}
	if _, err := pool.Exec(context.Background(), `INSERT INTO team.team_members (team_id, user_id, role)
        VALUES ($1::uuid, $2::uuid, $3)`, teamID, userID, role); err != nil {
		t.Fatalf("insert team member: %v", err)
	}
}

// insertRtbSolved writes one career AC fact as a submission row (historical date, outside
// the week window); 已解决题数 is derived by v_platform_totals / v_solved_problems.
func insertRtbSolved(t *testing.T, pool *pgxpool.Pool, userID, key string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.submissions
        (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
        VALUES ($1, $2::uuid, 'CODEFORCES', $3, $4, 'x', 'AC', 'Go', '2025-12-01T00:00:00Z')`,
		uuid.New(), userID, "rtb-solved-"+key, key); err != nil {
		t.Fatalf("insert career AC submission: %v", err)
	}
}

// insertRtbPlatformStats writes one LeetCode snapshot (the only platform without a
// submission stream); the view takes max() and clamps.
func insertRtbPlatformStats(t *testing.T, pool *pgxpool.Pool, userID, platform string, totalAC int) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.platform_snapshots
        (user_id, platform, observed_at, total_ac, ac_submits, total_submits)
        VALUES ($1::uuid, $2, '2025-12-01T00:00:00Z', $3, $3, $3)`,
		userID, platform, totalAC); err != nil {
		t.Fatalf("insert platform snapshot: %v", err)
	}
}

func insertRtbSubmission(t *testing.T, pool *pgxpool.Pool, userID, externalID, key string, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.submissions
        (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
        VALUES ($1, $2::uuid, 'CODEFORCES', $3, $4, 'x', 'AC', 'Go', $5)`,
		uuid.New(), userID, externalID, key, at.UTC()); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
}

func assertRtbRowsEqual(t *testing.T, label string, batch, single []app.RankSourceRow) {
	t.Helper()
	if len(batch) != len(single) {
		t.Fatalf("%s: batch rows = %d, single rows = %d", label, len(batch), len(single))
	}
	for i := range single {
		left, right := batch[i], single[i]
		if left.UserID != right.UserID || left.Username != right.Username || left.Name != right.Name ||
			left.Role != right.Role || left.Score != right.Score || left.WeekScore != right.WeekScore ||
			!sameRtbTime(left.LastSubmit, right.LastSubmit) ||
			!sameRtbString(left.ClassID, right.ClassID) || !sameRtbString(left.ClassName, right.ClassName) ||
			!sameRtbString(left.TeamID, right.TeamID) || !sameRtbString(left.TeamName, right.TeamName) {
			t.Fatalf("%s row %d differs: batch=%+v single=%+v", label, i, left, right)
		}
	}
}

func sameRtbTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

func sameRtbString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func uuidCompare(left, right uuid.UUID) int {
	for i := range left {
		if left[i] < right[i] {
			return -1
		}
		if left[i] > right[i] {
			return 1
		}
	}
	return 0
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
