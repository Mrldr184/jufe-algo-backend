package migrate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// stubDriver 只用于拿到一个非 nil 的 *sql.DB：sql.Open 是惰性的，不会真正建立连接，
// 任何真实查询都会返回这里的错误，因此本文件的用例完全离线，不依赖 PostgreSQL。
type stubDriver struct{}

func (stubDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("stub driver: connection is never opened in unit tests")
}

var registerStubOnce sync.Once

func newStubDB(t *testing.T) *sql.DB {
	t.Helper()
	registerStubOnce.Do(func() {
		sql.Register("juxfe-migrate-stub", stubDriver{})
	})
	db, err := sql.Open("juxfe-migrate-stub", "")
	if err != nil {
		t.Fatalf("open stub db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func validFS() fstest.MapFS {
	return fstest.MapFS{
		"0001_v2_schema.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n")},
	}
}

func TestAssertHasMigrationsRejectsNilFS(t *testing.T) {
	if err := assertHasMigrations(nil); err == nil || !strings.Contains(err.Error(), "nil migration filesystem") {
		t.Fatalf("expected nil filesystem error, got %v", err)
	}
}

func TestAssertHasMigrationsRejectsEmptyFS(t *testing.T) {
	err := assertHasMigrations(fstest.MapFS{})
	if err == nil || !strings.Contains(err.Error(), "contains no *.sql files") {
		t.Fatalf("expected empty migration filesystem error, got %v", err)
	}
}

func TestAssertHasMigrationsAcceptsSQLFile(t *testing.T) {
	if err := assertHasMigrations(validFS()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestInspectQueryCoversProbes 保证 SQL 里的表名清单与 GooseVersionTable / probeBusinessTables 同步，
// 防止日后改清单只改一处导致漂移断言静默失效。
func TestInspectQueryCoversProbes(t *testing.T) {
	if !strings.Contains(inspectPublicTablesSQL, "'"+GooseVersionTable+"'") {
		t.Fatalf("inspect query does not cover version table %q", GooseVersionTable)
	}
	for _, table := range probeBusinessTables {
		if !strings.Contains(inspectPublicTablesSQL, "'"+table+"'") {
			t.Fatalf("inspect query does not cover business table %q", table)
		}
	}
}

func TestRunUpRejectsNilDB(t *testing.T) {
	err := RunUp(context.Background(), nil, fstest.MapFS{})
	if err == nil || !strings.Contains(err.Error(), "nil *sql.DB") {
		t.Fatalf("expected nil db error, got %v", err)
	}
}

// TestRunUpRejectsMissingMigrations 证明迁移文件校验发生在任何数据库访问之前：
// 即使传入的是不可连接的 stub 连接，返回的也是"没有迁移文件"而不是连接错误。
func TestRunUpRejectsMissingMigrations(t *testing.T) {
	err := RunUp(context.Background(), newStubDB(t), fstest.MapFS{})
	if err == nil || !strings.Contains(err.Error(), "contains no *.sql files") {
		t.Fatalf("expected empty migration filesystem error, got %v", err)
	}
}

// TestRunUpReachesSchemaAssertion 证明 nil ctx 不会 panic（内部回落 Background），
// 且带合法迁移文件时确实进入到 public schema 漂移断言（此处以 stub 连接失败收尾）。
func TestRunUpReachesSchemaAssertion(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("RunUp panicked on nil context: %v", r)
		}
	}()
	err := RunUp(nil, newStubDB(t), validFS())
	if err == nil || !strings.Contains(err.Error(), "inspect public schema") {
		t.Fatalf("expected public schema inspection error, got %v", err)
	}
}
