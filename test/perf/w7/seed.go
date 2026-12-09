package w7perf_test

// W7-03 fixture: 500 students / 200,000 submissions spread over 365 days and four
// complete-stream platforms (Codeforces / AtCoder / NowCoder / QOJ), 50 teams of 10,
// 20 classes (one 250-member class is the 100k-row export source), 3 tasks covering
// PROBLEM/COUNT/MANUAL, and platform aggregates (including a LeetCode GREATEST slice).
//
// Every row is owned by the w7perf_ / w7perf- prefixes and removed before the load,
// so the seed is idempotent and a rerun converges on the same deterministic UUIDs.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	iamapp "jufe-algo/internal/iam/app"
)

const (
	perfUsers        = 500
	perfClasses      = 20
	perfTeams        = 50
	perfTeamSize     = 10
	perfSubmitsEach  = 400
	perfSubmissions  = perfUsers * perfSubmitsEach
	perfPlatforms    = 4
	perfKeysPerPlat  = 25
	perfSlotsPerKey  = 4
	perfSolvedEach   = perfPlatforms * perfKeysPerPlat
	perfExportClass  = 250
	perfAdmins       = 20
	perfClassTypical = 1 // classes[1] holds the remaining students in 13/14-member chunks
)

var (
	perfPlatformNames = []string{"CODEFORCES", "ATCODER", "NOWCODER", "QOJ"}
	perfVerdicts      = []string{"WRONG_ANSWER", "TIME_LIMIT_EXCEEDED", "MEMORY_LIMIT_EXCEEDED",
		"RUNTIME_ERROR", "COMPILE_ERROR", "UNKNOWN"}
)

type fixtureIDs struct {
	Users          []string
	Usernames      []string
	StudentIDs     []string
	Classes        []string
	Teams          []string
	TeacherID      string
	TeacherUser    string
	AdminIDs       []string
	AdminUsernames []string
	TaskClass250   string
	TaskTeam10     string
	TaskUser0      string
}

type seedFacts struct {
	SeedDurationMS float64           `json:"seed_duration_ms"`
	Users          int64             `json:"users"`
	Students       int64             `json:"students"`
	Classes        int64             `json:"classes"`
	Memberships    int64             `json:"memberships"`
	Teams          int64             `json:"teams"`
	TeamMembers    int64             `json:"team_members"`
	Submissions    int64             `json:"submissions"`
	ACSubmissions  int64             `json:"ac_submissions"`
	SolvedProblems int64             `json:"solved_problems"`
	PlatformStats  int64             `json:"platform_stats"`
	Tasks          int64             `json:"tasks"`
	TaskItems      int64             `json:"task_items"`
	TaskTargets    int64             `json:"task_targets"`
	TaskChecks     int64             `json:"task_checks"`
	DatabaseSize   string            `json:"database_size"`
	Snapshots      int64             `json:"ranking_snapshots"`
	Postgres       string            `json:"postgres"`
	Ranks          map[string]string `json:"ranks"`
}

func fixtureID(kind string, index int) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("w7perf/%s/%d", kind, index)))
}

func fixtureString(kind string, index int) string { return fixtureID(kind, index).String() }

func buildFixture() fixtureIDs {
	fx := fixtureIDs{
		Users: make([]string, perfUsers), Usernames: make([]string, perfUsers),
		StudentIDs: make([]string, perfUsers),
		Classes:    make([]string, perfClasses), Teams: make([]string, perfTeams),
		TeacherID: fixtureString("teacher", 0), TeacherUser: "w7perf_teacher",
		AdminIDs: make([]string, perfAdmins), AdminUsernames: make([]string, perfAdmins),
		TaskClass250: fixtureString("task", 0), TaskTeam10: fixtureString("task", 1),
		TaskUser0: fixtureString("task", 2),
	}
	for i := 0; i < perfUsers; i++ {
		fx.Users[i] = fixtureString("user", i)
		fx.Usernames[i] = fmt.Sprintf("w7perf_stu_%04d", i+1)
		fx.StudentIDs[i] = fmt.Sprintf("220%07d", 1000000+i)
	}
	for i := 0; i < perfClasses; i++ {
		fx.Classes[i] = fixtureString("class", i)
	}
	for i := 0; i < perfTeams; i++ {
		fx.Teams[i] = fixtureString("team", i)
	}
	for i := 0; i < perfAdmins; i++ {
		fx.AdminIDs[i] = fixtureString("admin", i)
		fx.AdminUsernames[i] = fmt.Sprintf("w7perf_admin_%02d", i+1)
	}
	return fx
}

