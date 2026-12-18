//go:build integration

package app_test

// W4 独立测试（C1）· TASK 域真 PG 测试基座。
//
// 组合：真 PostgreSQL（testutil 一次性库 + 整条迁移链，含 00005 视图）+ 真 task 仓储 +
// 真 OJD JudgeSource（internal/ojdata.Module.TaskJudge，走生产 SQL）+
// 内存 ORG/TEAM/IAM 目录（班级/团队成员可随时改动，用来验证「归档后只读快照」）。
// 时间统一用 clock.Fixed，禁止 sleep。
//
// 规范条款见 06 W4 段 / 《任务》。

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskdomain "jufe-algo/internal/task/internal/domain"
	taskrepo "jufe-algo/internal/task/internal/repo"
	taskdb "jufe-algo/internal/task/internal/repo/db"
	"jufe-algo/test/testutil"
)

// fakeDirectory implements TASK's ClassDirectory + TeamDirectory +
// UserDirectory ports with mutable in-memory state.
type fakeDirectory struct {
	mu           sync.RWMutex
	classes      map[string]taskapp.ClassBrief
	classMembers map[string][]string
	teams        map[string]taskapp.TeamBrief
	teamMembers  map[string][]string
	users        map[string]taskapp.User
	userClasses  map[string]taskapp.UserClasses
	studentIDs   map[string]*string
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{
		classes:      make(map[string]taskapp.ClassBrief),
		classMembers: make(map[string][]string),
		teams:        make(map[string]taskapp.TeamBrief),
		teamMembers:  make(map[string][]string),
		users:        make(map[string]taskapp.User),
		userClasses:  make(map[string]taskapp.UserClasses),
		studentIDs:   make(map[string]*string),
	}
}

func (d *fakeDirectory) GetClassBrief(_ context.Context, classID string) (taskapp.ClassBrief, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	brief, ok := d.classes[classID]
	return brief, ok, nil
}

func (d *fakeDirectory) ListClassMembers(_ context.Context, classID, _ string) ([]string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]string(nil), d.classMembers[classID]...), nil
}

func (d *fakeDirectory) GetUserClasses(_ context.Context, userID string) (taskapp.UserClasses, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.userClasses[userID], nil
}

func (d *fakeDirectory) TeamBrief(_ context.Context, teamID string) (taskapp.TeamBrief, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	brief, ok := d.teams[teamID]
	return brief, ok, nil
}

func (d *fakeDirectory) ListTeamMembers(_ context.Context, teamID string) ([]string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]string(nil), d.teamMembers[teamID]...), nil
}

func (d *fakeDirectory) GetUsersByIDs(_ context.Context, userIDs []string) ([]taskapp.User, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	users := make([]taskapp.User, 0, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := d.users[userID]; ok {
			users = append(users, user)
		}
	}
	return users, nil
}

func (d *fakeDirectory) GetStudentIDsByUserIDs(_ context.Context, userIDs []string) (map[string]*string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make(map[string]*string, len(userIDs))
	for _, userID := range userIDs {
		if value, ok := d.studentIDs[userID]; ok {
			out[userID] = value
		}
	}
	return out, nil
}

// mutations below simulate 转班/退队 after an archive.

func (d *fakeDirectory) addClass(classID, name string, members []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.classes[classID] = taskapp.ClassBrief{ID: classID, Type: "ADMIN", Name: name, Status: "ACTIVE"}
	d.classMembers[classID] = append([]string(nil), members...)
}

func (d *fakeDirectory) setClassMembers(classID string, members []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.classMembers[classID] = append([]string(nil), members...)
}

func (d *fakeDirectory) addTeam(teamID, name, leaderID string, members []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.teams[teamID] = taskapp.TeamBrief{ID: teamID, Name: name, Status: "ACTIVE", LeaderID: leaderID}
	d.teamMembers[teamID] = append([]string(nil), members...)
}

func (d *fakeDirectory) removeTeamMember(teamID, userID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	kept := d.teamMembers[teamID][:0]
	for _, member := range d.teamMembers[teamID] {
		if member != userID {
			kept = append(kept, member)
		}
	}
	d.teamMembers[teamID] = kept
}

