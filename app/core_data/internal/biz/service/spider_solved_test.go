package service

import (
	"context"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"database/sql"
	stderrors "errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ---------------------------------------------------------------------------
// 内存 ConnPool：让“submit_logs + user_solved_problems + pending_full_sync 同一事务
// 提交 / 任一失败整体回滚”可以在不连 PostgreSQL 的情况下被真实断言。
// 只实现 ExecContext（测试路径不含查询），事务边界由 BeginTx/Commit/Rollback 记录。
// ---------------------------------------------------------------------------

type fakeExec struct {
	SQL  string
	Args []any
}

type fakeConnPool struct {
	mu       sync.Mutex
	beginTx  int
	commit   int
	rollback int
	executed []fakeExec
	failOn   func(query string) error
}

func (p *fakeConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, stderrors.New("fakeConnPool: PrepareContext 未实现")
}

func (p *fakeConnPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, stderrors.New("fakeConnPool: QueryContext 未实现（写入路径不应查询）")
}

func (p *fakeConnPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return &sql.Row{}
}

func (p *fakeConnPool) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	return p.record(query, args)
}

func (p *fakeConnPool) BeginTx(context.Context, *sql.TxOptions) (gorm.ConnPool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.beginTx++
	return &fakeConnTx{pool: p}, nil
}

func (p *fakeConnPool) record(query string, args []interface{}) (sql.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failOn != nil {
		if err := p.failOn(query); err != nil {
			return nil, err
		}
	}
	p.executed = append(p.executed, fakeExec{SQL: normalizeSQL(query), Args: append([]any(nil), args...)})
	return fakeResult{}, nil
}

func (p *fakeConnPool) state() (executed []fakeExec, beginTx, commit, rollback int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]fakeExec(nil), p.executed...), p.beginTx, p.commit, p.rollback
}

type fakeConnTx struct {
	pool *fakeConnPool
}

func (t *fakeConnTx) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, stderrors.New("fakeConnPool: PrepareContext 未实现")
}

func (t *fakeConnTx) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, stderrors.New("fakeConnPool: QueryContext 未实现（写入路径不应查询）")
}

func (t *fakeConnTx) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return &sql.Row{}
}

func (t *fakeConnTx) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	return t.pool.record(query, args)
}

func (t *fakeConnTx) Commit() error {
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	t.pool.commit++
	return nil
}

func (t *fakeConnTx) Rollback() error {
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	t.pool.rollback++
	return nil
}

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

// normalizeSQL 折叠空白，便于对生成 SQL 做稳定的包含断言。
func normalizeSQL(query string) string {
	return strings.Join(strings.Fields(query), " ")
}

func newFakeSpiderUseCase(t *testing.T, pool *fakeConnPool) *SpiderUseCase {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn: pool,
		// 去掉 RETURNING 后写入走 ExecContext，测试连接池无需实现结果集扫描。
		WithoutReturning: true,
	}), &gorm.Config{
		// GORM 默认事务会在外层事务里再套 SAVEPOINT，干扰本测试对事务边界的断言。
		SkipDefaultTransaction: true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开内存 gorm 连接失败: %v", err)
	}
	return &SpiderUseCase{data: &data.Data{DB: db}}
}

func mustArgs(t *testing.T, got fakeExec, want []any) {
	t.Helper()
	if !reflect.DeepEqual(got.Args, want) {
		t.Fatalf("SQL 参数不一致\nSQL: %s\n got: %#v\nwant: %#v", got.SQL, got.Args, want)
	}
}

// TestAffectedProblemKeysDedupAndSort 验证增量重算的键集合：去重、排序、空键回退 submit_id。
func TestAffectedProblemKeysDedupAndSort(t *testing.T) {
	logs := []model.SubmitLog{
		{SubmitID: "s1", ProblemKey: "P200"},
		{SubmitID: "s2", ProblemKey: "P100"},
		{SubmitID: "s3", ProblemKey: "P200"},
		{SubmitID: "s4", ProblemKey: "  P300  "},
		{SubmitID: "s5", ProblemKey: ""},
		{SubmitID: " ", ProblemKey: "   "},
	}
	got := affectedProblemKeys(logs)
	want := []string{"P100", "P200", "P300", "s5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("affectedProblemKeys = %#v, want %#v", got, want)
	}
	if got := affectedProblemKeys(nil); got != nil {
		t.Fatalf("空批次不应产生待重算键，got %#v", got)
	}
}

func TestSolvedProblemKeyPlaceholders(t *testing.T) {
	cases := map[int]string{0: "", 1: "?", 2: "?,?", 3: "?,?,?"}
	for n, want := range cases {
		if got := solvedProblemKeyPlaceholders(n); got != want {
			t.Fatalf("solvedProblemKeyPlaceholders(%d) = %q, want %q", n, got, want)
		}
	}
}

