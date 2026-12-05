package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	stderrors "errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	spiderpkg "jufe-algo/app/core_data/internal/spider"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type fakeSQLStateError struct {
	code string
}

func (e fakeSQLStateError) Error() string    { return "pg error " + e.code }
func (e fakeSQLStateError) SQLState() string { return e.code }

func TestIsDuplicateBindingError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "pgx sqlstate 23505", err: fakeSQLStateError{code: "23505"}, want: true},
		{name: "foreign key 23503", err: fakeSQLStateError{code: "23503"}, want: false},
		{name: "wrapped 23505", err: fmt.Errorf("insert platform: %w", fakeSQLStateError{code: "23505"}), want: true},
		{name: "constraint name fallback", err: stderrors.New(`ERROR: duplicate key value violates unique constraint "uq_platforms_platform_username"`), want: true},
		{name: "plain error", err: stderrors.New("connection refused"), want: false},
	}
	for _, tt := range cases {
		if got := isDuplicateBindingError(tt.err); got != tt.want {
			t.Fatalf("%s: isDuplicateBindingError(%v) = %v, want %v", tt.name, tt.err, got, tt.want)
		}
	}
}

func TestBindingUsernameChanged(t *testing.T) {
	cases := []struct {
		previous string
		next     string
		want     bool
	}{
		{previous: "tourist", next: "tourist", want: false},
		{previous: "Tourist", next: "tourist", want: false},
		{previous: " tourist ", next: "tourist", want: false},
		{previous: "tourist", next: "newtourist", want: true},
		{previous: "", next: "tourist", want: true},
	}
	for _, tt := range cases {
		if got := bindingUsernameChanged(tt.previous, tt.next); got != tt.want {
			t.Fatalf("bindingUsernameChanged(%q,%q) = %v, want %v", tt.previous, tt.next, got, tt.want)
		}
	}
}

// TestPlatformBindingUpsertSQLIsAtomic 锁死"单事务原子 Upsert"的实现口径：
// platforms 只存绑定（v1 不再有同步进度/断点列），换号 binding_version+1 并刷新 bound_at。
func TestPlatformBindingUpsertSQLIsAtomic(t *testing.T) {
	sql := strings.ToUpper(platformBindingUpsertSQL)
	if strings.Contains(sql, "DELETE") {
		t.Fatal("platformBindingUpsertSQL 不允许包含 DELETE：绑定更新必须是原子 Upsert")
	}
	for _, want := range []string{
		"INSERT INTO PLATFORMS",
		"(USER_ID, PLATFORM, USERNAME, BINDING_VERSION, BOUND_AT, CREATED_AT, UPDATED_AT)",
		"VALUES (?, ?, ?, 1, NOW(), NOW(), NOW())",
		"ON CONFLICT (USER_ID, PLATFORM) DO UPDATE",
		"LOWER(PLATFORMS.USERNAME) = LOWER(EXCLUDED.USERNAME)",
		"BINDING_VERSION + 1",
		"PLATFORMS.BOUND_AT",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("platformBindingUpsertSQL 缺少 %q", want)
		}
	}
	for _, banned := range []string{"PENDING_FULL_SYNC", "CLIENT_SYNC_HEAD_SUBMIT_ID", "CLIENT_SYNC_COMPLETED_AT"} {
		if strings.Contains(sql, banned) {
			t.Fatalf("platforms 不应再写同步进度/断点列 %q: %s", banned, sql)
		}
	}
}

// TestPlatformSyncStatusResetSQL 锁死绑定事务里的同步状态机重置口径：
// 新绑/换号 → idle + pending_full_sync 本次值 + 清断点/进度；同名保存 → 保留进度、pending 取 AND。
func TestPlatformSyncStatusResetSQL(t *testing.T) {
	sql := strings.ToUpper(platformSyncStatusResetSQL)
	for _, want := range []string{
		"INSERT INTO SPIDER_SYNC_STATUSES",
		"ON CONFLICT (USER_ID, PLATFORM) DO UPDATE",
		"VALUES (?, ?, ?, 'IDLE', ?, '', 0, 0, NOW())",
		"MODE = EXCLUDED.MODE",
		"STATUS = CASE WHEN ? THEN 'IDLE'",
		"HEAD_SUBMIT_ID = CASE WHEN ? THEN ''",
		"PENDING_FULL_SYNC = CASE WHEN ? THEN EXCLUDED.PENDING_FULL_SYNC",
		"SPIDER_SYNC_STATUSES.PENDING_FULL_SYNC AND EXCLUDED.PENDING_FULL_SYNC",
		"CONSECUTIVE_FAILURE = CASE WHEN ? THEN 0",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("platformSyncStatusResetSQL 缺少 %q\nSQL: %s", want, sql)
		}
	}
	for _, banned := range []string{"USERNAME", "LAST_SKIPPED_COUNT", "CREATED_AT"} {
		if strings.Contains(sql, banned) {
			t.Fatalf("同步状态机不应再写旧列 %q: %s", banned, sql)
		}
	}
}

