package golden_test

// Fixed seed for W3b-07. Every row below is hand-specified so the expected JSON in
// testdata/ can be derived from the same numbers; see testdata/NOTES.md.
//
// The seed writes FACTS ONLY (《统计怎么算》, ADR-029): ojdata.submissions rows for the five
// platforms with a submission history, ojdata.platform_snapshots rows for the
// aggregate-only platform (LeetCode), and the OJI binding relation that decides
// platform.bound. There is no aggregate table left to seed.
//
// Shape of the fixture (all timestamps Asia/Shanghai unless a UTC instant is more
// natural):
//   Alice   student, class c1, team Alpha, rich 2026 history + LeetCode snapshot
//   Bob     student, class c1, team Alpha, ties Alice in CLASS-scope week ordering
//   Carol   zero-contribution leader of team Gamma
//   Dave    LeetCode-only career (aggregate ac_submits < total_ac -> view clamps)
//   Erin    assistant (eligible), class c2, team Beta, two AC today
//   Frank   teacher  -> excluded from rankings/signals/class stats
//   Gina    is_test  -> excluded
//   Hank    LEFT      -> excluded
//   Ivan    deleted   -> excluded
//   Judy    admin (eligible), class c2, team Gamma
//
// Career history rows of Bob/Judy/Frank/Gina/Hank/Ivan are dated 2025-06, before the
// 365-day class series (starts 2025-12-09) and outside every 2026 stats window, so
// they only move career aggregates — which is exactly what they are for.
//
// There are exactly 6 eligible users, which is intentionally below the achievement
// percentile minimum samples: min-n=11/21/101 behaviour is covered by
// internal/ojdata/app golden tests, this database is the deterministic metrics core.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func sh(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, shanghai)
}

type fixtureStmt struct {
	sql  string
	args []any
}

func batchExec(ctx context.Context, pool *pgxpool.Pool, stmts []fixtureStmt) error {
	batch := &pgx.Batch{}
	for _, stmt := range stmts {
		batch.Queue(stmt.sql, stmt.args...)
	}
	results := pool.SendBatch(ctx, batch)
	for range stmts {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return err
		}
	}
	return results.Close()
}

// seedFixture writes the full deterministic dataset in one batch per table.
func seedFixture(ctx context.Context, pool *pgxpool.Pool) error {
	sections := []func() ([]fixtureStmt, error){}
	sections = append(sections, seedUsers, seedOrg, seedTeams, seedPlatformAccounts, seedPluginAuthorizations,
		seedSubmissions, seedPlatformSnapshots, seedContests, seedCalendar, seedAchievementUnlocks)
	for _, section := range sections {
		stmts, err := section()
		if err != nil {
			return err
		}
		if err := batchExec(ctx, pool, stmts); err != nil {
			return fmt.Errorf("seed fixture: %w", err)
		}
	}
	return nil
}

func userStmt(id, username, name, role, status string, isTest bool, deletedAt *time.Time) fixtureStmt {
	return fixtureStmt{sql: `
		INSERT INTO iam.users (id, username, name, role, status, password_hash, is_test, deleted_at)
		VALUES ($1, $2, $3, $4, $5, 'x', $6, $7)`,
		args: []any{id, username, name, role, status, isTest, deletedAt}}
}

func seedUsers() ([]fixtureStmt, error) {
	deleted := sh(2026, 11, 1, 0, 0, 0)
	return []fixtureStmt{
		userStmt(userAlice, "alice", "爱丽丝", "STUDENT", "ACTIVE", false, nil),
		userStmt(userBob, "bob", "鲍勃", "STUDENT", "ACTIVE", false, nil),
		userStmt(userCarol, "carol", "卡罗尔", "STUDENT", "ACTIVE", false, nil),
		userStmt(userDave, "dave", "戴夫", "STUDENT", "ACTIVE", false, nil),
		userStmt(userErin, "erin", "艾琳", "ASSISTANT", "ACTIVE", false, nil),
		userStmt(userFrank, "frank", "弗兰克", "TEACHER", "ACTIVE", false, nil),
		userStmt(userGina, "gina", "吉娜", "STUDENT", "ACTIVE", true, nil),
		userStmt(userHank, "hank", "汉克", "STUDENT", "LEFT", false, nil),
		userStmt(userIvan, "ivan", "伊万", "STUDENT", "ACTIVE", false, &deleted),
		userStmt(userJudy, "judy", "朱迪", "ADMIN", "ACTIVE", false, nil),
	}, nil
}

