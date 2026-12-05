//go:build integration

package service

// 名单导入集成测试（v1）：逐人对比（对每个学生自己最近一条 committed 记录）、diff_json 落库、
// 批次详情回读（含 diff:null）、commit 重算 diff 并覆盖、users.class_id 跟随、不自动移除。
//
// 共享一次性容器，必须串行：
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" //	  go test -p 1 -tags=integration -run TestRoster ./app/user/internal/service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

func newRosterTestService(db *gorm.DB) *RosterService {
	return NewRosterService(&data.Data{DB: db})
}

func mustFindClassByName(t *testing.T, db *gorm.DB, classType, name string) *model.Class {
	t.Helper()
	var class model.Class
	if err := db.Where("type = ? AND LOWER(name) = LOWER(?) AND status = ?", classType, name, model.ClassStatusActive).First(&class).Error; err != nil {
		t.Fatalf("查询班级 %s 失败: %v", name, err)
	}
	return &class
}

// TestRosterPreviewCommitIntegration 主链路：preview 逐人对比 → diff_json 落库 → 批次详情回读 →
// commit 重算并覆盖 → users.class_id 跟随 → 不在文件里的学生保持原状（不自动移除）。
func TestRosterPreviewCommitIntegration(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	rosterSvc := newRosterTestService(db)

	now := time.Now()
	// 历史 committed 记录：B 来自更早批次，A 来自更晚批次（逐人对比各自的最近一条）。
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-2*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202406853", Name: "李四", College: "计算机学院", Major: "软件工程", ClassName: "一班"},
	})
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-1*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "计算机学院", Major: "软件工程", ClassName: "旧班"},
	})
	studentA := mustCreateStudentUser(t, db, "stu_a", "张三", "2202506853")
	studentB := mustCreateStudentUser(t, db, "stu_b", "李四", "2202406853")
	studentD := mustCreateStudentUser(t, db, "stu_d", "赵七", "2202306853")
	classX := mustCreateClass(t, db, model.ClassTypeAdmin, "X班")
	if err := db.Model(&model.User{}).Where("id = ?", studentD.ID).Update("class_id", classX.ID).Error; err != nil {
		t.Fatalf("初始化 D 班级失败: %v", err)
	}

	csv := "学号,姓名,学院,专业,行政班级\n" +
		"0256853,张三,计算机学院,软件工程,新班\n" + // A：相对自己最近 committed（旧班）→ updated
		"2202606853,王五,计算机学院,软件工程,新班\n" + // C：此前无 committed → added
		"2202406853,李四,计算机学院,软件工程,一班\n" // B：与自己最近 committed 完全一致 → unchanged
	preview, err := rosterSvc.PreviewBytes(ctx, model.RosterKindAdmin, "roster.csv", []byte(csv), 1)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if preview.Total != 3 || preview.Added != 1 || preview.Updated != 1 || preview.Unchanged != 1 {
		t.Fatalf("预览计数 = total:%d added:%d updated:%d unchanged:%d, want 3/1/1/1",
			preview.Total, preview.Added, preview.Updated, preview.Unchanged)
	}
	if len(preview.AddedRows) != 1 || preview.AddedRows[0].StudentID10 != "2202606853" {
		t.Fatalf("addedRows = %+v", preview.AddedRows)
	}
	if len(preview.UpdatedRows) != 1 || preview.UpdatedRows[0].StudentID10 != "2202506853" ||
		preview.UpdatedRows[0].OldClassName != "旧班" || preview.UpdatedRows[0].ClassName != "新班" {
		t.Fatalf("updatedRows = %+v（变更行必须附旧值）", preview.UpdatedRows)
	}
	// preview 阶段不得改任何用户数据。
	var reloadA model.User
	if err := db.Where("id = ?", studentA.ID).First(&reloadA).Error; err != nil || reloadA.ClassIDOrZero() != 0 {
		t.Fatalf("preview 不应更新 users.class_id: class=%d err=%v", reloadA.ClassIDOrZero(), err)
	}
	// diff_json 已落库，source_row 保留原始单元格、errors 默认 []。
	var batch model.RosterBatch
	if err := db.Where("id = ?", preview.BatchID).First(&batch).Error; err != nil {
		t.Fatalf("查询预览批次失败: %v", err)
	}
	if batch.Status != model.RosterBatchStatusPreviewed || batch.FileSha256 == "" || batch.FileSizeBytes == 0 ||
		batch.TemplateVersion != rosterTemplateVersion || batch.ParserVersion != rosterParserVersion {
		t.Fatalf("预览批次元信息不完整: %+v", batch)
	}
	storedDiff, err := parseRosterDiffJSON(batch.DiffJSON)
	if err != nil || storedDiff == nil {
		t.Fatalf("diff_json 未落库或非法: err=%v raw=%s", err, string(batch.DiffJSON))
	}
	if len(storedDiff.AddedRows) != 1 || len(storedDiff.UpdatedRows) != 1 {
		t.Fatalf("diff_json 行数 = added:%d updated:%d, want 1/1", len(storedDiff.AddedRows), len(storedDiff.UpdatedRows))
	}
	var entryA model.RosterEntry
	if err := db.Where("batch_id = ? AND student_id = ?", preview.BatchID, "2202506853").First(&entryA).Error; err != nil {
		t.Fatalf("查询条目失败: %v", err)
	}
	var source map[string]string
	if err := json.Unmarshal(entryA.SourceRow, &source); err != nil {
		t.Fatalf("source_row 不是合法 JSON: %v", err)
	}
	if source["学号"] != "0256853" || source["行政班级"] != "新班" {
		t.Fatalf("source_row 未保留原始单元格: %+v", source)
	}
	if strings.TrimSpace(string(entryA.Errors)) != "[]" {
		t.Fatalf("errors 默认应为 []，实际 %s", string(entryA.Errors))
	}

	// 批次详情回读（preview 阶段）：与预览响应一致。
	detail, err := rosterSvc.BatchDetail(ctx, preview.BatchID)
	if err != nil || detail.Data == nil || detail.Data.Diff == nil {
		t.Fatalf("preview 阶段批次详情 = (%+v,%v)", detail, err)
	}
	if detail.Data.Batch.Status != model.RosterBatchStatusPreviewed || detail.Data.Batch.Unchanged != 1 ||
		len(detail.Data.Diff.AddedRows) != 1 || len(detail.Data.Diff.UpdatedRows) != 1 {
		t.Fatalf("批次详情与预览不一致: %+v", detail.Data)
	}

	// commit：重算 diff、建班、更新 users 班级外键、写 committed_at 与审计。
	commit, err := rosterSvc.Commit(ctx, preview.BatchID, 1, permission.RoleAdmin)
	if err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if commit.Added != 1 || commit.Updated != 1 || commit.Unchanged != 1 {
		t.Fatalf("提交计数 = %+v, want 1/1/1", commit)
	}
	newClass := mustFindClassByName(t, db, model.ClassTypeAdmin, "新班")
	classOne := mustFindClassByName(t, db, model.ClassTypeAdmin, "一班")
	if err := db.Where("id = ?", studentA.ID).First(&reloadA).Error; err != nil || reloadA.ClassIDOrZero() != int64(newClass.ID) {
		t.Fatalf("commit 后 A 班级 = %d(want %d) err=%v", reloadA.ClassIDOrZero(), newClass.ID, err)
	}
	var reloadB model.User
	if err := db.Where("id = ?", studentB.ID).First(&reloadB).Error; err != nil || reloadB.ClassIDOrZero() != int64(classOne.ID) {
		t.Fatalf("commit 后 B 班级 = %d(want %d) err=%v", reloadB.ClassIDOrZero(), classOne.ID, err)
	}
	// 不在文件里的 D：users.class_id 保持不变（不自动移除、不改状态）。
	var reloadD model.User
	if err := db.Where("id = ?", studentD.ID).First(&reloadD).Error; err != nil || reloadD.ClassIDOrZero() != int64(classX.ID) ||
		reloadD.Status != UserStatusActive {
		t.Fatalf("文件外学生被改动: class=%d status=%q err=%v", reloadD.ClassIDOrZero(), reloadD.Status, err)
	}
	var dEntries int64
	if err := db.Model(&model.RosterEntry{}).
		Where("batch_id = ? AND student_id = ?", preview.BatchID, "2202306853").Count(&dEntries).Error; err != nil || dEntries != 0 {
		t.Fatalf("文件外学生不应出现在批次条目: count=%d err=%v", dEntries, err)
	}
	var committedBatch model.RosterBatch
	if err := db.Where("id = ?", preview.BatchID).First(&committedBatch).Error; err != nil ||
		committedBatch.Status != model.RosterBatchStatusCommitted || committedBatch.CommittedAt == nil {
		t.Fatalf("commit 后批次 = %+v err=%v", committedBatch, err)
	}
	// commit 后仍可回读（历史审计），diff 与计数保持。
	detailAfter, err := rosterSvc.BatchDetail(ctx, preview.BatchID)
	if err != nil || detailAfter.Data == nil || detailAfter.Data.Diff == nil {
		t.Fatalf("commit 后批次详情 = (%+v,%v)", detailAfter, err)
	}
	if detailAfter.Data.Batch.Status != model.RosterBatchStatusCommitted || detailAfter.Data.Batch.CommittedAt == 0 ||
		detailAfter.Data.Batch.Added != 1 || detailAfter.Data.Batch.Updated != 1 || detailAfter.Data.Batch.Unchanged != 1 {
		t.Fatalf("commit 后批次详情计数不一致: %+v", detailAfter.Data.Batch)
	}
	// 重复提交 409；不存在 400。
	if _, err := rosterSvc.Commit(ctx, preview.BatchID, 1, permission.RoleAdmin); kerrors.Code(err) != 409 {
		t.Fatalf("重复提交 code = %d, want 409 (err=%v)", kerrors.Code(err), err)
	}
	if _, err := rosterSvc.Commit(ctx, 999999, 1, permission.RoleAdmin); kerrors.Code(err) != 400 {
		t.Fatalf("不存在批次 code = %d, want 400 (err=%v)", kerrors.Code(err), err)
	}
}