// TestSyncModeForPlatform 锁死同步模式：洛谷/QOJ=plugin，其余 server。
func TestSyncModeForPlatform(t *testing.T) {
	registerServiceTestProviders()
	cases := map[string]string{
		spiderpkg.CodeForces: "server",
		spiderpkg.AtCoder:    "server",
		spiderpkg.LeetCode:   "server",
		spiderpkg.LuoGu:      "plugin",
		spiderpkg.QOJ:        "plugin",
	}
	for platform, want := range cases {
		if got := syncModeForPlatform(platform); got != want {
			t.Fatalf("syncModeForPlatform(%q) = %q, want %q", platform, got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// B1：pending_full_sync 收口（service 侧入口）
// ---------------------------------------------------------------------------

// serviceTestProvider 模拟免登平台 Provider（未实现 CredentialsChecker）。
type serviceTestProvider struct{ name string }

func (p serviceTestProvider) Name() string { return p.name }

// serviceTestCredentialProvider 模拟依赖服务端凭据的 Provider（如洛谷/QOJ）。
type serviceTestCredentialProvider struct {
	name       string
	hasCredits bool
}

func (p serviceTestCredentialProvider) Name() string               { return p.name }
func (p serviceTestCredentialProvider) HasServerCredentials() bool { return p.hasCredits }

var registerServiceTestProvidersOnce sync.Once

// registerServiceTestProviders 在 service 包单测里补齐平台注册表
// （生产由 cmd/server 的 blank import 完成；测试包默认不 import platform 包）。
func registerServiceTestProviders() {
	registerServiceTestProvidersOnce.Do(func() {
		spiderpkg.Register(serviceTestProvider{name: spiderpkg.CodeForces})
		spiderpkg.Register(serviceTestCredentialProvider{name: spiderpkg.LuoGu, hasCredits: false})
		spiderpkg.Register(serviceTestCredentialProvider{name: spiderpkg.QOJ, hasCredits: false})
	})
}

// TestPlatformBindingModeUsesIsServerSyncEnabled 锁死 SetSpider 的绑定参数口径：
// 有服务端抓取能力 → pendingFullSync=true、换号不清旧数据；
// 无服务端凭据平台（洛谷/QOJ）→ pendingFullSync=false、换号同事务清理旧数据（B1 + B5）。
func TestPlatformBindingModeUsesIsServerSyncEnabled(t *testing.T) {
	registerServiceTestProviders()
	cases := []struct {
		platform    string
		wantPending bool
		wantPurge   bool
	}{
		{platform: spiderpkg.CodeForces, wantPending: true, wantPurge: false},
		{platform: spiderpkg.LeetCode, wantPending: true, wantPurge: false},
		{platform: spiderpkg.LuoGu, wantPending: false, wantPurge: true},
		{platform: "  luogu  ", wantPending: false, wantPurge: true},
		{platform: spiderpkg.QOJ, wantPending: false, wantPurge: true},
	}
	for _, tc := range cases {
		pending, purge := platformBindingMode(tc.platform)
		if pending != tc.wantPending || purge != tc.wantPurge {
			t.Fatalf("platformBindingMode(%q) = (%v,%v), want (%v,%v)", tc.platform, pending, purge, tc.wantPending, tc.wantPurge)
		}
	}
}

// TestIsClientSyncOnlyPlatform 锁死 Update/Retry 的入口拦截口径（B9）：
// 只有“单平台 + 无服务端凭据”才拦截，全平台刷新（空平台）不拦截。
func TestIsClientSyncOnlyPlatform(t *testing.T) {
	registerServiceTestProviders()
	cases := []struct {
		platform string
		want     bool
	}{
		{platform: "", want: false},
		{platform: "  ", want: false},
		{platform: spiderpkg.CodeForces, want: false},
		{platform: spiderpkg.LeetCode, want: false},
		{platform: spiderpkg.LuoGu, want: true},
		{platform: "luogu", want: true},
		{platform: spiderpkg.QOJ, want: true},
	}
	for _, tc := range cases {
		if got := isClientSyncOnlyPlatform(tc.platform); got != tc.want {
			t.Fatalf("isClientSyncOnlyPlatform(%q) = %v, want %v", tc.platform, got, tc.want)
		}
	}
}

// TestSetSpiderClientSyncMessage 验证无凭据平台绑定提示：换绑必须明确告知旧数据已清理。
func TestSetSpiderClientSyncMessage(t *testing.T) {
	first := setSpiderClientSyncMessage(spiderpkg.LuoGu, "12345", true, false)
	if !strings.Contains(first, "绑定已保存") || !strings.Contains(first, "浏览器同步插件") {
		t.Fatalf("首次绑定提示 = %q, want 含“绑定已保存”与“浏览器同步插件”", first)
	}
	same := setSpiderClientSyncMessage(spiderpkg.LuoGu, "12345", false, true)
	if !strings.Contains(same, "绑定已保存") || strings.Contains(same, "已换绑") {
		t.Fatalf("同名重复保存提示 = %q, want 不提示换绑", same)
	}
	rebind := setSpiderClientSyncMessage(spiderpkg.LuoGu, "54321", true, true)
	if !strings.Contains(rebind, "已换绑为新账号") || !strings.Contains(rebind, "旧账号历史数据已清理") {
		t.Fatalf("换绑提示 = %q, want 明确告知旧数据已清理", rebind)
	}
}

// ---------------------------------------------------------------------------
// 内存 SQL driver/连接池：为 upsertPlatformBinding 的 SELECT username ... FOR UPDATE
// 返回真实 *sql.Row，从而在不连 PostgreSQL 的前提下断言
// “绑定写入 + 同步状态重置 + 换号 5 表清理同事务提交 / 任一失败整体回滚”。
// ---------------------------------------------------------------------------

type bindingExec struct {
	SQL  string
	Args []any
}

// normalizeBindingSQL 折叠空白，便于对生成 SQL 做稳定的包含断言。
func normalizeBindingSQL(query string) string {
	return strings.Join(strings.Fields(query), " ")
}

// fakeBindingRowDriver 是只回答 “SELECT username FROM platforms” 的内存 driver。
// rowName 为空表示查不到旧绑定（sql.ErrNoRows / 首次绑定）。
type fakeBindingRowDriver struct {
	mu      sync.Mutex
	rowName string
	nextErr error
	queries []bindingExec
}

func (d *fakeBindingRowDriver) Open(string) (driver.Conn, error) {
	return &fakeBindingRowConn{drv: d}, nil
}

type fakeBindingRowConn struct{ drv *fakeBindingRowDriver }

func (c *fakeBindingRowConn) Prepare(query string) (driver.Stmt, error) {
	return &fakeBindingRowStmt{drv: c.drv, query: query}, nil
}
func (c *fakeBindingRowConn) Close() error              { return nil }
func (c *fakeBindingRowConn) Begin() (driver.Tx, error) { return fakeBindingRowTx{}, nil }

type fakeBindingRowTx struct{}

func (fakeBindingRowTx) Commit() error   { return nil }
func (fakeBindingRowTx) Rollback() error { return nil }

type fakeBindingRowStmt struct {
	drv   *fakeBindingRowDriver
	query string
}

func (s *fakeBindingRowStmt) Close() error  { return nil }
func (s *fakeBindingRowStmt) NumInput() int { return -1 }
func (s *fakeBindingRowStmt) Exec([]driver.Value) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}
func (s *fakeBindingRowStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.drv.mu.Lock()
	defer s.drv.mu.Unlock()
	values := make([]any, 0, len(args))
	for _, arg := range args {
		values = append(values, arg)
	}
	s.drv.queries = append(s.drv.queries, bindingExec{SQL: normalizeBindingSQL(s.query), Args: values})
	return &fakeBindingRows{name: s.drv.rowName, nextErr: s.drv.nextErr}, nil
}

type fakeBindingRows struct {
	name    string
	nextErr error
	done    bool
}

func (r *fakeBindingRows) Columns() []string { return []string{"username"} }
func (r *fakeBindingRows) Close() error      { return nil }
func (r *fakeBindingRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	if r.nextErr != nil {
		return r.nextErr
	}
	if r.name == "" {
		return io.EOF
	}
	dest[0] = r.name
	return nil
}

type fakeBindingRowConnector struct{ drv *fakeBindingRowDriver }

func (c *fakeBindingRowConnector) Connect(context.Context) (driver.Conn, error) {
	return c.drv.Open("")
}
func (c *fakeBindingRowConnector) Driver() driver.Driver { return c.drv }

type fakeBindingResult struct{}

func (fakeBindingResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeBindingResult) RowsAffected() (int64, error) { return 1, nil }

type fakeBindingConnPool struct {
	mu        sync.Mutex
	beginTx   int
	commit    int
	rollback  int
	executed  []bindingExec
	failOn    func(query string) error
	rowDriver *fakeBindingRowDriver
	rowDB     *sql.DB
}

func newFakeBindingConnPool(t *testing.T, rowName string) *fakeBindingConnPool {
	t.Helper()
	drv := &fakeBindingRowDriver{rowName: rowName}
	pool := &fakeBindingConnPool{rowDriver: drv}
	pool.rowDB = sql.OpenDB(&fakeBindingRowConnector{drv: drv})
	t.Cleanup(func() { _ = pool.rowDB.Close() })
	return pool
}

func (p *fakeBindingConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, stderrors.New("fakeBindingConnPool: PrepareContext 未实现")
}

func (p *fakeBindingConnPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, stderrors.New("fakeBindingConnPool: QueryContext 未实现（写入路径不应查询）")
}

func (p *fakeBindingConnPool) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return p.rowDB.QueryRowContext(ctx, query, args...)
}

func (p *fakeBindingConnPool) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	return p.record(query, args)
}

func (p *fakeBindingConnPool) BeginTx(context.Context, *sql.TxOptions) (gorm.ConnPool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.beginTx++
	return &fakeBindingConnTx{pool: p}, nil
}

func (p *fakeBindingConnPool) record(query string, args []interface{}) (sql.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failOn != nil {
		if err := p.failOn(query); err != nil {
			return nil, err
		}
	}
	p.executed = append(p.executed, bindingExec{SQL: normalizeBindingSQL(query), Args: append([]any(nil), args...)})
	return fakeBindingResult{}, nil
}

func (p *fakeBindingConnPool) state() (executed []bindingExec, beginTx, commit, rollback int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]bindingExec(nil), p.executed...), p.beginTx, p.commit, p.rollback
}

