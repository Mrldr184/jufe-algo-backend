//go:build integration

package service

// 集成测试公共入口（v1）。
//
// 环境事实：单元测试/集成测试共用一次性 PG16 容器 jufe-pg-v1-rehearsal（127.0.0.1:15433/algo），
// 该库是**共享一次性容器**：openIntegrationDB 会 DROP/CREATE public schema 后重新跑 v1 基线迁移，
// 因此整套 integration 必须串行执行（跨包也要串行）：
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" //	  go test -p 1 -tags=integration ./...
//
// 硬护栏：DSN 的 host:port 必须是 127.0.0.1:15433 或 localhost:15433，否则直接 t.Fatal 拒绝，
// 防止把真库/生产 DSN 传进来时被 DROP SCHEMA 清库。测试内不要重复 DROP，统一走 openIntegrationDB。

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"testing"
	"time"

	"jufe-algo/app/common/data/migrate"
	"jufe-algo/app/user/internal/data/model"
	"jufe-algo/migrations"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	integrationAllowedHost = "127.0.0.1"
	integrationAllowedPort = "15433"
)

// openIntegrationDB 连接一次性测试库、重建 public schema 并跑 v1 基线迁移。
func openIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过集成测试")
	}
	assertDestructiveTestDSN(t, dsn)
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := resetIntegrationSchema(sqlDB); err != nil {
		t.Fatalf("重建测试库 schema 失败: %v", err)
	}
	if err := migrate.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	return gdb
}

// assertDestructiveTestDSN 硬护栏：只允许对 127.0.0.1:15433 / localhost:15433 的一次性容器做破坏性重置。
func assertDestructiveTestDSN(t *testing.T, dsn string) {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("JUFE_TEST_POSTGRES_DSN 不是合法 URL: %v", err)
	}
	host, port := parsed.Hostname(), parsed.Port()
	hostOK := host == integrationAllowedHost || host == "localhost"
	if !hostOK || port != integrationAllowedPort {
		t.Fatalf("拒绝执行 DROP SCHEMA：JUFE_TEST_POSTGRES_DSN 必须指向一次性测试容器 %s:%s（或 localhost:%s），实际 host=%q port=%q；禁止对真库/生产库跑破坏性集成测试",
			integrationAllowedHost, integrationAllowedPort, integrationAllowedPort, host, port)
	}
}

// resetIntegrationSchema 清空并重建 public schema（只允许在受护栏保护的一次性库调用）。
func resetIntegrationSchema(db *sql.DB) error {
	_, err := db.Exec("DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public;")
	return err
}

func ptrTime(v time.Time) *time.Time { return &v }

// mustCreateClass 直接建一个 active 班级（v1 无学期）。
func mustCreateClass(t *testing.T, db *gorm.DB, classType, name string) *model.Class {
	t.Helper()
	cls := &model.Class{Type: classType, Name: name, Status: model.ClassStatusActive}
	if err := db.Create(cls).Error; err != nil {
		t.Fatalf("创建测试班级 %s 失败: %v", name, err)
	}
	return cls
}

// seedCommittedRoster 直接落一条 committed 批次及其条目（模拟历史导入；v1 无学期）。
func seedCommittedRoster(t *testing.T, db *gorm.DB, kind string, committedAt time.Time, entries []model.RosterEntry) int64 {
	t.Helper()
	if committedAt.IsZero() {
		committedAt = time.Now()
	}
	batch := model.RosterBatch{
		Kind:        kind,
		FileName:    "seed.csv",
		UploadedBy:  1,
		TotalRows:   len(entries),
		AddedRows:   len(entries),
		Status:      model.RosterBatchStatusCommitted,
		CommittedAt: ptrTime(committedAt),
		DiffJSON:    []byte(`{"addedRows":[],"updatedRows":[]}`),
	}
	if err := db.Create(&batch).Error; err != nil {
		t.Fatalf("创建测试批次失败: %v", err)
	}
	for i := range entries {
		entries[i].Kind = kind
		entries[i].BatchID = int64(batch.ID)
		entries[i].ClaimStatus = model.RosterClaimPending
		entries[i].CommittedAt = ptrTime(committedAt)
		if len(entries[i].Errors) == 0 {
			entries[i].Errors = []byte("[]")
		}
		if len(entries[i].SourceRow) == 0 {
			entries[i].SourceRow = []byte("{}")
		}
		if err := db.Create(&entries[i]).Error; err != nil {
			t.Fatalf("创建测试条目失败: %v", err)
		}
	}
	return int64(batch.ID)
}

// mustCreateStudentUser 建一个带单列学号的学生账号，用于认领/名单提交后的 users.class_id 断言。
func mustCreateStudentUser(t *testing.T, db *gorm.DB, username, name, studentID string) *model.User {
	t.Helper()
	var studentIDPtr *string
	if studentID != "" {
		studentIDPtr = &studentID
	}
	user := &model.User{
		Username:  username,
		Password:  "x",
		Name:      name,
		RoleID:    0,
		Status:    UserStatusActive,
		StudentID: studentIDPtr,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("创建测试学生 %s 失败: %v", username, err)
	}
	return user
}