// TestRosterDiffUsesEachStudentsOwnLatest 逐人对比必须对「每个学生自己最近一条 committed」，
// 而不是「同 kind 最近一批全量」：B 的最新记录在更早批次，也必须被正确识别为 unchanged。
func TestRosterDiffUsesEachStudentsOwnLatest(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	rosterSvc := newRosterTestService(db)
	now := time.Now()
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-2*time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202406853", Name: "李四", College: "计算机学院", Major: "软件工程", ClassName: "一班"},
	})
	seedCommittedRoster(t, db, model.RosterKindAdmin, now.Add(-time.Hour), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "计算机学院", Major: "软件工程", ClassName: "二班"},
	})
	csv := "学号,姓名,学院,专业,行政班级\n" +
		"0256853,张三,计算机学院,软件工程,二班\n" +
		"2202406853,李四,计算机学院,软件工程,一班\n"
	preview, err := rosterSvc.PreviewBytes(ctx, model.RosterKindAdmin, "roster.csv", []byte(csv), 1)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if preview.Added != 0 || preview.Updated != 0 || preview.Unchanged != 2 {
		t.Fatalf("逐人对比计数 = added:%d updated:%d unchanged:%d, want 0/0/2（B 不应因不在最近批而变 added）",
			preview.Added, preview.Updated, preview.Unchanged)
	}
}

