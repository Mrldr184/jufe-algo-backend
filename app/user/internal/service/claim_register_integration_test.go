//go:build integration

package service

// 认领注册集成测试（默认不参与 CI）：真实 PostgreSQL 16 + v1 基线。
// 覆盖：7/10 位学号归一与认领、按「最近一条 committed」匹配、姓名不符、已认领、名单无此人、
// 班级双外键、条目标记 claimed、单列 student_id + 生成列 student_id_7、教师/管理员无学号场景安全。
//
// 运行（共享一次性容器，必须串行）：
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" //	  go test -p 1 -tags=integration -run TestClaimRegister ./app/user/internal/service

import (
	"context"
	"testing"
	"time"

	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func claimBaseRequest(studentNo, name, username string) *ClaimRegisterRequest {
	return &ClaimRegisterRequest{
		StudentNo:       studentNo,
		Name:            name,
		Username:        username,
		Password:        "pass1234",
		PasswordConfirm: "pass1234",
	}
}

func TestClaimRegisterIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()

	adminClass := mustCreateClass(t, db, model.ClassTypeAdmin, "软件工程231班")
	electiveClass := mustCreateClass(t, db, model.ClassTypeElective, "算法竞赛1班")
	committedAt := time.Now().Add(-time.Hour)
	seedCommittedRoster(t, db, model.RosterKindAdmin, committedAt, []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
		{RowNo: 3, StudentID: "2202406853", Name: "李四", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
		{RowNo: 4, StudentID: "2202306853", Name: "王五", College: "计算机学院", Major: "软件工程", ClassName: "软件工程231班"},
	})
	seedCommittedRoster(t, db, model.RosterKindElective, committedAt, []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "算法竞赛1班"},
	})

	svc := &AuthService{db: db, claimLimiter: newClaimRateLimiter(5, time.Minute)}

	// 1) 7 位学号认领成功：归一成 10 位写单列，7 位由 DB 生成列派生；行政班/选班班双外键带出。
	reply7, err := svc.ClaimRegister(ctx, claimBaseRequest("0256853", "张三", "zhangsan"), "127.0.0.1")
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
	if user7.RoleID != 0 || user7.StudentIDOrEmpty() != "2202506853" || user7.StudentID7OrEmpty() != "0256853" {
		t.Fatalf("7 位认领用户学号字段错误: student_id=%q student_id_7=%q", user7.StudentIDOrEmpty(), user7.StudentID7OrEmpty())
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

	// 2) 10 位学号认领成功（同一批名单，另一种输入格式）。
	reply10, err := svc.ClaimRegister(ctx, claimBaseRequest("2202406853", "李四", "lisi"), "127.0.0.2")
	if err != nil {
		t.Fatalf("10 位学号认领失败: %v", err)
	}
	var user10 model.User
	if err := db.Where("id = ?", reply10.UserID).First(&user10).Error; err != nil {
		t.Fatalf("查询 10 位认领用户失败: %v", err)
	}
	if user10.StudentIDOrEmpty() != "2202406853" || user10.StudentID7OrEmpty() != "0246853" {
		t.Fatalf("10 位认领用户学号错误: student_id=%q student_id_7=%q", user10.StudentIDOrEmpty(), user10.StudentID7OrEmpty())
	}

	// 3) 姓名不符 → 400。
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("2202306853", "赵六", "wangwu-wrong"), "127.0.0.3"); kerrors.Code(err) != 400 {
		t.Fatalf("姓名不符 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
	// 4) 已认领 → 409。
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("0256853", "张三", "zhangsan2"), "127.0.0.4"); kerrors.Code(err) != 409 {
		t.Fatalf("重复认领 code = %d, want 409 (err=%v)", kerrors.Code(err), err)
	}
	// 5) 名单无此人 → 400。
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("2202509999", "无名", "nobody"), "127.0.0.5"); kerrors.Code(err) != 400 {
		t.Fatalf("名单外学号 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
	// 6) 学号格式非法 → 400。
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("12345", "张三", "badno"), "127.0.0.6"); kerrors.Code(err) != 400 {
		t.Fatalf("非法学号 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
	// 7) 学号已被其他账号占用 → 409（教师/管理员无学号场景不参与，唯一索引只约束非 NULL）。
	if err := db.Model(&model.User{}).Where("id = ?", user10.ID).Update("deleted_at", time.Now()).Error; err != nil {
		t.Fatalf("软删测试用户失败: %v", err)
	}
	mustCreateStudentUser(t, db, "occupier", "占位", "2202306853")
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("2202306853", "王五", "wangwu2"), "127.0.0.7"); kerrors.Code(err) != 409 {
		t.Fatalf("学号占用 code = %d, want 409 (err=%v)", kerrors.Code(err), err)
	}
}

// TestClaimRegisterUsesLatestCommittedEntry v1 核心口径：认领只认「该学生最近一条 committed 记录」
// （admin/elective 各自最近一条）；previewed 批次不参与，旧 committed 记录被新 committed 覆盖。
func TestClaimRegisterUsesLatestCommittedEntry(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	mustCreateClass(t, db, model.ClassTypeAdmin, "旧行政班")
	newAdminClass := mustCreateClass(t, db, model.ClassTypeAdmin, "新行政班")
	mustCreateClass(t, db, model.ClassTypeElective, "旧选班")
	newElectiveClass := mustCreateClass(t, db, model.ClassTypeElective, "新选班")

	now := time.Now()
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-2*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "旧行政班"},
	})
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-1*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "新行政班"},
	})
	seedCommittedRoster(t, db, model.RosterKindElective, now.Add(-2*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "旧选班"},
	})
	seedCommittedRoster(t, db, model.RosterKindElective, now.Add(-1*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "新选班"},
	})
	// previewed 批次（updated but not committed）不得参与认领匹配。
	previewBatch := model.RosterBatch{Kind: model.RosterKindAdmin, Status: model.RosterBatchStatusPreviewed, TotalRows: 1}
	if err := db.Create(&previewBatch).Error; err != nil {
		t.Fatalf("创建 previewed 批次失败: %v", err)
	}
	if err := db.Create(&model.RosterEntry{
		Kind: model.RosterKindAdmin, BatchID: int64(previewBatch.ID), RowNo: 2,
		StudentID: "2202506853", Name: "错误名", ClassName: "新行政班", ClaimStatus: model.RosterClaimPending,
		Errors: []byte("[]"), SourceRow: []byte("{}"),
	}).Error; err != nil {
		t.Fatalf("创建 previewed 条目失败: %v", err)
	}

	svc := &AuthService{db: db, claimLimiter: newClaimRateLimiter(5, time.Minute)}
	if _, err := svc.ClaimRegister(ctx, claimBaseRequest("0256853", "错误名", "latest_wrong"), "127.0.0.1"); kerrors.Code(err) != 400 {
		t.Fatalf("previewed 不应参与匹配：期望 400, got %d (err=%v)", kerrors.Code(err), err)
	}
	reply, err := svc.ClaimRegister(ctx, claimBaseRequest("0256853", "张三", "latest_ok"), "127.0.0.2")
	if err != nil {
		t.Fatalf("按最近 committed 认领失败: %v", err)
	}
	var user model.User
	if err := db.Where("id = ?", reply.UserID).First(&user).Error; err != nil {
		t.Fatalf("查询认领用户失败: %v", err)
	}
	if user.ClassIDOrZero() != int64(newAdminClass.ID) || user.ElectiveClassIDOrZero() != int64(newElectiveClass.ID) {
		t.Fatalf("应取最近 committed 班级: class=%d(want %d) elective=%d(want %d)",
			user.ClassIDOrZero(), newAdminClass.ID, user.ElectiveClassIDOrZero(), newElectiveClass.ID)
	}
	// 最新 committed 条目被标记 claimed；previewed 条目不得被认领。
	var latestClaimed, previewedClaimed int64
	if err := db.Model(&model.RosterEntry{}).
		Where("kind = ? AND class_name = ? AND claim_status = ?", model.RosterKindAdmin, "新行政班", model.RosterClaimClaimed).
		Count(&latestClaimed).Error; err != nil {
		t.Fatalf("统计最新条目失败: %v", err)
	}
	if latestClaimed != 1 {
		t.Fatalf("最新 committed 条目应标记 claimed: %d", latestClaimed)
	}
	if err := db.Model(&model.RosterEntry{}).
		Where("batch_id = ? AND claim_status = ?", previewBatch.ID, model.RosterClaimClaimed).
		Count(&previewedClaimed).Error; err != nil {
		t.Fatalf("统计 previewed 条目失败: %v", err)
	}
	if previewedClaimed != 0 {
		t.Fatalf("previewed 条目不应被认领: %d", previewedClaimed)
	}
}