func seedOrg() ([]fixtureStmt, error) {
	now := fixedNow
	return []fixtureStmt{
		{sql: `INSERT INTO org.classes (id, type, name, status, created_at, updated_at)
			VALUES ($1, 'ADMIN', '软件工程2401', 'ACTIVE', $2, $2)`, args: []any{classC1, now}},
		{sql: `INSERT INTO org.classes (id, type, name, status, created_at, updated_at)
			VALUES ($1, 'ADMIN', '计算机2402', 'ACTIVE', $2, $2)`, args: []any{classC2, now}},
		{sql: `INSERT INTO org.memberships (user_id, admin_class_id, updated_at) VALUES
			($1, $7, $11), ($2, $7, $11), ($6, $7, $11), ($8, $7, $11), ($9, $7, $11), ($10, $7, $11),
			($3, $12, $11), ($4, $12, $11), ($5, $12, $11), ($13, $12, $11)`,
			args: []any{userAlice, userBob, userCarol, userDave, userErin, userFrank, classC1,
				userGina, userHank, userIvan, now, classC2, userJudy}},
	}, nil
}

func seedTeams() ([]fixtureStmt, error) {
	now := fixedNow
	return []fixtureStmt{
		{sql: `INSERT INTO team.teams (id, name, leader_id, status, created_at, updated_at)
			VALUES ($1, 'Alpha', $2, 'ACTIVE', $3, $3)`, args: []any{teamAlpha, userAlice, now}},
		{sql: `INSERT INTO team.teams (id, name, leader_id, status, created_at, updated_at)
			VALUES ($1, 'Beta', $2, 'ACTIVE', $3, $3)`, args: []any{teamBeta, userDave, now}},
		{sql: `INSERT INTO team.teams (id, name, leader_id, status, created_at, updated_at)
			VALUES ($1, 'Gamma', $2, 'ACTIVE', $3, $3)`, args: []any{teamGamma, userCarol, now}},
		{sql: `INSERT INTO team.team_members (team_id, user_id, role, joined_at) VALUES
			($1, $2, 'LEADER', $4), ($1, $3, 'MEMBER', $4)`,
			args: []any{teamAlpha, userAlice, userBob, now}},
		{sql: `INSERT INTO team.team_members (team_id, user_id, role, joined_at) VALUES
			($1, $2, 'LEADER', $4), ($1, $3, 'MEMBER', $4)`,
			args: []any{teamBeta, userDave, userErin, now}},
		{sql: `INSERT INTO team.team_members (team_id, user_id, role, joined_at) VALUES
			($1, $2, 'LEADER', $4), ($1, $3, 'MEMBER', $4)`,
			args: []any{teamGamma, userCarol, userJudy, now}},
	}, nil
}

// accountStmt writes one OJI binding. platform.bound is decided by this relation
// (never by "a totals row exists"), so the fixture has to state it explicitly.
func accountStmt(id, userID, platform, username string) fixtureStmt {
	return fixtureStmt{sql: `INSERT INTO oj.platform_accounts (id, user_id, platform, username, bound_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5, $5)`,
		args: []any{id, userID, platform, username, sh(2026, 10, 1, 9, 0, 0)}}
}

func seedPlatformAccounts() ([]fixtureStmt, error) {
	// Alice has platform_accounts rows for CF/AT/NC/LEETCODE. CF/NC/LEETCODE are
	// SERVER-channel bindings; the ATCODER account row is a historical legacy row and
	// does not bind by itself (plugin channel binds through a live authorization, seeded
	// below). Luogu and QOJ stay unbound (three values must be null, not 0).
	// Dave is LeetCode-only, so his single binding is the aggregate platform.
	return []fixtureStmt{
		accountStmt("0192f0c4-7a3b-7c4d-8e9f-000000000a01", userAlice, "CODEFORCES", "alice-cf"),
		accountStmt("0192f0c4-7a3b-7c4d-8e9f-000000000a02", userAlice, "ATCODER", "alice-at"),
		// 牛客的规范值是数字用户 ID（《用户与登录》）；夹具直接写库也必须与 API 归一后的值一致。
		accountStmt("0192f0c4-7a3b-7c4d-8e9f-000000000a03", userAlice, "NOWCODER", "1001"),
		accountStmt("0192f0c4-7a3b-7c4d-8e9f-000000000a04", userAlice, "LEETCODE", "alice-lc"),
		accountStmt("0192f0c4-7a3b-7c4d-8e9f-000000000a05", userDave, "LEETCODE", "dave-lc"),
	}, nil
}