func (d *fakeDirectory) addUser(userID, name, role, status string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.users[userID] = taskapp.User{ID: userID, Username: "u_" + name, Name: name, Role: role, Status: status}
}

// taskIDs adapts platform/ids to TASK's IDGenerator port.
type taskIDs struct{ gen *ids.Generator }

func (a taskIDs) New() (string, error) {
	id, err := a.gen.New()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// taskStack is one isolated database + wired TASK use cases.
type taskStack struct {
	DB      *db.DB
	Pool    *pgxpool.Pool
	Org     *fakeDirectory
	Service *taskapp.Service
	Clock   *clock.Fixed
	OJD     *ojdata.Module
}

func newTaskStack(t *testing.T, now time.Time) *taskStack {
	t.Helper()
	_ = testutil.RequirePostgres(t, "TASK W4 judging/archive integration")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn, MaxConns: 20}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(database.Close)

	clk := clock.NewFixed(now)
	generator := ids.New(clk)
	org := newFakeDirectory()
	module := ojdata.New(ojdata.Deps{
		Pool: database.Pool(), Clock: clk, IDs: generator, TxRunner: database, Logger: logger,
	})
	// db.Querier is method-valued; sqlc's DBTX is the same method set but a
	// different named interface, so adapt through one closure.
	src := func(ctx context.Context) taskdb.DBTX { return database.Querier(ctx) }
	checks := taskrepo.NewCheckRepo(src)
	service := taskapp.New(taskapp.Deps{
		Tasks:      taskrepo.NewTaskRepo(src),
		Items:      taskrepo.NewItemRepo(src),
		Targets:    taskrepo.NewTargetRepo(src),
		Checks:     checks,
		Archives:   taskrepo.NewArchiveRepo(src),
		Judge:      taskapp.NewJudge(checks, module.TaskJudge),
		Classes:    org,
		Teams:      org,
		Users:      org,
		StudentIDs: org,
		Tx:         database,
		Clock:      clk,
		IDs:        taskIDs{gen: generator},
		Logger:     logger,
	})
	return &taskStack{DB: database, Pool: database.Pool(), Org: org, Service: service, Clock: clk, OJD: module}
}

func w4Actor(userID string, role authz.Role, name string) taskapp.Actor {
	return taskapp.Actor{ID: userID, Name: name, Role: role}
}

func w4NewUserID() string { return uuid.NewString() }

func w4NewClassID() string { return uuid.NewString() }
func w4NewTeamID() string  { return uuid.NewString() }

// seedSolved inserts one AC submission (= career-AC fact; 《任务》 has no time
// filter, the view v_solved_problems derives it). seedSolved 只写事实：00005 删除了
// solved_problems 派生表。
func (s *taskStack) seedSolved(t *testing.T, userID, platform, key string, firstAC time.Time) {
	t.Helper()
	_, err := s.Pool.Exec(context.Background(), `
INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'AC', $6)
ON CONFLICT (user_id, platform, external_submit_id) DO NOTHING`,
		uuid.NewString(), userID, platform, "solved:"+platform+":"+key, key, firstAC)
	if err != nil {
		t.Fatalf("seed solved submission %s/%s: %v", platform, key, err)
	}
}

// seedSubmission inserts one real submission row (AC/verdict).
func (s *taskStack) seedSubmission(t *testing.T, userID, platform, externalID, key, verdict string, at time.Time) {
	t.Helper()
	_, err := s.Pool.Exec(context.Background(), `
INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)`,
		uuid.NewString(), userID, platform, externalID, key, verdict, at)
	if err != nil {
		t.Fatalf("seed submission %s/%s: %v", platform, externalID, err)
	}
}