// TestSolvedProblemsFullRebuildStatements 验证全量重建 SQL：先删后按 submit_logs 聚合重建。
func TestSolvedProblemsFullRebuildStatements(t *testing.T) {
	stmts := solvedProblemsFullRebuildStatements(7, "LuoGu")
	if len(stmts) != 2 {
		t.Fatalf("全量重建应为 2 条语句（先删后插），got %d", len(stmts))
	}
	if got := normalizeSQL(stmts[0].SQL); !strings.HasPrefix(got, "DELETE FROM user_solved_problems WHERE user_id = ? AND platform = ?") {
		t.Fatalf("全量重建必须先删旧物化行，got %q", got)
	}
	mustArgs(t, fakeExec{SQL: stmts[0].SQL, Args: stmts[0].Args}, []any{int64(7), "LuoGu"})

	rebuild := normalizeSQL(stmts[1].SQL)
	for _, needle := range []string{
		"INSERT INTO user_solved_problems",
		"FROM submit_logs WHERE user_id = ? AND platform = ?",
		"COALESCE(MIN(NULLIF(problem, '')) FILTER (WHERE verdict = 'AC'), '') AS problem_name",
		"MIN(time) FILTER (WHERE verdict = 'AC') AS first_ac_at",
		"MAX(time) FILTER (WHERE verdict = 'AC') AS last_ac_at",
		"COUNT(*) FILTER (WHERE verdict = 'AC') AS ac_submits",
		"COUNT(*) AS total_submits",
		"GROUP BY user_id, platform, problem_key",
		"HAVING COUNT(*) FILTER (WHERE verdict = 'AC') > 0",
	} {
		if !strings.Contains(rebuild, needle) {
			t.Fatalf("全量重建 SQL 缺少 %q\nSQL: %s", needle, rebuild)
		}
	}
	if strings.Contains(rebuild, "ON CONFLICT") {
		t.Fatalf("全量重建应先删后插，不应依赖 ON CONFLICT: %s", rebuild)
	}
	mustArgs(t, fakeExec{SQL: stmts[1].SQL, Args: stmts[1].Args}, []any{int64(7), "LuoGu"})
}

// TestSolvedProblemsIncrementalStatements 验证增量重算 SQL 与键集合参数。
func TestSolvedProblemsIncrementalStatements(t *testing.T) {
	keys := []string{"P100", "P200"}
	stmts := solvedProblemsIncrementalStatements(42, "CodeForces", keys)
	if len(stmts) != 2 {
		t.Fatalf("增量重算应为 2 条语句（清失效行 + upsert 重算），got %d", len(stmts))
	}
	wantArgs := []any{int64(42), "CodeForces", "P100", "P200"}
	for i, stmt := range stmts {
		mustArgs(t, fakeExec{SQL: stmt.SQL, Args: stmt.Args}, wantArgs)
		if got := strings.Count(stmt.SQL, "?"); got != 4 {
			t.Fatalf("第 %d 条语句占位符数量 = %d, want 4 (2 scope + 2 keys)", i, got)
		}
	}

	stale := normalizeSQL(stmts[0].SQL)
	for _, needle := range []string{
		"DELETE FROM user_solved_problems",
		"AND problem_key IN (?,?)",
		"NOT EXISTS ( SELECT 1 FROM submit_logs sl",
		"sl.verdict = 'AC'",
	} {
		if !strings.Contains(stale, needle) {
			t.Fatalf("增量失效清理 SQL 缺少 %q\nSQL: %s", needle, stale)
		}
	}

	recompute := normalizeSQL(stmts[1].SQL)
	for _, needle := range []string{
		"INSERT INTO user_solved_problems",
		"WHERE user_id = ? AND platform = ? AND problem_key IN (?,?)",
		"HAVING COUNT(*) FILTER (WHERE verdict = 'AC') > 0",
		"ON CONFLICT (user_id, platform, problem_key) DO UPDATE SET problem_name = EXCLUDED.problem_name, first_ac_at = EXCLUDED.first_ac_at, last_ac_at = EXCLUDED.last_ac_at, ac_submits = EXCLUDED.ac_submits, total_submits = EXCLUDED.total_submits",
	} {
		if !strings.Contains(recompute, needle) {
			t.Fatalf("增量重算 SQL 缺少 %q\nSQL: %s", needle, recompute)
		}
	}
}