func (p *fakeBindingConnPool) rowQueries() []bindingExec {
	p.rowDriver.mu.Lock()
	defer p.rowDriver.mu.Unlock()
	return append([]bindingExec(nil), p.rowDriver.queries...)
}

type fakeBindingConnTx struct{ pool *fakeBindingConnPool }

func (t *fakeBindingConnTx) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, stderrors.New("fakeBindingConnTx: PrepareContext 未实现")
}
func (t *fakeBindingConnTx) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, stderrors.New("fakeBindingConnTx: QueryContext 未实现")
}
func (t *fakeBindingConnTx) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return t.pool.rowDB.QueryRowContext(ctx, query, args...)
}
func (t *fakeBindingConnTx) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	return t.pool.record(query, args)
}
func (t *fakeBindingConnTx) Commit() error {
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	t.pool.commit++
	return nil
}
func (t *fakeBindingConnTx) Rollback() error {
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	t.pool.rollback++
	return nil
}

// newFakeBindingDB 用内存连接池打开 GORM（禁用默认事务与自动 Ping，不连真实数据库）。
func newFakeBindingDB(t *testing.T, pool *fakeBindingConnPool) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:             pool,
		WithoutReturning: true,
	}), &gorm.Config{
		SkipDefaultTransaction: true,
		DisableAutomaticPing:   true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开内存 GORM 连接失败: %v", err)
	}
	return db
}