// seedPluginAuthorizations gives Alice a live ATCODER plugin binding: ACTIVE,
// scope oj.sync, unrevoked and expiring after the frozen test clock. It is what makes
// ATCODER bound under the rule "plugin channel = live authorization"; the historical
// platform_accounts row stays in place as the legacy compatibility sample.
func seedPluginAuthorizations() ([]fixtureStmt, error) {
	return []fixtureStmt{{
		sql: `INSERT INTO oj.plugin_authorizations
			(id, user_id, platform, status, scope, expires_at, revoked_at, created_at)
			VALUES ($1, $2, 'ATCODER', 'ACTIVE', 'oj.sync', $3, NULL, $4)`,
		args: []any{"0192f0c4-7a3b-7c4d-8e9f-000000000b01", userAlice,
			fixedNow.Add(24 * time.Hour), sh(2026, 10, 1, 9, 0, 0)},
	}}, nil
}

type submissionRow struct {
	user, platform, externalID, key, verdict string
	at                                       time.Time
	contestID                                string
}

func submissionStmt(row submissionRow) fixtureStmt {
	return fixtureStmt{sql: `INSERT INTO ojdata.submissions
		(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at, contest_id)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $4, $5, $6, $7)`,
		args: []any{row.user, row.platform, row.externalID, row.key, row.verdict, row.at, row.contestID}}
}

func seedSubmissions() ([]fixtureStmt, error) {
	rows := []submissionRow{
		// Alice — timezone boundaries: Sunday 23:59:59, Monday 00:00:00, Monday 23:59:59,
		// Tuesday 00:00:00 (today start) and today 11:xx.
		{userAlice, "CODEFORCES", "a01", "cf-p1", "AC", sh(2026, 12, 6, 23, 59, 59), ""},
		{userAlice, "CODEFORCES", "a02", "cf-p2", "AC", sh(2026, 12, 7, 0, 0, 0), ""},
		{userAlice, "CODEFORCES", "a03", "cf-p3", "AC", sh(2026, 12, 7, 23, 59, 59), ""},
		{userAlice, "CODEFORCES", "a04", "cf-p4", "AC", sh(2026, 12, 8, 0, 0, 0), ""},
		{userAlice, "CODEFORCES", "a05", "cf-p5", "AC", sh(2026, 12, 8, 11, 30, 0), ""},
		{userAlice, "CODEFORCES", "a06", "cf-p2", "WRONG_ANSWER", sh(2026, 12, 8, 11, 0, 0), ""},
		{userAlice, "CODEFORCES", "a07", "cf-p6", "WRONG_ANSWER", sh(2026, 12, 8, 11, 45, 0), ""},
		{userAlice, "CODEFORCES", "a08", "cf-1845-A", "AC", sh(2026, 11, 20, 20, 10, 0), "1845"},
		{userAlice, "CODEFORCES", "a09", "cf-1845-B", "AC", sh(2026, 11, 20, 20, 40, 0), "1845"},
		{userAlice, "CODEFORCES", "a10", "cf-1845-C", "WRONG_ANSWER", sh(2026, 11, 20, 21, 0, 0), "1845"},
		{userAlice, "ATCODER", "a11", "at-p1", "AC", sh(2026, 11, 1, 10, 0, 0), ""},
		{userAlice, "NOWCODER", "a12", "nc-p1", "AC", sh(2026, 11, 2, 10, 0, 0), ""},
		// Bob — one AC today + two contest submissions.
		{userBob, "CODEFORCES", "b01", "b-p-01", "AC", sh(2026, 12, 8, 10, 0, 0), ""},
		{userBob, "CODEFORCES", "b02", "cf-1845-A", "AC", sh(2026, 11, 20, 20, 20, 0), "1845"},
		{userBob, "CODEFORCES", "b03", "cf-1845-C", "WRONG_ANSWER", sh(2026, 11, 20, 20, 50, 0), "1845"},
		// Erin — assistant, two AC today (the only class-c2/team-Beta activity).
		{userErin, "CODEFORCES", "e01", "e-p-01", "AC", sh(2026, 12, 8, 9, 0, 0), ""},
		{userErin, "CODEFORCES", "e02", "e-p-02", "AC", sh(2026, 12, 8, 9, 30, 0), ""},
	}
	rows = append(rows, careerOnlyRows(userBob, "b-p", 18, sh(2025, 6, 1, 10, 0, 0))...)
	rows = append(rows, careerOnlyRows(userJudy, "j-p", 5, sh(2025, 6, 15, 9, 55, 0))...)
	// Ineligible users still own real facts; the eligibility filter must hide them.
	// If Frank leaked into class c1 the career total would become 140 instead of 40.
	rows = append(rows, careerOnlyRows(userFrank, "f-p", 100, sh(2025, 6, 20, 10, 0, 0))...)
	rows = append(rows, careerOnlyRows(userGina, "g-p", 50, sh(2025, 6, 21, 10, 0, 0))...)
	rows = append(rows, careerOnlyRows(userHank, "h-p", 30, sh(2025, 6, 22, 10, 0, 0))...)
	rows = append(rows, careerOnlyRows(userIvan, "i-p", 10, sh(2025, 6, 23, 10, 0, 0))...)
	stmts := make([]fixtureStmt, 0, len(rows))
	for _, row := range rows {
		stmts = append(stmts, submissionStmt(row))
	}
	return stmts, nil
}

