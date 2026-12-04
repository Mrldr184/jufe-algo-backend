//go:build integration

package service

// 认领注册集成测试（默认不参与 CI）：需要真实 PostgreSQL 16。
//
//	JUXFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestClaimRegisterIntegration ./app/user/internal/service
//
// 覆盖：7 位 / 10 位学号认领成功、姓名不符、已认领、名单无此人、班级双外键带出、条目标记 claimed。

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"cwxu-algo/app/common/data/migrate"
	"cwxu-algo/app/user/internal/data/model"
	"cwxu-algo/migrations"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUXFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUXFE_TEST_POSTGRES_DSN 未设置，跳过认领注册集成测试")
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	if err := resetOrgTables(sqlDB); err != nil {
		t.Fatalf("清理测试库失败: %v", err)
	}
	return gdb
}

func resetOrgTables(db *sql.DB) error {
	_, err := db.Exec("TRUNCATE roster_entries, roster_batches, classes, users RESTART IDENTITY CASCADE")
	return err
}

func seedCommittedRoster(t *testing.T, db *gorm.DB, kind, term string, entries []model.RosterEntry) int64 {
	t.Helper()
	batch := model.RosterBatch{
		Kind:        kind,
		Term:        term,
		FileName:    "test.csv",
		UploadedBy:  1,
		TotalRows:   len(entries),
		AddedRows:   len(entries),
		Status:      model.RosterBatchStatusCommitted,
		CommittedAt: ptrTime(time.Now()),
	}
	if err := db.Create(&batch).Error; err != nil {
		t.Fatalf("创建测试批次失败: %v", err)
	}
	for i := range entries {
		entries[i].BatchID = int64(batch.ID)
		entries[i].ClaimStatus = model.RosterClaimPending
		if err := db.Create(&entries[i]).Error; err != nil {
			t.Fatalf("创建测试条目失败: %v", err)
		}
	}
	return int64(batch.ID)
}

func ptrTime(v time.Time) *time.Time { return &v }

func mustCreateClass(t *testing.T, db *gorm.DB, classType, term, name string) *model.Class {
	t.Helper()
	cls := &model.Class{Type: classType, Term: term, Name: name, Status: model.ClassStatusActive}
	if err := db.Create(cls).Error; err != nil {
		t.Fatalf("创建测试班级失败: %v", err)
	}
	return cls
}

func mustSetCurrentTerm(t *testing.T, db *gorm.DB, term string) {
	t.Helper()
	if err := db.Create(&model.SystemConfig{Key: systemConfigOrgCurrentTerm, Value: term}).Error; err != nil {
		t.Fatalf("写入当前学期失败: %v", err)
	}
}

func TestClaimRegisterIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	const term = "2026-1"
	mustSetCurrentTerm(t, db, term)

	adminClass := mustCreateClass(t, db, model.ClassTypeAdmin, term, "软件工程231班")
	electiveClass := mustCreateClass(t, db, model.ClassTypeElective, term, "算法竞赛1班")
	seedCommittedRoster(t, db, model.RosterKindAdmin, term, []model.RosterEntry{
		{RowNo: 2, StudentID7: "0256853", StudentID10: "2202506853", Name: "张三", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
		{RowNo: 3, StudentID7: "0246853", StudentID10: "2202406853", Name: "李四", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
		{RowNo: 4, StudentID7: "0236853", StudentID10: "2202306853", Name: "王五", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
	})
	seedCommittedRoster(t, db, model.RosterKindElective, term, []model.RosterEntry{
		{RowNo: 2, StudentID7: "0256853", StudentID10: "2202506853", Name: "张三", ClassName: "算法竞赛1班"},
	})

	svc := &AuthService{db: db, claimLimiter: newClaimRateLimiter(5, time.Minute)}
	base := func(studentNo, name, username string) *ClaimRegisterRequest {
		return &ClaimRegisterRequest{
			StudentNo:       studentNo,
			Name:            name,
			Username:        username,
			Password:        "pass1234",
			PasswordConfirm: "pass1234",
		}
	}

	// 1) 7 位学号认领成功：双写学号 + 行政班/选班班双外键带出。
	reply7, err := svc.ClaimRegister(ctx, base("0256853", "张三", "zhangsan"), "127.0.0.1")
	if err != nil {
		t.Fatalf("7 位学号认领失败: %v", err)
	}
	if reply7.Code != 0 || reply7.UserID == 0 || !reply7.ClassAssigned || !reply7.ElectiveAssigned {
		t.Fatalf("7 位认领响应异常: %+v", reply7)
	}
	var user7 model.User
	if err := db.Where("id = ?", reply7.UserID).First(&user7).Error; err != nil {
		t.Fatalf("查询 7 位认领用户失败: %v", err)
	}
	if user7.RoleID != 0 || user7.StudentID7OrEmpty() != "0256853" || user7.StudentID10OrEmpty() != "2202506853" {
		t.Fatalf("7 位认领用户字段错误: %+v", user7)
	}
	if user7.ClassIDOrZero() != int64(adminClass.ID) || user7.ElectiveClassIDOrZero() != int64(electiveClass.ID) {
		t.Fatalf("班级外键错误: class=%d elective=%d", user7.ClassIDOrZero(), user7.ElectiveClassIDOrZero())
	}
	var claimed int64
	if err := db.Model(&model.RosterEntry{}).Where("user_id = ? AND claim_status = ?", reply7.UserID, model.RosterClaimClaimed).Count(&claimed).Error; err != nil {
		t.Fatalf("统计 claimed 条目失败: %v", err)
	}
	if claimed != 2 {
		t.Fatalf("claim 条目数 = %d, want 2（admin + elective）", claimed)
	}

	// 2) 10 位学号认领成功（同一批名单，另一种格式）。
	reply10, err := svc.ClaimRegister(ctx, base("2202406853", "李四", "lisi"), "127.0.0.2")
	if err != nil {
		t.Fatalf("10 位学号认领失败: %v", err)
	}
	var user10 model.User
	if err := db.Where("id = ?", reply10.UserID).First(&user10).Error; err != nil {
		t.Fatalf("查询 10 位认领用户失败: %v", err)
	}
	if user10.StudentID7OrEmpty() != "0246853" || user10.StudentID10OrEmpty() != "2202406853" {
		t.Fatalf("10 位认领用户学号错误: %+v", user10)
	}

	// 3) 姓名不符 → 400。
	if _, err := svc.ClaimRegister(ctx, base("0236853", "赵六", "wangwu-wrong"), "127.0.0.3"); kerrors.Code(err) != 400 {
		t.Fatalf("姓名不符 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
	// 4) 已认领 → 409。
	if _, err := svc.ClaimRegister(ctx, base("0256853", "张三", "zhangsan2"), "127.0.0.4"); kerrors.Code(err) != 409 {
		t.Fatalf("重复认领 code = %d, want 409 (err=%v)", kerrors.Code(err), err)
	}
	// 5) 名单无此人 → 400。
	if _, err := svc.ClaimRegister(ctx, base("0299999", "无名", "nobody"), "127.0.0.5"); kerrors.Code(err) != 400 {
		t.Fatalf("名单外学号 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
	// 6) 用户名占用 → 409（换一个名单内学生）。
	if _, err := svc.ClaimRegister(ctx, base("0236853", "王五", "zhangsan"), "127.0.0.6"); kerrors.Code(err) != 409 {
		t.Fatalf("用户名占用 code = %d, want 409 (err=%v)", kerrors.Code(err), err)
	}
}