func newFakeSpiderServiceForBinding(t *testing.T, pool *fakeBindingConnPool) *SpiderService {
	t.Helper()
	return &SpiderService{db: newFakeBindingDB(t, pool)}
}

func mustBindingArgs(t *testing.T, got bindingExec, want []any) {
	t.Helper()
	if !reflect.DeepEqual(got.Args, want) {
		t.Fatalf("SQL 参数不一致: SQL=%s got=%#v want=%#v", got.SQL, got.Args, want)
	}
}

// mustDeleteTable 断言某条 SQL 是删除指定表。
func mustDeleteTable(t *testing.T, stmt bindingExec, table string) {
	t.Helper()
	want := "DELETE FROM \"" + table + "\""
	if !strings.Contains(stmt.SQL, want) {
		t.Fatalf("期望删除 %s，实际语句: %s", table, stmt.SQL)
	}
}

// TestUpsertPlatformBindingFirstBindDoesNotPurge 对应 docs/11 §二 P1#5 场景①：
// 首次绑定（hadExisting=false）不删任何数据，pending_full_sync 直接落 false（B1 单测 3）。
func TestUpsertPlatformBindingFirstBindDoesNotPurge(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "") // 查不到旧绑定 → 首次绑定
	svc := newFakeSpiderServiceForBinding(t, pool)
	pending, purge := platformBindingMode(spiderpkg.LuoGu) // false, true

	changed, hadExisting, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.LuoGu, "12345", pending, purge)
	if err != nil {
		t.Fatalf("upsertPlatformBinding() error = %v", err)
	}
	if !changed || hadExisting {
		t.Fatalf("(changed,hadExisting) = (%v,%v), want (true,false)", changed, hadExisting)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界 = begin:%d commit:%d rollback:%d, want 1/1/0", beginTx, commit, rollback)
	}
	// 首次绑定也会重置一次同步状态（changed=true），但绝不清理任何业务数据。
	if len(executed) != 2 {
		t.Fatalf("首次绑定应执行 Upsert + 同步状态重置 2 条语句，实际 %d 条: %+v", len(executed), executed)
	}
	if !strings.Contains(executed[0].SQL, "INSERT INTO platforms") {
		t.Fatalf("首条执行应为绑定 Upsert: %s", executed[0].SQL)
	}
	mustBindingArgs(t, executed[0], []any{int64(7), spiderpkg.LuoGu, "12345"})
	if !strings.Contains(executed[1].SQL, "INSERT INTO spider_sync_statuses") {
		t.Fatalf("executed[1] 应为同步状态重置: %s", executed[1].SQL)
	}
	// 参数：user, platform, mode, pending(=false), changed×9(=true)。
	wantStatusArgs := []any{int64(7), spiderpkg.LuoGu, "plugin", false,
		true, true, true, true, true, true, true, true, true}
	mustBindingArgs(t, executed[1], wantStatusArgs)
	for _, stmt := range executed {
		if strings.Contains(strings.ToUpper(stmt.SQL), "DELETE") {
			t.Fatalf("首次绑定不得删除任何数据: %s", stmt.SQL)
		}
	}
	rows := pool.rowQueries()
	if len(rows) != 1 || !strings.Contains(rows[0].SQL, "FOR UPDATE") {
		t.Fatalf("绑定事务必须先 SELECT ... FOR UPDATE 行锁判定: %+v", rows)
	}
}