// taskStatus reads task.tasks.status directly.
func (s *taskStack) taskStatus(t *testing.T, taskID string) string {
	t.Helper()
	var status string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT status FROM task.tasks WHERE id = $1::uuid`, taskID).Scan(&status); err != nil {
		t.Fatalf("read task status: %v", err)
	}
	return status
}

// archiveRow returns the frozen JSON and archive metadata.
func (s *taskStack) archiveRow(t *testing.T, taskID string) ([]byte, string, time.Time) {
	t.Helper()
	var raw []byte
	var archivedBy string
	var archivedAt time.Time
	if err := s.Pool.QueryRow(context.Background(), `
SELECT snapshot, archived_by::text, archived_at FROM task.task_archives WHERE task_id = $1::uuid`,
		taskID).Scan(&raw, &archivedBy, &archivedAt); err != nil {
		t.Fatalf("read archive row: %v", err)
	}
	return raw, archivedBy, archivedAt
}

func (s *taskStack) archiveRowCount(t *testing.T, taskID string) int {
	t.Helper()
	var count int
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM task.task_archives WHERE task_id = $1::uuid`, taskID).Scan(&count); err != nil {
		t.Fatalf("count archive rows: %v", err)
	}
	return count
}

func (s *taskStack) manualCheckCount(t *testing.T, taskID string) int {
	t.Helper()
	var count int
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM task.task_checks WHERE task_id = $1::uuid`, taskID).Scan(&count); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	return count
}

// classClassTargetInput builds a CLASS-target create payload.
func w4ClassInput(classID string, start, due time.Time, items []taskdomain.ItemInput) taskdomain.CreateInput {
	return taskdomain.CreateInput{
		Title: "W4 集成任务", StartAt: start, DueAt: due,
		Items:   items,
		Targets: []taskdomain.TargetInput{{Type: "CLASS", ID: classID}},
	}
}

func w4UserInput(userID string, start, due time.Time, items []taskdomain.ItemInput) taskdomain.CreateInput {
	return taskdomain.CreateInput{
		Title: "W4 个人任务", StartAt: start, DueAt: due,
		Items:   items,
		Targets: []taskdomain.TargetInput{{Type: "USER", ID: userID}},
	}
}

// requireProblem asserts the app-boundary problem code/status.
func requireProblem(t *testing.T, err error, wantCode problem.Code, wantStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a problem error %s/%d, got nil", wantCode, wantStatus)
	}
	asProblem := problem.AsError(taskapp.AsProblem(err))
	if asProblem == nil {
		t.Fatalf("error %v is not a domain/app error", err)
	}
	if asProblem.Code != wantCode || asProblem.Status != wantStatus {
		t.Fatalf("problem = %s/%d, want %s/%d (%v)", asProblem.Code, asProblem.Status, wantCode, wantStatus, err)
	}
}

// requireDomainCode asserts the raw domain error code (before AsProblem).
func requireDomainCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected domain code %s, got nil", want)
	}
	code, ok := taskdomain.CodeOf(err)
	if !ok || code != want {
		t.Fatalf("domain code = %q (ok=%v), want %s: %v", code, ok, want, err)
	}
}

// progressMember finds one member row in the progress matrix.
func progressMember(view taskapp.TaskProgressView, userID string) (taskapp.MemberProgress, bool) {
	for _, row := range view.Members {
		if row.UserID == userID {
			return row, true
		}
	}
	return taskapp.MemberProgress{}, false
}

// seedCheck inserts a task_checks row directly. The app-layer ManualCheck only
// accepts MANUAL items now; this helper exercises the frozen "manual overrides
// auto" semantics for legacy/imported rows.
func (s *taskStack) seedCheck(t *testing.T, taskID, itemID, userID, checkedBy, note string) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(), `
INSERT INTO task.task_checks (task_id, item_id, user_id, checked_by, note, checked_at)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, NULLIF($5, ''), now())
ON CONFLICT (item_id, user_id) DO UPDATE SET note = EXCLUDED.note`,
		taskID, itemID, userID, checkedBy, note); err != nil {
		t.Fatalf("seed check: %v", err)
	}
}

// deleteCheck removes one task_checks row (revoking a legacy override).
func (s *taskStack) deleteCheck(t *testing.T, taskID, itemID, userID string) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(),
		`DELETE FROM task.task_checks WHERE task_id = $1::uuid AND item_id = $2::uuid AND user_id = $3::uuid`,
		taskID, itemID, userID); err != nil {
		t.Fatalf("delete check: %v", err)
	}
}

// floatClose compares percentages rounded to one decimal.
func floatClose(got, want float32) bool {
	diff := got - want
	return diff < 0.05 && diff > -0.05
}

// requireNoError fails with context.
func requireNoError(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}