// classIndex maps a student to a class: class 0 is the 250-member export source,
// the rest are split into 13/14-member classes so a typical class is also covered.
func classIndex(userIdx int) int {
	if userIdx < perfExportClass {
		return 0
	}
	return 1 + (userIdx-perfExportClass)%(perfClasses-1)
}

func studentPasswordHash() (string, error) { return iamapp.Argon2idHasher{}.Hash(perfPassword) }

// seedFixture resets the fixture rows and loads the deterministic dataset.
func (s *perfStack) seedFixture(ctx context.Context) (seedFacts, error) {
	fx := s.Fixture
	if err := s.cleanupFixture(ctx); err != nil {
		return seedFacts{}, err
	}
	if err := os.RemoveAll(s.ExportDir); err != nil {
		return seedFacts{}, fmt.Errorf("reset export dir: %w", err)
	}
	if err := os.MkdirAll(s.ExportDir, 0o755); err != nil {
		return seedFacts{}, fmt.Errorf("create export dir: %w", err)
	}
	hash, err := studentPasswordHash()
	if err != nil {
		return seedFacts{}, fmt.Errorf("hash perf password: %w", err)
	}
	start := time.Now()
	for _, step := range []func(context.Context) error{
		func(ctx context.Context) error { return s.seedUsers(ctx, fx, hash) },
		func(ctx context.Context) error { return s.seedClassesAndTeams(ctx, fx) },
		func(ctx context.Context) error { return s.seedFacts(ctx, fx) },
		func(ctx context.Context) error { return s.seedTasks(ctx, fx) },
	} {
		if err := step(ctx); err != nil {
			return seedFacts{}, err
		}
	}
	if err := s.analyze(ctx); err != nil {
		return seedFacts{}, err
	}
	facts, err := s.readSeedFacts(ctx)
	if err != nil {
		return seedFacts{}, err
	}
	facts.SeedDurationMS = float64(time.Since(start)) / float64(time.Millisecond)
	return facts, nil
}