// TestUpsertPlatformBindingSameUsernameDoesNotPurge 对应 docs/11 §二 P1#5 场景②：
// 同名重复保存（changed=false）不删任何数据、不重置同步状态，pending 由 SQL 的 AND 语义自动洗脏标。
func TestUpsertPlatformBindingSameUsernameDoesNotPurge(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "Tourist")
	svc := newFakeSpiderServiceForBinding(t, pool)
	pending, purge := platformBindingMode(spiderpkg.CodeForces) // true, false

	changed, hadExisting, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.CodeForces, "tourist", pending, purge)
	if err != nil {
		t.Fatalf("upsertPlatformBinding() error = %v", err)
	}
	if changed || !hadExisting {
		t.Fatalf("(changed,hadExisting) = (%v,%v), want (false,true)", changed, hadExisting)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界 = begin:%d commit:%d rollback:%d, want 1/1/0", beginTx, commit, rollback)
	}
	// 同名保存：绑定 Upsert + 同步状态重置（changed=false，保留进度/断点）。
	if len(executed) != 2 {
		t.Fatalf("同名保存应执行 Upsert + 同步状态重置 2 条语句，实际 %d 条: %+v", len(executed), executed)
	}
	for _, stmt := range executed {
		if strings.Contains(strings.ToUpper(stmt.SQL), "DELETE") {
			t.Fatalf("同名保存不得删除任何数据: %s", stmt.SQL)
		}
	}
	if !strings.Contains(executed[1].SQL, "spider_sync_statuses.pending_full_sync AND EXCLUDED.pending_full_sync") {
		t.Fatalf("同名保存必须用 AND 语义清洗历史脏标: %s", executed[1].SQL)
	}
	wantStatusArgs := []any{int64(7), spiderpkg.CodeForces, "server", true,
		false, false, false, false, false, false, false, false, false}
	mustBindingArgs(t, executed[1], wantStatusArgs)
}

