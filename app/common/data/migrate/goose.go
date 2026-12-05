// Package migrate 封装 pressly/goose/v3，负责 PostgreSQL 的版本化迁移执行与 schema 校验。
//
// 设计要点（C0 发布时迁移；15 决策 11 / §8，18 D9）：
//   - 迁移只在发布窗口由 ./jufe-algo -migrate 一次性执行（RunPublishMigration）；
//     服务启动只调用 CheckV1Schema 校验版本 + 结构签名，不再自动 RunUp（A4 复核建议 3）；
//   - 全站使用单一 PostgreSQL 库，迁移文件由 migrations 包 embed 后传入；
//   - 版本记录在 goose 的 goose_db_version 表，SQL 文件是唯一真相源；v1 空库基线只剩
//     0001_v1_baseline.sql（version=1），版本口径详见 schema.go；
//   - 迁移前做「可迁移库」断言：只允许空库、受管空库、已恰为 v1 的库；旧库（已应用 1..11）
//     的 version=1 与 v1 基线同号，会被版本 + 结构签名断言明确拒绝，绝不静默跳过；
//   - 多实例同时执行时由 goose 的 PostgreSQL 会话级咨询锁串行化（只允许一个实例执行）。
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

// RunUp 在给定连接上执行全部未应用的 up 迁移，返回后数据库结构即为最新版本。
//
// 调用约定（C0 起）：发布窗口由 cmd/server 的 -migrate 分支经 RunPublishMigration 调用；
// 单元/集成测试在空库或已迁移库上直接调用。业务代码内禁止调用（服务启动只校验 schema）。
//
// 迁移本身带 PostgreSQL 会话级咨询锁，多实例并发执行时只有抢到锁的实例执行迁移。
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

// assertCleanOrManagedDB 阻止在非受管 / 旧结构 / 脏库上执行迁移。
//
// 允许且仅允许三种可迁移状态：
//  1. 全新空库：public schema 没有任何表；
//  2. 受管空库：goose_db_version 已存在，但没有任何已应用的非 0 迁移（首次迁移失败后
//     goose 留下 (0,true) 哨兵，可安全重试；此时 public schema 不得有业务表）；
//  3. 已迁移到 v1 的库：版本记录恰为 0 哨兵 + version=1，且 v1 结构签名成立
//     （重复执行 -migrate 时 goose 为 no-op，保持幂等，见 18 §6 C0）。
//
// 其它状态一律返回明确错误，尤其是「已应用 1..11 的旧库」：它的 version=1 与 v1 基线同号，
// 只交给 goose 会静默 no-op（A4 复核建议 3），因此必须在这里用版本 + 签名兜底。
func assertCleanOrManagedDB(ctx context.Context, sqlDB *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	exists, rows, err := readGooseVersionRows(ctx, sqlDB)
	if err != nil {
		return err
	}

	if !exists {
		names, err := listPublicTables(ctx, sqlDB)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return nil
		}
		return fmt.Errorf(
			"migrate: 拒绝在非受管数据库上执行迁移：public schema 已存在表 [%s]，但缺少 %s 版本表；"+
				"请确认连接的是新建的空库（发布脚本 deploy/scripts/rebuild-db-v1.sh 会先改名旧库再建空库）",
			strings.Join(names, ", "), GooseVersionTable,
		)
	}

	appliedNonZero := 0
	for _, row := range rows {
		if row.Applied && row.Version != 0 {
			appliedNonZero++
		}
	}
	if appliedNonZero == 0 {
		// 受管空库：只允许版本表里没有非 0 行，且四周没有业务表。
		for _, row := range rows {
			if row.Version > 0 {
				return fmt.Errorf(
					"migrate: %s 存在非 0 版本行（version=%d, applied=%t）却没有已应用迁移，版本状态不明，拒绝自动迁移",
					GooseVersionTable, row.Version, row.Applied,
				)
			}
		}
		names, err := listPublicTables(ctx, sqlDB)
		if err != nil {
			return err
		}
		business := make([]string, 0, len(names))
		for _, name := range names {
			if name != GooseVersionTable {
				business = append(business, name)
			}
		}
		if len(business) > 0 {
			return fmt.Errorf(
				"migrate: 版本表 %s 只有 0 哨兵行，但 public schema 已存在业务表 [%s]；版本记录与结构不一致（脏库），拒绝自动迁移。"+
					"请按 DEPLOYMENT.md 停服后用 deploy/scripts/rebuild-db-v1.sh 重建空库",
				GooseVersionTable, strings.Join(business, ", "),
			)
		}
		return nil
	}

	// 已有已应用迁移：只有「恰为 v1」才允许幂等重跑；旧库 / 同名同号库用版本 + 签名明确拒绝。
	if err := evaluateGooseVersionRows(rows); err != nil {
		return err
	}
	probe, err := probeV1Signature(ctx, sqlDB)
	if err != nil {
		return err
	}
	return evaluateV1Signature(probe)
}