// TestPersistFetchedSubmitLogsIncremental 验证增量写入：同一事务内 upsert submit_logs 并
// 只对本批涉及的 problem_key 精确重算物化表，不复位 pending_full_sync。
func TestPersistFetchedSubmitLogsIncremental(t *testing.T) {
	pool := &fakeConnPool{}
	uc := newFakeSpiderUseCase(t, pool)
	logs := []model.SubmitLog{
		{UserID: 9, Platform: "LuoGu", SubmitID: "s1", Problem: "P1", ProblemKey: "P1", Verdict: "AC", Time: time.Unix(1700000000, 0)},
		{UserID: 9, Platform: "LuoGu", SubmitID: "s2", Problem: "P2", ProblemKey: "P2", Verdict: "WA", Time: time.Unix(1700000100, 0)},
	}
	if err := uc.persistFetchedSubmitLogs(9, model.Platform{UserID: 9, Platform: "LuoGu", BindingVersion: 2}, logs, false); err != nil {
		t.Fatalf("增量写入失败: %v", err)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界错误: begin=%d commit=%d rollback=%d", beginTx, commit, rollback)
	}
	if len(executed) != 3 {
		t.Fatalf("增量写入应为 3 条语句（upsert submit_logs + 清失效 + 重算），实际 %d: %#v", len(executed), executed)
	}
	if !strings.Contains(executed[0].SQL, "INSERT INTO \"submit_logs\"") || !strings.Contains(executed[0].SQL, "ON CONFLICT") {
		t.Fatalf("第 1 条应为 submit_logs 幂等 upsert，got %s", executed[0].SQL)
	}
	if !strings.Contains(executed[1].SQL, "DELETE FROM user_solved_problems") || !strings.Contains(executed[1].SQL, "AND problem_key IN ($3,$4)") {
		t.Fatalf("第 2 条应为涉及键的失效清理，got %s", executed[1].SQL)
	}
	if !strings.Contains(executed[2].SQL, "INSERT INTO user_solved_problems") || !strings.Contains(executed[2].SQL, "AND problem_key IN ($3,$4)") {
		t.Fatalf("第 3 条应为涉及键的精确重算，got %s", executed[2].SQL)
	}
	// 增量模式不能复位 pending_full_sync：换绑后的全量补跑还没发生。
	for _, statement := range executed {
		if strings.Contains(statement.SQL, "pending_full_sync") {
			t.Fatalf("增量刷新不应复位 pending_full_sync: %s", statement.SQL)
		}
		if strings.Contains(statement.SQL, "DELETE FROM \"submit_logs\"") {
			t.Fatalf("增量刷新不应删除旧提交: %s", statement.SQL)
		}
	}
}

// TestPersistFetchedSubmitLogsFullSync 验证全量写入：删旧提交 → upsert → 全量重建物化表 →
// 按 binding_version 复位 pending_full_sync，全部在同一事务内。
func TestPersistFetchedSubmitLogsFullSync(t *testing.T) {
	pool := &fakeConnPool{}
	uc := newFakeSpiderUseCase(t, pool)
	logs := []model.SubmitLog{
		{UserID: 5, Platform: "QOJ", SubmitID: "s1", Problem: "A+B", ProblemKey: "P1", Verdict: "AC", Time: time.Unix(1700000000, 0)},
	}
	plat := model.Platform{UserID: 5, Platform: "QOJ", Username: "somebody", BindingVersion: 3}
	if err := uc.persistFetchedSubmitLogs(5, plat, logs, true); err != nil {
		t.Fatalf("全量写入失败: %v", err)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界错误: begin=%d commit=%d rollback=%d", beginTx, commit, rollback)
	}
	if len(executed) != 5 {
		t.Fatalf("全量写入应为 5 条语句（删提交 + upsert + 删物化 + 重建 + 复位标记），实际 %d: %#v", len(executed), executed)
	}
	if !strings.Contains(executed[0].SQL, "DELETE FROM \"submit_logs\"") {
		t.Fatalf("第 1 条应为删除旧提交，got %s", executed[0].SQL)
	}
	if !strings.Contains(executed[1].SQL, "INSERT INTO \"submit_logs\"") {
		t.Fatalf("第 2 条应为 submit_logs upsert，got %s", executed[1].SQL)
	}
	if !strings.Contains(executed[2].SQL, "DELETE FROM user_solved_problems") {
		t.Fatalf("第 3 条应为删除旧物化行，got %s", executed[2].SQL)
	}
	if !strings.Contains(executed[3].SQL, "INSERT INTO user_solved_problems") || !strings.Contains(executed[3].SQL, "HAVING COUNT(*) FILTER") {
		t.Fatalf("第 4 条应为全量重建，got %s", executed[3].SQL)
	}
	if !strings.Contains(executed[4].SQL, "UPDATE platforms SET pending_full_sync = FALSE") ||
		!strings.Contains(executed[4].SQL, "binding_version = $3") {
		t.Fatalf("第 5 条应按 binding_version 复位 pending_full_sync，got %s", executed[4].SQL)
	}
	mustArgs(t, executed[4], []any{int64(5), "QOJ", 3})
}