// TestUpsertPlatformBindingRebindPurgesFiveTables 对应 docs/11 §二 P1#5 场景③：
// 换绑新号（hadExisting=true && changed=true）在同一事务内清理 5 张业务表、重置同步状态，
// 并由同步状态机 SQL 的 CASE 清空 head_submit_id。
func TestUpsertPlatformBindingRebindPurgesFiveTables(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "oldluogu")
	svc := newFakeSpiderServiceForBinding(t, pool)
	pending, purge := platformBindingMode(spiderpkg.LuoGu) // false, true

	changed, hadExisting, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.LuoGu, "54321", pending, purge)
	if err != nil {
		t.Fatalf("upsertPlatformBinding() error = %v", err)
	}
	if !changed || !hadExisting {
		t.Fatalf("(changed,hadExisting) = (%v,%v), want (true,true)", changed, hadExisting)
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 1 || rollback != 0 {
		t.Fatalf("事务边界 = begin:%d commit:%d rollback:%d, want 1/1/0", beginTx, commit, rollback)
	}
	// 1 条 Upsert + 1 条同步状态重置 + 5 条业务数据清理 + 3 条插件同步数据清理（审计/回执/授权）
	if len(executed) != 10 {
		t.Fatalf("换绑事务应执行 10 条语句，实际 %d 条: %+v", len(executed), executed)
	}
	if !strings.Contains(executed[0].SQL, "INSERT INTO platforms") {
		t.Fatalf("executed[0] 应为绑定 Upsert: %s", executed[0].SQL)
	}
	mustBindingArgs(t, executed[0], []any{int64(7), spiderpkg.LuoGu, "54321"})
	if !strings.Contains(executed[1].SQL, "INSERT INTO spider_sync_statuses") {
		t.Fatalf("executed[1] 应为同步状态重置: %s", executed[1].SQL)
	}
	if !strings.Contains(executed[1].SQL, "head_submit_id = CASE WHEN") {
		t.Fatalf("换号必须清空 head_submit_id: %s", executed[1].SQL)
	}
	wantStatusArgs := []any{int64(7), spiderpkg.LuoGu, "plugin", false,
		true, true, true, true, true, true, true, true, true}
	mustBindingArgs(t, executed[1], wantStatusArgs)
	wantTables := []string{"submit_logs", "user_solved_problems", "user_platform_stats", "user_platform_daily_stats", "contest_participations"}
	for i, table := range wantTables {
		stmt := executed[2+i]
		mustDeleteTable(t, stmt, table)
		mustBindingArgs(t, stmt, []any{int64(7), spiderpkg.LuoGu})
	}
	if !strings.Contains(executed[6].SQL, `contest_ref_id IN (SELECT "id" FROM "contests" WHERE platform = $2)`) {
		t.Fatalf("contest_participations 必须经 contests.platform 关联删除: %s", executed[6].SQL)
	}
	// 阶段 2 插件同步数据：分页回执（经审计子查询关联）、审计、插件授权。
	for i, table := range []string{"client_sync_page_receipts", "client_sync_audits", "plugin_authorizations"} {
		mustDeleteTable(t, executed[7+i], table)
	}
}