// TestRosterCommitRecomputesDiff commit 必须在事务内重算并覆盖 diff_json 与 batch 计数：
// preview 后、commit 前新增了该学生的 committed 记录，则 commit 结果应为 unchanged 而非 added。
func TestRosterCommitRecomputesDiff(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	rosterSvc := newRosterTestService(db)
	csv := "学号,姓名,学院,专业,行政班级\n2202506853,张三,计算机学院,软件工程,新班\n"
	preview, err := rosterSvc.PreviewBytes(ctx, model.RosterKindAdmin, "roster.csv", []byte(csv), 1)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if preview.Added != 1 || preview.Updated != 0 {
		t.Fatalf("初始预览 = added:%d updated:%d, want 1/0", preview.Added, preview.Updated)
	}
	// preview 之后出现该学生的 committed 记录（模拟另一次导入先提交）。
	seedCommittedRoster(t, db, model.RosterKindAdmin, time.Now(), []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", College: "计算机学院", Major: "软件工程", ClassName: "新班"},
	})
	commit, err := rosterSvc.Commit(ctx, preview.BatchID, 1, permission.RoleAdmin)
	if err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if commit.Added != 0 || commit.Updated != 0 || commit.Unchanged != 1 {
		t.Fatalf("commit 未重算 diff: %+v, want added:0 updated:0 unchanged:1", commit)
	}
	var batch model.RosterBatch
	if err := db.Where("id = ?", preview.BatchID).First(&batch).Error; err != nil {
		t.Fatalf("查询批次失败: %v", err)
	}
	if batch.TotalRows != 1 || batch.AddedRows != 0 || batch.UpdatedRows != 0 {
		t.Fatalf("batch 计数未同步重算: total=%d added=%d updated=%d", batch.TotalRows, batch.AddedRows, batch.UpdatedRows)
	}
	storedDiff, err := parseRosterDiffJSON(batch.DiffJSON)
	if err != nil || storedDiff == nil || len(storedDiff.AddedRows) != 0 || len(storedDiff.UpdatedRows) != 0 {
		t.Fatalf("diff_json 未按 commit 重算覆盖: err=%v raw=%s", err, string(batch.DiffJSON))
	}
}