// careerOnlyRows expands N AC submissions that only exist for the career aggregate.
//
// They are dated 2025-06 (before the 365-day class series and outside every 2026
// window) so the windowed numbers and the class daily series stay hand-derivable.
// Under the fact-only model a user's career solved count is the number of distinct
// AC problem keys in their submissions, so career history has to be rows.
func careerOnlyRows(userID, prefix string, count int, at time.Time) []submissionRow {
	rows := make([]submissionRow, 0, count)
	for i := 1; i <= count; i++ {
		key := fmt.Sprintf("%s-%02d", prefix, i)
		rows = append(rows, submissionRow{
			user: userID, platform: "CODEFORCES",
			externalID: "h-" + key, key: key,
			verdict: "AC", at: at.Add(time.Duration(i) * time.Minute),
		})
	}
	return rows
}

// snapshotStmt appends one aggregate observation. Rows are never updated: the view
// takes max() per (user, platform), so a stale or zero observation cannot regress.
func snapshotStmt(user, platform string, observedAt time.Time, totalAC, acSubmits, totalSubmits int, source string) fixtureStmt {
	return fixtureStmt{sql: `INSERT INTO ojdata.platform_snapshots
		(user_id, platform, observed_at, total_ac, ac_submits, total_submits, recent_logs_source)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		args: []any{user, platform, observedAt, totalAC, acSubmits, totalSubmits, source}}
}

// seedPlatformSnapshots seeds the only aggregate-only facts in the fixture.
//
// Alice: acTotal=12 / acSubmissions=12 / totalSubmissions=30 -> the view clamps to
// 12 / 12 / 30 (career). Her older observation (48h before the frozen clock) is the
// 24h delta baseline: 10 -> 12 AC. Dave: total_ac=5 > ac_submits=3, so the view must
// clamp ac_submits up to solved (5/5/8) — an inconsistent upstream payload must never
// produce "solved > submits". Dave keeps a single observation, so his delta stays null.
func seedPlatformSnapshots() ([]fixtureStmt, error) {
	return []fixtureStmt{
		snapshotStmt(userAlice, "LEETCODE", fixedNow.Add(-48*time.Hour), 10, 10, 20, "RECENT_30"),
		snapshotStmt(userAlice, "LEETCODE", fixedNow, 12, 12, 30, "RECENT_30"),
		snapshotStmt(userDave, "LEETCODE", fixedNow, 5, 3, 8, "RECENT_30"),
	}, nil
}

func seedContests() ([]fixtureStmt, error) {
	now := fixedNow
	return []fixtureStmt{
		{sql: `INSERT INTO ojdata.contests
			(id, platform, external_contest_id, name, url, start_at, end_at, total_count, created_at, updated_at)
			VALUES ($1, 'CODEFORCES', '1845', 'Codeforces Round 1845 (Div. 2)',
			'https://codeforces.com/contest/1845', $2, $3, 6, $4, $4)`,
			args: []any{contestCF, sh(2026, 12, 1, 20, 0, 0), sh(2026, 12, 1, 22, 15, 0), now}},
		{sql: `INSERT INTO ojdata.contests
			(id, platform, external_contest_id, name, url, start_at, end_at, total_count, created_at, updated_at)
			VALUES ($1, 'ATCODER', 'abc400', 'AtCoder Beginner Contest 400',
			'https://atcoder.jp/contests/abc400', $2, $3, 8, $4, $4)`,
			args: []any{contestAT, sh(2026, 12, 10, 20, 0, 0), sh(2026, 12, 10, 22, 0, 0), now}},
		{sql: `INSERT INTO ojdata.contests
			(id, platform, external_contest_id, name, url, start_at, end_at, total_count, created_at, updated_at)
			VALUES ($1, 'NOWCODER', 'nc-1', '牛客练习赛 1',
			'https://ac.nowcoder.com/acm/contest/1', $2, $3, 5, $4, $4)`,
			args: []any{contestNC, sh(2026, 12, 8, 10, 0, 0), sh(2026, 12, 8, 14, 0, 0), now}},
		{sql: `INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
			VALUES ($1, $2, 120, 2, 6), ($1, $3, 200, 1, 6)`,
			args: []any{contestCF, userAlice, userBob}},
	}, nil
}

func seedCalendar() ([]fixtureStmt, error) {
	lastSeen := sh(2026, 12, 7, 12, 0, 0)
	firstSeen := sh(2026, 12, 1, 0, 0, 0)
	entry := func(id, platform, externalID, title, url string, start time.Time, duration int, end time.Time, rule, kind, source string) fixtureStmt {
		return fixtureStmt{sql: `INSERT INTO ojdata.contest_calendar
			(id, platform, external_contest_id, title, url, start_at, duration_seconds, end_at,
			 rule_type, kind, source, first_seen_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			args: []any{id, platform, externalID, title, url, start, duration, end, rule, kind, source, firstSeen, lastSeen}}
	}
	return []fixtureStmt{
		entry("0192f0c4-7a3b-7c4d-8e9f-0000000000f1", "CODEFORCES", "cal-1",
			"Codeforces Round 1000 (Div. 2)", "https://codeforces.com/contest/1000",
			sh(2026, 12, 1, 20, 0, 0), 8100, sh(2026, 12, 1, 22, 15, 0), "CF", "contest", "api"),
		// end_at == now: the closed-interval rule keeps this RUNNING (《数据从哪里来》).
		entry("0192f0c4-7a3b-7c4d-8e9f-0000000000f2", "ATCODER", "abc400",
			"AtCoder Beginner Contest 400", "https://atcoder.jp/contests/abc400",
			sh(2026, 12, 8, 10, 0, 0), 7200, fixedNow, "abc", "contest", "html"),
		entry("0192f0c4-7a3b-7c4d-8e9f-0000000000f3", "LEETCODE", "lc-cal-1",
			"力扣周赛 400", "https://leetcode.cn/contest/weekly-contest-400",
			sh(2026, 12, 8, 9, 0, 0), 10800, fixedNow, "Weekly", "contest", "graphql"),
		entry("0192f0c4-7a3b-7c4d-8e9f-0000000000f4", "CODEFORCES", "cal-2",
			"Codeforces Round 1001 (Div. 1)", "https://codeforces.com/contest/1001",
			sh(2026, 12, 9, 20, 0, 0), 7200, sh(2026, 12, 9, 22, 0, 0), "CF", "contest", "api"),
	}, nil
}

func seedAchievementUnlocks() ([]fixtureStmt, error) {
	// ten-ac 故意写成低于阈值 10 的 5：它是「已解锁项只认库值」的判别样本——
	// 现算进度封顶后是 10，接口必须给 5（若回退到现算就会变 10）。
	unlocked := sh(2026, 12, 7, 12, 0, 0)
	rows := []struct {
		key      string
		progress int
	}{
		{"first-ac", 1}, {"ten-ac", 5}, {"oj-wanderer", 3},
		{"first-try-soul", 1}, {"night-limited-skin", 1}, {"amnesia", 11},
	}
	stmts := make([]fixtureStmt, 0, len(rows))
	for _, row := range rows {
		stmts = append(stmts, fixtureStmt{
			sql: `INSERT INTO ojdata.achievement_unlocks
				(user_id, achievement_key, rule_version, unlocked_at, progress, source, computed_at)
				VALUES ($1, $2, 1, $3, $4, 'ALGO', $5)`,
			args: []any{userAlice, row.key, unlocked, row.progress, fixedNow},
		})
	}
	return stmts, nil
}