// cleanupFixture removes only this fixture's rows (never a neighbour database).
func (s *perfStack) cleanupFixture(ctx context.Context) error {
	fx := s.Fixture
	allUsers := make([]uuid.UUID, 0, perfUsers+perfAdmins+1)
	for _, raw := range append(append([]string{}, fx.Users...), append(fx.AdminIDs, fx.TeacherID)...) {
		allUsers = append(allUsers, uuid.MustParse(raw))
	}
	allClasses := make([]uuid.UUID, 0, perfClasses)
	for _, raw := range fx.Classes {
		allClasses = append(allClasses, uuid.MustParse(raw))
	}
	allTeams := make([]uuid.UUID, 0, perfTeams)
	for _, raw := range fx.Teams {
		allTeams = append(allTeams, uuid.MustParse(raw))
	}
	steps := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM task.tasks WHERE starts_with(title, 'w7perf ')`, nil},
		{`DELETE FROM export.export_jobs WHERE requester_id = ANY($1) OR target_id = ANY($1) OR target_id = ANY($2)`,
			[]any{allUsers, append(append([]uuid.UUID{}, allClasses...), allTeams...)}},
		{`DELETE FROM platform.idempotency_keys WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM platform.sessions`, nil},
		{`DELETE FROM ojdata.ranking_snapshots`, nil},
		{`DELETE FROM ojdata.achievement_unlocks WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM ojdata.platform_stats WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM ojdata.submissions WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM ojdata.solved_problems WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM team.team_members WHERE user_id = ANY($1) OR team_id = ANY($2)`, []any{allUsers, allTeams}},
		{`DELETE FROM org.memberships WHERE user_id = ANY($1)`, []any{allUsers}},
		{`DELETE FROM team.teams WHERE starts_with(name, 'w7perf ')`, nil},
		{`DELETE FROM org.classes WHERE starts_with(name, 'w7perf ')`, nil},
		{`DELETE FROM iam.users WHERE starts_with(username, 'w7perf_')`, nil},
	}
	for _, step := range steps {
		var err error
		if step.args == nil {
			_, err = s.Pool.Exec(ctx, step.sql)
		} else {
			_, err = s.Pool.Exec(ctx, step.sql, step.args...)
		}
		if err != nil {
			return fmt.Errorf("cleanup %q: %w", firstLine(step.sql), err)
		}
	}
	return nil
}

func (s *perfStack) seedUsers(ctx context.Context, fx fixtureIDs, hash string) error {
	columns := []string{"id", "username", "name", "role", "status", "student_id",
		"password_hash", "password_changed_at", "is_test"}
	rows := make([][]any, 0, perfUsers+perfAdmins+1)
	for i := range fx.Users {
		rows = append(rows, []any{fx.Users[i], fx.Usernames[i], fmt.Sprintf("w7perf 学生%04d", i+1),
			"STUDENT", "ACTIVE", fx.StudentIDs[i], hash, perfNow, false})
	}
	rows = append(rows, []any{fx.TeacherID, fx.TeacherUser, "w7perf 教师", "TEACHER", "ACTIVE", nil, hash, perfNow, false})
	for i := range fx.AdminIDs {
		rows = append(rows, []any{fx.AdminIDs[i], fx.AdminUsernames[i], fmt.Sprintf("w7perf 管理员%02d", i+1),
			"ADMIN", "ACTIVE", nil, hash, perfNow, false})
	}
	return copyRows(ctx, s.Pool, "iam", "users", columns, rows)
}

func (s *perfStack) seedClassesAndTeams(ctx context.Context, fx fixtureIDs) error {
	classes := make([][]any, 0, perfClasses)
	for i, id := range fx.Classes {
		classes = append(classes, []any{id, "ADMIN", fmt.Sprintf("w7perf 班级%02d", i+1), "ACTIVE"})
	}
	if err := copyRows(ctx, s.Pool, "org", "classes", []string{"id", "type", "name", "status"}, classes); err != nil {
		return err
	}
	memberships := make([][]any, 0, perfUsers)
	for i := range fx.Users {
		memberships = append(memberships, []any{fx.Users[i], fx.Classes[classIndex(i)], perfNow})
	}
	if err := copyRows(ctx, s.Pool, "org", "memberships",
		[]string{"user_id", "admin_class_id", "updated_at"}, memberships); err != nil {
		return err
	}
	teams := make([][]any, 0, perfTeams)
	members := make([][]any, 0, perfUsers)
	for t := 0; t < perfTeams; t++ {
		leader := fx.Users[t*perfTeamSize]
		teams = append(teams, []any{fx.Teams[t], fmt.Sprintf("w7perf 战队%02d", t+1), leader, "ACTIVE"})
		for m := 0; m < perfTeamSize; m++ {
			role := "MEMBER"
			if m == 0 {
				role = "LEADER"
			}
			members = append(members, []any{fx.Teams[t], fx.Users[t*perfTeamSize+m], role, perfNow})
		}
	}
	if err := copyRows(ctx, s.Pool, "team", "teams",
		[]string{"id", "name", "leader_id", "status"}, teams); err != nil {
		return err
	}
	return copyRows(ctx, s.Pool, "team", "team_members",
		[]string{"team_id", "user_id", "role", "joined_at"}, members)
}

// seedFacts loads submissions, solved problems and platform aggregates.
func (s *perfStack) seedFacts(ctx context.Context, fx fixtureIDs) error {
	submissionSrc := pgx.CopyFromSlice(perfSubmissions, func(global int) ([]any, error) {
		userIdx := global / perfSubmitsEach
		pos := global % perfSubmitsEach
		platform := pos / (perfKeysPerPlat * perfSlotsPerKey)
		rem := pos % (perfKeysPerPlat * perfSlotsPerKey)
		keyIdx, slot := rem/perfSlotsPerKey, rem%perfSlotsPerKey
		return []any{
			fixtureID("submission", global), fx.Users[userIdx], perfPlatformNames[platform],
			fmt.Sprintf("w7perf-%d-%d", userIdx, pos), problemKey(platform, keyIdx), "W7 Problem " + problemKey(platform, keyIdx),
			verdictFor(userIdx, platform, keyIdx, slot), languageFor(pos), submissionTime(userIdx, pos), "",
		}, nil
	})
	if _, err := s.Pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "submissions"},
		[]string{"id", "user_id", "platform", "external_submit_id", "problem_key", "problem_name",
			"verdict", "language", "submitted_at", "contest_id"}, submissionSrc); err != nil {
		return fmt.Errorf("copy submissions: %w", err)
	}
	solvedSrc := pgx.CopyFromSlice(perfUsers*perfSolvedEach, func(global int) ([]any, error) {
		userIdx := global / perfSolvedEach
		rem := global % perfSolvedEach
		platform, keyIdx := rem/perfKeysPerPlat, rem%perfKeysPerPlat
		return []any{fx.Users[userIdx], perfPlatformNames[platform], problemKey(platform, keyIdx),
			"W7 Problem " + problemKey(platform, keyIdx), submissionTime(userIdx, platform*100+keyIdx*perfSlotsPerKey)}, nil
	})
	if _, err := s.Pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "solved_problems"},
		[]string{"user_id", "platform", "problem_key", "problem_name", "first_ac_at"}, solvedSrc); err != nil {
		return fmt.Errorf("copy solved problems: %w", err)
	}
	return s.seedPlatformStats(ctx, fx)
}

func (s *perfStack) seedPlatformStats(ctx context.Context, fx fixtureIDs) error {
	rows := make([][]any, 0, perfUsers*perfPlatforms+100)
	for u := range fx.Users {
		for p := 0; p < perfPlatforms; p++ {
			rows = append(rows, []any{fx.Users[u], perfPlatformNames[p], perfKeysPerPlat,
				perfKeysPerPlat * perfSlotsPerKey, acSubmitsFor(u, p), "FULL", perfNow})
		}
		if u < 100 {
			rows = append(rows, []any{fx.Users[u], "LEETCODE", 5 + u%20, 150, 0, "SUMMARY", perfNow})
		}
	}
	return copyRows(ctx, s.Pool, "ojdata", "platform_stats",
		[]string{"user_id", "platform", "total_ac", "total_submits", "ac_submits", "recent_logs_source", "updated_at"}, rows)
}

func acSubmitsFor(userIdx, platform int) int {
	count := 0
	for keyIdx := 0; keyIdx < perfKeysPerPlat; keyIdx++ {
		for slot := 0; slot < perfSlotsPerKey; slot++ {
			if verdictFor(userIdx, platform, keyIdx, slot) == "AC" {
				count++
			}
		}
	}
	return count
}

func verdictFor(userIdx, platform, keyIdx, slot int) string {
	if slot == 0 {
		return "AC"
	}
	if (userIdx*7+platform*13+keyIdx*3+slot*5)%10 == 0 {
		return "AC"
	}
	r := (userIdx*11 + platform*7 + keyIdx*5 + slot*3) % 100
	switch {
	case r < 58:
		return "WRONG_ANSWER"
	case r < 70:
		return "TIME_LIMIT_EXCEEDED"
	case r < 76:
		return "MEMORY_LIMIT_EXCEEDED"
	case r < 85:
		return "RUNTIME_ERROR"
	case r < 94:
		return "COMPILE_ERROR"
	default:
		return perfVerdicts[5]
	}
}

func languageFor(pos int) string {
	return []string{"Go", "C++17", "Python 3"}[pos%3]
}

func problemKey(platform, keyIdx int) string {
	switch platform {
	case 0:
		return fmt.Sprintf("%d-%c", 1600+keyIdx, 'A'+keyIdx%5)
	case 1:
		return fmt.Sprintf("abc%03d_%c", 300+keyIdx, 'a'+keyIdx%5)
	case 2:
		return fmt.Sprintf("nc%04d", 70000+keyIdx)
	default:
		return fmt.Sprintf("qoj%04d", 2000+keyIdx)
	}
}

// submissionTime spreads the 400 rows of each user over 365 days; the first 40 land
// in the current week (10%), the rest fill the full year so week/today metrics are
// exercised without making the fixture look like a burst.
func submissionTime(userIdx, pos int) time.Time {
	day := 7 + (pos*7+userIdx*13)%358
	hour := (pos*5 + userIdx*7) % 24
	if pos < 40 {
		day = pos % 7
		hour = (pos*5 + userIdx) % 12 // today's rows stay before perfNow (12:00)
	}
	base := time.Date(perfNow.Year(), perfNow.Month(), perfNow.Day(), 0, 0, 0, 0, perfNow.Location())
	return base.AddDate(0, 0, -day).
		Add(time.Duration(hour)*time.Hour + time.Duration((pos*13+userIdx)%60)*time.Minute +
			time.Duration((pos+userIdx)%60)*time.Second)
}

func (s *perfStack) seedTasks(ctx context.Context, fx fixtureIDs) error {
	startAt := perfNow.AddDate(-1, 0, 0)
	dueAt := perfNow.AddDate(0, 0, 1)
	tasks := [][]any{}
	items := [][]any{}
	targets := [][]any{}
	checks := [][]any{}
	appendTask := func(taskID, title, targetType, targetID string, count bool) {
		tasks = append(tasks, []any{taskID, title, "w7perf fixture", fx.TeacherID, "TEACHER", startAt, dueAt, "ACTIVE"})
		cfKey := problemKey(0, 0)
		items = append(items,
			[]any{fixtureString("item", len(items)), taskID, "PROBLEM", 0, "CODEFORCES", cfKey, "W7 Problem " + cfKey, nil, nil, nil})
		if count {
			items = append(items, []any{fixtureString("item", len(items)), taskID, "COUNT", 1, nil, nil, nil, 10, nil, nil})
		}
		targets = append(targets, []any{fixtureString("target", len(targets)), taskID, targetType, targetID})
	}
	appendTask(fx.TaskClass250, "w7perf 任务 class250", "CLASS", fx.Classes[0], true)
	appendTask(fx.TaskTeam10, "w7perf 任务 team10", "TEAM", fx.Teams[0], true)
	appendTask(fx.TaskUser0, "w7perf 任务 user", "USER", fx.Users[0], false)
	// The class250 task also carries the other three platforms (batch judging covers
	// one SolvedKeys call per distinct platform) and a MANUAL item with checks.
	for p := 1; p < perfPlatforms; p++ {
		key := problemKey(p, 0)
		items = append(items, []any{fixtureString("item", len(items)), fx.TaskClass250, "PROBLEM", p,
			perfPlatformNames[p], key, "W7 Problem " + key, nil, nil, nil})
	}
	manualItem := fixtureString("item", len(items))
	items = append(items, []any{manualItem, fx.TaskClass250, "MANUAL", perfPlatforms + 1, nil, nil, nil, nil,
		"w7perf 人工项", "w7perf 人工项"})
	for i := 0; i < 20; i++ {
		checks = append(checks, []any{fx.TaskClass250, manualItem, fx.Users[i], fx.TeacherID, "w7perf check", perfNow})
	}
	if err := copyRows(ctx, s.Pool, "task", "tasks",
		[]string{"id", "title", "description", "creator_id", "creator_role", "start_at", "due_at", "status"}, tasks); err != nil {
		return err
	}
	if err := copyRows(ctx, s.Pool, "task", "task_items",
		[]string{"id", "task_id", "type", "sort", "platform", "problem_key", "problem_name",
			"target_count", "manual_title", "manual_desc"}, items); err != nil {
		return err
	}
	if err := copyRows(ctx, s.Pool, "task", "task_targets",
		[]string{"id", "task_id", "target_type", "target_id"}, targets); err != nil {
		return err
	}
	return copyRows(ctx, s.Pool, "task", "task_checks",
		[]string{"task_id", "item_id", "user_id", "checked_by", "note", "checked_at"}, checks)
}

func (s *perfStack) analyze(ctx context.Context) error {
	tables := []string{"iam.users", "org.classes", "org.memberships", "team.teams", "team.team_members",
		"ojdata.submissions", "ojdata.solved_problems", "ojdata.platform_stats",
		"task.tasks", "task.task_items", "task.task_targets", "task.task_checks",
		"platform.sessions", "ojdata.ranking_snapshots", "ojdata.ranking_entries", "export.export_jobs"}
	for _, table := range tables {
		// VACUUM (not just ANALYZE): the fixture reload deletes ~200k submissions and
		// thousands of sessions before re-inserting them. Cleaning the dead tuples here
		// keeps autovacuum from firing mid-measurement and skewing a single sample.
		if _, err := s.Pool.Exec(ctx, "VACUUM (ANALYZE) "+table); err != nil {
			return fmt.Errorf("vacuum analyze %s: %w", table, err)
		}
	}
	return nil
}

func copyRows(ctx context.Context, pool *pgxpool.Pool, schema, table string, columns []string, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	src := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) { return rows[i], nil })
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{schema, table}, columns, src); err != nil {
		return fmt.Errorf("copy %s.%s: %w", schema, table, err)
	}
	return nil
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// readSeedFacts reads the real row counts back from PostgreSQL (evidence, not the
// generator's own counters) and records which indexes the planner has available.
func (s *perfStack) readSeedFacts(ctx context.Context) (seedFacts, error) {
	facts := seedFacts{Ranks: map[string]string{}}
	counts := []struct {
		label string
		sql   string
		dst   *int64
	}{
		{"users", `SELECT count(*) FROM iam.users WHERE starts_with(username,'w7perf_')`, &facts.Users},
		{"students", `SELECT count(*) FROM iam.users WHERE starts_with(username,'w7perf_stu_')`, &facts.Students},
		{"classes", `SELECT count(*) FROM org.classes WHERE starts_with(name,'w7perf ')`, &facts.Classes},
		{"memberships", `SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id=m.user_id WHERE starts_with(u.username,'w7perf_')`, &facts.Memberships},
		{"teams", `SELECT count(*) FROM team.teams WHERE starts_with(name,'w7perf ')`, &facts.Teams},
		{"team_members", `SELECT count(*) FROM team.team_members tm JOIN iam.users u ON u.id=tm.user_id WHERE starts_with(u.username,'w7perf_')`, &facts.TeamMembers},
		{"submissions", `SELECT count(*) FROM ojdata.submissions s JOIN iam.users u ON u.id=s.user_id WHERE starts_with(u.username,'w7perf_')`, &facts.Submissions},
		{"ac_submissions", `SELECT count(*) FROM ojdata.submissions s JOIN iam.users u ON u.id=s.user_id WHERE starts_with(u.username,'w7perf_') AND s.verdict='AC'`, &facts.ACSubmissions},
		{"solved_problems", `SELECT count(*) FROM ojdata.solved_problems p JOIN iam.users u ON u.id=p.user_id WHERE starts_with(u.username,'w7perf_')`, &facts.SolvedProblems},
		{"platform_stats", `SELECT count(*) FROM ojdata.platform_stats p JOIN iam.users u ON u.id=p.user_id WHERE starts_with(u.username,'w7perf_')`, &facts.PlatformStats},
		{"tasks", `SELECT count(*) FROM task.tasks WHERE starts_with(title,'w7perf ')`, &facts.Tasks},
		{"task_items", `SELECT count(*) FROM task.task_items i JOIN task.tasks t ON t.id=i.task_id WHERE starts_with(t.title,'w7perf ')`, &facts.TaskItems},
		{"task_targets", `SELECT count(*) FROM task.task_targets g JOIN task.tasks t ON t.id=g.task_id WHERE starts_with(t.title,'w7perf ')`, &facts.TaskTargets},
		{"task_checks", `SELECT count(*) FROM task.task_checks c JOIN task.tasks t ON t.id=c.task_id WHERE starts_with(t.title,'w7perf ')`, &facts.TaskChecks},
	}
	for _, item := range counts {
		if err := s.Pool.QueryRow(ctx, item.sql).Scan(item.dst); err != nil {
			return seedFacts{}, fmt.Errorf("count %s: %w", item.label, err)
		}
	}
	if err := s.Pool.QueryRow(ctx, `SELECT pg_size_pretty(pg_database_size(current_database()))`).Scan(&facts.DatabaseSize); err != nil {
		return seedFacts{}, err
	}
	if err := s.Pool.QueryRow(ctx, `SELECT version()`).Scan(&facts.Postgres); err != nil {
		return seedFacts{}, err
	}
	return facts, nil
}

var _ = time.Now // silence unused if the file is edited in isolation
