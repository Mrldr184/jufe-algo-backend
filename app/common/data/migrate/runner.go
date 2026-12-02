// Package migrate 提供基于 database/sql 的 PostgreSQL 版本化迁移执行器。
//
// 设计要点：
//   - 使用独占连接持有会话级 advisory lock，多实例同时启动时只会有一个实例执行迁移；
//   - 已执行版本记录在 schema_migrations 表，按文件名升序执行 *.up.sql；
//   - 每个未执行版本在单个事务内执行，失败回滚并返回带版本号的错误。
package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

const (
	// AdvisoryLockKey 是迁移执行器的咨询锁 key（经 hashtext 转为锁 ID）。
	AdvisoryLockKey = "juxfe_algo_migrations"

	upSuffix = ".up.sql"

	createSchemaMigrationsSQL = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    TEXT        PRIMARY KEY,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

	acquireLockSQL   = `SELECT pg_advisory_lock(hashtext($1))`
	releaseLockSQL   = `SELECT pg_advisory_unlock(hashtext($1))`
	listAppliedSQL   = `SELECT version FROM schema_migrations`
	insertVersionSQL = `INSERT INTO schema_migrations (version) VALUES ($1)`
)

// MigrationFile 描述一个 up 迁移文件。
type MigrationFile struct {
	// Version 是去掉 .up.sql 后缀的文件名，例如 0001_v2_schema。
	Version string
	// Path 是该文件在 fsys 中的名字。
	Path string
}

// ParseVersion 从迁移文件名解析版本号，仅接受 *.up.sql；否则返回 false。
func ParseVersion(name string) (string, bool) {
	if !strings.HasSuffix(name, upSuffix) {
		return "", false
	}
	version := strings.TrimSuffix(name, upSuffix)
	if version == "" {
		return "", false
	}
	return version, true
}

// ListUpMigrations 列出 fsys 根目录下全部 *.up.sql 迁移，按版本号升序返回（不排除已应用版本）。
func ListUpMigrations(fsys fs.FS) ([]MigrationFile, error) {
	names, err := fs.Glob(fsys, "*"+upSuffix)
	if err != nil {
		return nil, fmt.Errorf("migrate: list migrations: %w", err)
	}
	files := make([]MigrationFile, 0, len(names))
	for _, name := range names {
		version, ok := ParseVersion(name)
		if !ok {
			continue
		}
		files = append(files, MigrationFile{Version: version, Path: name})
	}
	SortMigrations(files)
	return files, nil
}

// SortMigrations 按版本号升序排序，版本号相同时按文件路径排序。
func SortMigrations(files []MigrationFile) {
	sort.Slice(files, func(i, j int) bool {
		if files[i].Version != files[j].Version {
			return files[i].Version < files[j].Version
		}
		return files[i].Path < files[j].Path
	})
}

// PlanMigrations 过滤掉已应用版本，返回尚待执行的迁移（按版本号升序）。
func PlanMigrations(fsys fs.FS, applied map[string]bool) ([]MigrationFile, error) {
	files, err := ListUpMigrations(fsys)
	if err != nil {
		return nil, err
	}
	pending := make([]MigrationFile, 0, len(files))
	for _, file := range files {
		if applied[file.Version] {
			continue
		}
		pending = append(pending, file)
	}
	return pending, nil
}

// RunUp 在 PostgreSQL 上按版本顺序执行 fsys 中尚未应用的 *.up.sql 迁移。
//
// 执行过程会持有 pg_advisory_lock，且加锁、建表、执行迁移与解锁必须落在同一个
// 独占连接上，否则 session 级锁会失效。
func RunUp(sqlDB *sql.DB, fsys fs.FS) error {
	ctx := context.Background()

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: acquire dedicated connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, acquireLockSQL, AdvisoryLockKey); err != nil {
		return fmt.Errorf("migrate: acquire advisory lock: %w", err)
	}
	// 解锁必须使用同一连接；连接断开时 PostgreSQL 也会随会话结束自动释放该锁。
	defer func() { _, _ = conn.ExecContext(ctx, releaseLockSQL, AdvisoryLockKey) }()

	if _, err := conn.ExecContext(ctx, createSchemaMigrationsSQL); err != nil {
		return fmt.Errorf("migrate: create schema_migrations: %w", err)
	}

	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return err
	}

	pending, err := PlanMigrations(fsys, applied)
	if err != nil {
		return err
	}

	for _, file := range pending {
		if err := applyMigration(ctx, conn, fsys, file); err != nil {
			return err
		}
	}
	return nil
}

// appliedVersions 读取 schema_migrations 中已记录的版本集合。
func appliedVersions(ctx context.Context, conn *sql.Conn) (map[string]bool, error) {
	rows, err := conn.QueryContext(ctx, listAppliedSQL)
	if err != nil {
		return nil, fmt.Errorf("migrate: read schema_migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	applied := make(map[string]bool)
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("migrate: scan schema_migrations: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: iterate schema_migrations: %w", err)
	}
	return applied, nil
}

// applyMigration 在单个事务内执行一个迁移文件并写入版本记录，失败回滚。
func applyMigration(ctx context.Context, conn *sql.Conn, fsys fs.FS, file MigrationFile) (err error) {
	body, err := fs.ReadFile(fsys, file.Path)
	if err != nil {
		return fmt.Errorf("migrate: read %s: %w", file.Path, err)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: begin transaction for version %s: %w", file.Version, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// 迁移文件可能包含多条语句与 DO 块；无参数 Exec 走简单查询协议，可整体执行。
	if _, err = tx.ExecContext(ctx, string(body)); err != nil {
		return fmt.Errorf("migrate: apply version %s: %w", file.Version, err)
	}
	if _, err = tx.ExecContext(ctx, insertVersionSQL, file.Version); err != nil {
		return fmt.Errorf("migrate: record version %s: %w", file.Version, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("migrate: commit version %s: %w", file.Version, err)
	}
	return nil
}