// TestPersistFetchedSubmitLogsFullSyncEmptyRebuilds 验证全量抓回 0 条时仍清空物化表（不残留旧过题）。
func TestPersistFetchedSubmitLogsFullSyncEmptyRebuilds(t *testing.T) {
	pool := &fakeConnPool{}
	uc := newFakeSpiderUseCase(t, pool)
	if err := uc.persistFetchedSubmitLogs(6, model.Platform{UserID: 6, Platform: "AtCoder", BindingVersion: 1}, nil, true); err != nil {
		t.Fatalf("空全量写入失败: %v", err)
	}
	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界错误: begin=%d commit=%d rollback=%d", beginTx, commit, rollback)
	}
	if len(executed) != 4 { // 删提交 + 删物化 + 重建（0 行）+ 复位标记
		t.Fatalf("空全量应为 4 条语句，实际 %d: %#v", len(executed), executed)
	}
	if !strings.Contains(executed[0].SQL, "DELETE FROM \"submit_logs\"") {
		t.Fatalf("空全量也必须清空旧提交，got %s", executed[0].SQL)
	}
	if !strings.Contains(executed[1].SQL, "DELETE FROM user_solved_problems") ||
		!strings.Contains(executed[2].SQL, "INSERT INTO user_solved_problems") {
		t.Fatalf("空全量也必须重建（清空）物化表，实际: %#v", executed)
	}
}

// TestPersistFetchedSubmitLogsIncrementalEmptySkipsSolved 验证空增量不会生成非法 IN () SQL。
func TestPersistFetchedSubmitLogsIncrementalEmptySkipsSolved(t *testing.T) {
	pool := &fakeConnPool{}
	uc := newFakeSpiderUseCase(t, pool)
	if err := uc.persistFetchedSubmitLogs(1, model.Platform{UserID: 1, Platform: "NowCoder", BindingVersion: 1}, nil, false); err != nil {
		t.Fatalf("空增量写入失败: %v", err)
	}
	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界错误: begin=%d commit=%d rollback=%d", beginTx, commit, rollback)
	}
	if len(executed) != 0 {
		t.Fatalf("空增量不应写任何表，实际 %d 条: %#v", len(executed), executed)
	}
}

// TestShouldReplaceContestParticipations 验证比赛参赛记录的清空条件（docs/06 §4B 第 3 点）：
// 只有换绑后的全量抓取才先清旧记录，普通全量刷新不清，防止历史比赛记录被误删。
func TestShouldReplaceContestParticipations(t *testing.T) {
	cases := []struct {
		needAll     bool
		allowShrink bool
		want        bool
	}{
		{needAll: false, allowShrink: false, want: false}, // 增量刷新
		{needAll: false, allowShrink: true, want: false},  // 换绑后的增量抓取
		{needAll: true, allowShrink: false, want: false},  // 普通全量刷新
		{needAll: true, allowShrink: true, want: true},    // 换绑后全量补抓
	}
	for _, c := range cases {
		if got := shouldReplaceContestParticipations(c.needAll, c.allowShrink); got != c.want {
			t.Fatalf("shouldReplaceContestParticipations(needAll=%v, allowShrink=%v) = %v, want %v",
				c.needAll, c.allowShrink, got, c.want)
		}
	}
}

// TestPersistFetchedSubmitLogsRollsBackOnSolvedFailure 验证物化表写失败时整体回滚：
// 提交写入不会单独提交，pending_full_sync 也不会被复位。
func TestPersistFetchedSubmitLogsRollsBackOnSolvedFailure(t *testing.T) {
	simulated := stderrors.New("simulated user_solved_problems failure")
	pool := &fakeConnPool{failOn: func(query string) error {
		if strings.Contains(query, "user_solved_problems") {
			return simulated
		}
		return nil
	}}
	uc := newFakeSpiderUseCase(t, pool)
	logs := []model.SubmitLog{
		{UserID: 11, Platform: "CodeForces", SubmitID: "s1", ProblemKey: "P1", Verdict: "AC", Time: time.Unix(1700000000, 0)},
	}
	err := uc.persistFetchedSubmitLogs(11, model.Platform{UserID: 11, Platform: "CodeForces", BindingVersion: 4}, logs, true)
	if err == nil {
		t.Fatal("物化表写入失败必须返回错误")
	}
	if !stderrors.Is(err, simulated) {
		t.Fatalf("错误应保留原始 cause（便于告警定位），got %v", err)
	}
	if !strings.Contains(err.Error(), "重建 user_solved_problems 失败") {
		t.Fatalf("错误应带上下文，got %v", err)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 0 || rollback != 1 {
		t.Fatalf("失败必须回滚且不提交: begin=%d commit=%d rollback=%d", beginTx, commit, rollback)
	}
	for _, statement := range executed {
		if strings.Contains(statement.SQL, "pending_full_sync") {
			t.Fatalf("物化表失败回滚后不应复位 pending_full_sync: %s", statement.SQL)
		}
	}
}