// TestRosterBatchDetailNullDiff 无 diff_json 的批次返回 diff:null；batchId 缺失/非法 400、不存在 404。
func TestRosterBatchDetailNullDiff(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	rosterSvc := newRosterTestService(db)
	batch := model.RosterBatch{Kind: model.RosterKindAdmin, FileName: "legacy.csv", Status: model.RosterBatchStatusPreviewed, TotalRows: 0}
	if err := db.Create(&batch).Error; err != nil {
		t.Fatalf("创建无 diff 批次失败: %v", err)
	}
	detail, err := rosterSvc.BatchDetail(ctx, int64(batch.ID))
	if err != nil {
		t.Fatalf("批次详情失败: %v", err)
	}
	if detail.Data == nil || detail.Data.Diff != nil {
		t.Fatalf("无 diff_json 时必须返回 diff:null, got %+v", detail.Data)
	}
	if detail.Data.Batch.ID != int64(batch.ID) || detail.Data.Batch.Status != model.RosterBatchStatusPreviewed {
		t.Fatalf("批次元信息错误: %+v", detail.Data.Batch)
	}
	if _, err := rosterSvc.BatchDetail(ctx, 0); kerrors.Code(err) != 400 {
		t.Fatalf("batchId=0 code = %d, want 400", kerrors.Code(err))
	}
	if _, err := rosterSvc.BatchDetail(ctx, 999999); kerrors.Code(err) != 404 {
		t.Fatalf("不存在批次 code = %d, want 404", kerrors.Code(err))
	}
}

// TestRosterElectiveNameOnlyResolution 选班名单只填姓名：在「最近 committed 行政班条目」里按姓名精确匹配，
// 唯一命中才补 10 位学号；0 命中或 >1 命中整批拒绝并给出可读原因（保留的既有能力，v1 收紧为唯一命中）。
func TestRosterElectiveNameOnlyResolution(t *testing.T) {
	db := openIntegrationDB(t)
	ctx := context.Background()
	rosterSvc := newRosterTestService(db)
	committedAt := time.Now().Add(-time.Hour)
	seedCommittedRoster(t, db, model.RosterKindAdmin, committedAt, []model.RosterEntry{
		{RowNo: 2, StudentID: "2202506853", Name: "张三", ClassName: "软件工程231班"},
		{RowNo: 3, StudentID: "2202406854", Name: "同名人", ClassName: "软件工程231班"},
		{RowNo: 4, StudentID: "2202406855", Name: "同名人", ClassName: "软件工程232班"},
	})

	// 唯一命中：补出 10 位学号并落库。
	preview, err := rosterSvc.PreviewBytes(ctx, model.RosterKindElective, "elective.csv",
		[]byte("学号,姓名,选班班名称\n,张三,算法竞赛1班\n"), 1)
	if err != nil {
		t.Fatalf("选班姓名-only 唯一命中失败: %v", err)
	}
	var entry model.RosterEntry
	if err := db.Where("batch_id = ?", preview.BatchID).First(&entry).Error; err != nil {
		t.Fatalf("查询选班条目失败: %v", err)
	}
	if entry.StudentID != "2202506853" || entry.StudentID7 != "0256853" {
		t.Fatalf("姓名匹配未补出学号: student_id=%q student_id_7=%q", entry.StudentID, entry.StudentID7)
	}

	// 同名多命中：整批拒绝，原因带命中数量。
	if _, err := rosterSvc.PreviewBytes(ctx, model.RosterKindElective, "elective.csv",
		[]byte("学号,姓名,选班班名称\n,同名人,算法竞赛1班\n"), 2); kerrors.Code(err) != 400 ||
		!strings.Contains(kerrors.FromError(err).Message, "命中 2 个学号") {
		t.Fatalf("同名多命中应整批拒绝并提示命中数: code=%d err=%v", kerrors.Code(err), err)
	}
	// 0 命中：整批拒绝，提示找不到。
	if _, err := rosterSvc.PreviewBytes(ctx, model.RosterKindElective, "elective.csv",
		[]byte("学号,姓名,选班班名称\n,无名氏,算法竞赛1班\n"), 3); kerrors.Code(err) != 400 ||
		!strings.Contains(kerrors.FromError(err).Message, "找不到") {
		t.Fatalf("0 命中应整批拒绝并提示找不到: code=%d err=%v", kerrors.Code(err), err)
	}
}