// TestUpsertPlatformBindingRebindKeepsDataForServerSyncPlatform：
// 有服务端抓取能力的平台换号不清理旧数据（由全量抓取事务内替换，抓取失败不丢历史）。
func TestUpsertPlatformBindingRebindKeepsDataForServerSyncPlatform(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "oldtourist")
	svc := newFakeSpiderServiceForBinding(t, pool)
	pending, purge := platformBindingMode(spiderpkg.CodeForces) // true, false

	changed, hadExisting, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.CodeForces, "newtourist", pending, purge)
	if err != nil {
		t.Fatalf("upsertPlatformBinding() error = %v", err)
	}
	if !changed || !hadExisting {
		t.Fatalf("(changed,hadExisting) = (%v,%v), want (true,true)", changed, hadExisting)
	}
	executed, _, commit, _ := pool.state()
	if commit != 1 {
		t.Fatalf("commit = %d, want 1", commit)
	}
	if len(executed) != 2 {
		t.Fatalf("服务端平台换号应只执行 Upsert + 同步状态重置，实际 %d 条: %+v", len(executed), executed)
	}
	wantStatusArgs := []any{int64(7), spiderpkg.CodeForces, "server", true,
		true, true, true, true, true, true, true, true, true}
	mustBindingArgs(t, executed[1], wantStatusArgs)
	for _, stmt := range executed {
		if strings.Contains(strings.ToUpper(stmt.SQL), "DELETE") {
			t.Fatalf("服务端平台换号不得在绑定事务内删旧数据: %s", stmt.SQL)
		}
	}
}

// TestUpsertPlatformBindingPurgeFailureRollsBack：清理任一表失败必须整笔回滚（旧绑定与旧数据都不丢）。
func TestUpsertPlatformBindingPurgeFailureRollsBack(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "oldluogu")
	pool.failOn = func(query string) error {
		if strings.Contains(query, "user_platform_daily_stats") {
			return stderrors.New("simulated delete failure")
		}
		return nil
	}
	svc := newFakeSpiderServiceForBinding(t, pool)
	pending, purge := platformBindingMode(spiderpkg.LuoGu)

	if _, _, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.LuoGu, "54321", pending, purge); err == nil {
		t.Fatal("清理失败时 upsertPlatformBinding() error = nil, want error")
	}

	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 0 || rollback != 1 {
		t.Fatalf("事务边界 = begin:%d commit:%d rollback:%d, want 1/0/1", beginTx, commit, rollback)
	}
	if len(executed) != 5 {
		t.Fatalf("失败前应已执行 Upsert+状态重置+3 条清理，实际 %d 条: %+v", len(executed), executed)
	}
}

// TestUpsertPlatformBindingSelectFailureRollsBack：行锁查询失败时不得继续写绑定。
func TestUpsertPlatformBindingSelectFailureRollsBack(t *testing.T) {
	registerServiceTestProviders()
	pool := newFakeBindingConnPool(t, "")
	pool.rowDriver.nextErr = stderrors.New("simulated row scan failure")
	svc := newFakeSpiderServiceForBinding(t, pool)

	if _, _, err := svc.upsertPlatformBinding(context.Background(), 7, spiderpkg.CodeForces, "tourist", true, false); err == nil {
		t.Fatal("行锁查询失败时 upsertPlatformBinding() error = nil, want error")
	}
	executed, beginTx, commit, rollback := pool.state()
	if beginTx != 1 || commit != 0 || rollback != 1 {
		t.Fatalf("事务边界 = begin:%d commit:%d rollback:%d, want 1/0/1", beginTx, commit, rollback)
	}
	if len(executed) != 0 {
		t.Fatalf("行锁查询失败不得继续写绑定，实际执行: %+v", executed)
	}
}

// TestPurgeUserPlatformDataTxClearsFiveTables 锁死公共清理函数的 5 表口径（B5）。
func TestPurgeUserPlatformDataTxClearsFiveTables(t *testing.T) {
	pool := newFakeBindingConnPool(t, "")
	db := newFakeBindingDB(t, pool)

	err := db.Transaction(func(tx *gorm.DB) error {
		return purgeUserPlatformDataTx(tx, 7, spiderpkg.LuoGu)
	})
	if err != nil {
		t.Fatalf("purgeUserPlatformDataTx() error = %v", err)
	}

	executed, _, commit, _ := pool.state()
	if commit != 1 {
		t.Fatalf("commit = %d, want 1", commit)
	}
	if len(executed) != 8 {
		t.Fatalf("清理函数应执行 8 条 DELETE（5 业务表 + 3 插件同步表），实际 %d 条: %+v", len(executed), executed)
	}
	wantTables := []string{"submit_logs", "user_solved_problems", "user_platform_stats", "user_platform_daily_stats", "contest_participations", "client_sync_page_receipts", "client_sync_audits", "plugin_authorizations"}
	for i, table := range wantTables {
		mustDeleteTable(t, executed[i], table)
		wantArgs := []any{int64(7), spiderpkg.LuoGu}
		mustBindingArgs(t, executed[i], wantArgs)
	}
}
