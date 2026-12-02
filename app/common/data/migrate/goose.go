// Package migrate 封装 pressly/goose/v3，负责 PostgreSQL 的版本化迁移执行。
//
// 设计要点（第 1A 批 3A.2）：
//   - 全站使用单一 PostgreSQL 库 algo，迁移文件由 migrations 包 embed 后传入；
//   - 版本记录在 goose 的 goose_db_version 表，SQL 文件是唯一真相源；
//   - 迁移前做「非受管库」漂移断言：表结构与版本表不一致时立即中止，避免
//     CREATE TABLE IF NOT EXISTS 在别人的库上静默"成功"；
//   - 多实例同时启动时由 goose 的 PostgreSQL 会话级咨询锁串行化（只允许一个实例执行）。
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// GooseVersionTable 是 goose 记录已应用迁移版本的表名（直接引用 goose 的默认值，避免两处漂移）。
const GooseVersionTable = goose.DefaultTablename

// probeBusinessTables 是「必须由 goose 托管」的代表性业务表。
// 若它们已存在却没有版本表，说明连到了非受管的旧库，直接中止而不是静默跳过建表。
var probeBusinessTables = []string{"users", "submit_logs", "platforms", "contests"}

// inspectPublicTablesSQL 一次性取回 public schema 下的版本表与代表性业务表。
//
// 注意：IN 列表必须与 GooseVersionTable、probeBusinessTables 保持一致；
// goose_test.go 的 TestInspectQueryCoversProbes 会在三者不一致时立即失败。
// 使用字面量 IN 列表而非数组参数，避免依赖具体 database/sql 驱动的数组编码。
const inspectPublicTablesSQL = `
SELECT table_name
  FROM information_schema.tables
 WHERE table_schema = 'public'
   AND table_name IN ('goose_db_version', 'users', 'submit_logs', 'platforms', 'contests')`

// RunUp 在给定连接上执行全部未应用的 up 迁移，返回后数据库结构即为最新版本。
//
// 调用约定：由 cmd/server 在初始化唯一 *gorm.DB 之后调用一次：
//
//	migrate.RunUp(ctx, sqlDB, migrations.FS)
//
// 迁移本身带 PostgreSQL 会话级咨询锁，多实例并发启动时只有抢到锁的实例执行迁移。
func RunUp(ctx context.Context, sqlDB *sql.DB, fsys fs.FS) error {
	if sqlDB == nil {
		return errors.New("migrate: nil *sql.DB")
	}
	if err := assertHasMigrations(fsys); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := assertCleanOrManagedDB(ctx, sqlDB); err != nil {
		return err
	}

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("migrate: create pg session locker: %w", err)
	}
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		sqlDB,
		fsys,
		goose.WithSessionLocker(locker),
		// 不在全局注册表登记 provider：进程内多次构造（例如单测）不会相互冲突。
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("migrate: create goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrate: apply up migrations: %w", err)
	}
	return nil
}

// assertHasMigrations 校验迁移文件系统非空且可枚举，避免"库连上了但一个迁移都没跑"的假成功。
func assertHasMigrations(fsys fs.FS) error {
	if fsys == nil {
		return errors.New("migrate: nil migration filesystem")
	}
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("migrate: list migration files: %w", err)
	}
	if len(names) == 0 {
		return fmt.Errorf("migrate: migration filesystem (%T) contains no *.sql files", fsys)
	}
	return nil
}

// assertCleanOrManagedDB 阻止在非受管库上执行迁移。
//
// 判定口径：public schema 存在 goose_db_version 视为受管库（交给 goose 判断版本）；
// 否则若已存在任一代表性业务表，说明这是 0B 旧结构或人工建过表的库，
// 直接返回明确错误让人工确认，而不是在旧表上"静默成功"。
func assertCleanOrManagedDB(ctx context.Context, sqlDB *sql.DB) error {
	rows, err := sqlDB.QueryContext(ctx, inspectPublicTablesSQL)
	if err != nil {
		return fmt.Errorf("migrate: inspect public schema: %w", err)
	}
	defer func() { _ = rows.Close() }()

	existing := make(map[string]bool, len(probeBusinessTables)+1)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("migrate: scan public schema: %w", err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrate: iterate public schema: %w", err)
	}
	if existing[GooseVersionTable] {
		return nil
	}

	found := make([]string, 0, len(probeBusinessTables))
	for _, table := range probeBusinessTables {
		if existing[table] {
			found = append(found, table)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf(
		"migrate: 拒绝在非受管数据库上执行迁移：public schema 已存在业务表 [%s]，但缺少 %s 版本表；"+
			"请确认连接的是新建的空库 algo，或在人工核对后清理旧表再启动",
		strings.Join(found, ", "), GooseVersionTable,
	)
}
