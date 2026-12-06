//go:build integration

package service

// 异步导出集成测试（默认不参与 CI）：真实 PostgreSQL 16（v1 基线）+ 内存版任务仓库/队列。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -count=1 -tags=integration -run TestExportJobIntegration ./app/core_data/internal/service
//
// 覆盖 05 §5 Gate2 中 service 直调部分：create → 202 → 真 asynq payload → worker 生成 ZIP →
// 下载可解开且文件数=成员数 / 行数与对账 SQL 一致 / 零记录学生只有 BOM+表头 /
// 成功与失败审计（export.job，detail.rows 与文件行数一致）/ 重复投递幂等 / worker 双预检。
// Redis hash/zset/active 的真实行为由 fakeExportJobRepo 按 03 §7.4 语义模拟，真 Redis 生命周期留待演练库联调。

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
)

func newExportJobIntegrationEnv(t *testing.T) (*ExportService, *fakeExportOrgBridge, *fakeExportJobRepo, *fakeExportQueue) {
	t.Helper()
	db := openExportIntegrationDB(t)
	bridge := &fakeExportOrgBridge{
		users: map[int64]contracts.OrgUser{
			1: {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID7: "023001234", StudentID10: "2023001234", ClassID: 10},
			2: {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "left", StudentID7: "023001235", StudentID10: "2023001235", ClassID: 10},
			3: {UserID: 3, Username: "test", Name: "测试号", RoleID: 0, Status: "active", StudentID10: "2023001236", IsTest: true, ClassID: 10},
		},
		classes: map[int64]contracts.ClassBrief{
			10: {ClassID: 10, Type: "admin", Name: "软件工程 231 班", Status: "active"},
		},
	}
	repo := newFakeExportJobRepo(t)
	queue := &fakeExportQueue{}
	service := newExportService(&data.Data{DB: db}, bridge, queue, repo, DefaultExportLimits(), time.Now, nil)
	return service, bridge, repo, queue
}

func readAllFile(t *testing.T, service *ExportService, ctx context.Context, jobID string) []byte {
	t.Helper()
	download, err := service.OpenJobFile(ctx, jobID)
	if err != nil {
		t.Fatalf("OpenJobFile() error = %v", err)
	}
	defer download.File.Close()
	data, err := io.ReadAll(download.File)
	if err != nil {
		t.Fatalf("读取下载文件失败: %v", err)
	}
	return data
}

func parseJobZipCSV(t *testing.T, raw []byte) map[string][][]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("解析导出 ZIP 失败: %v", err)
	}
	result := make(map[string][][]string, len(reader.File))
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			t.Fatalf("打开 ZIP 条目 %s 失败: %v", file.Name, err)
		}
		var buffer bytes.Buffer
		if _, err := buffer.ReadFrom(handle); err != nil {
			t.Fatalf("读取 ZIP 条目 %s 失败: %v", file.Name, err)
		}
		_ = handle.Close()
		content := buffer.Bytes()
		if len(content) < 3 || content[0] != 0xEF || content[1] != 0xBB || content[2] != 0xBF {
			t.Fatalf("ZIP 条目 %s 缺少 UTF-8 BOM", file.Name)
		}
		records, err := csv.NewReader(strings.NewReader(string(content[3:]))).ReadAll()
		if err != nil {
			t.Fatalf("解析 ZIP 条目 %s 的 CSV 失败: %v", file.Name, err)
		}
		result[file.Name] = records
	}
	return result
}

// TestExportJobIntegrationLifecycle 覆盖 create → worker → 下载 → 审计 → 幂等。
func TestExportJobIntegrationLifecycle(t *testing.T) {
	service, _, repo, queue := newExportJobIntegrationEnv(t)
	db := repoDB(t, service)
	now := time.Now().UTC().Truncate(time.Second)
	from := now.Add(-48 * time.Hour)
	to := now.Add(-24 * time.Hour)

	seedExportSubmit(t, db, 1, "CodeForces", "1850A", "A+B Problem", "AC", from.Add(time.Hour))
	seedExportSubmit(t, db, 1, "LuoGu", "P1001", "采药", "WA", from.Add(2*time.Hour))
	seedExportSubmit(t, db, 3, "CodeForces", "4A", "Watermelon", "AC", from.Add(3*time.Hour)) // 测试号：不进包

	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply, err := service.CreateJob(ctx, &ExportCreateJobRequest{
		Scope:    "class",
		TargetID: 10,
		From:     from.Unix(),
		To:       to.Unix(),
	})
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	if len(queue.tasks) != 1 {
		t.Fatalf("投递任务数 = %d, want 1", len(queue.tasks))
	}
	payload := decodeEnqueuedPayload(t, queue, 0)
	if err := service.RunExportJob(context.Background(), payload); err != nil {
		t.Fatalf("RunExportJob() error = %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusSuccess || job.Rows != 2 || job.Students != 2 || job.Bytes <= 0 {
		t.Fatalf("worker 结果 = %+v", job)
	}

	// 对账：ZIP 内文件数 = 成员数（排除 is_test，保留离校），行数与 SQL 一致。
	var expected int64
	if err := db.Raw("SELECT COUNT(*) FROM submit_logs WHERE user_id = ? AND time >= ? AND time < ?",
		1, from, to).Scan(&expected).Error; err != nil {
		t.Fatalf("对账 SQL 失败: %v", err)
	}
	entries := parseJobZipCSV(t, readAllFile(t, service, ctx, reply.JobID))
	if len(entries) != 2 {
		t.Fatalf("ZIP 文件数 = %d, want 2（成员数）: %v", len(entries), keysOf(entries))
	}
	zhang, ok := entries["2023001234-张三.csv"]
	if !ok {
		t.Fatalf("缺少张三条目: %v", keysOf(entries))
	}
	if int64(len(zhang)-1) != expected {
		t.Fatalf("张三条目行数 = %d, SQL = %d", len(zhang)-1, expected)
	}
	li, ok := entries["2023001235-李四.csv"]
	if !ok {
		t.Fatalf("缺少李四（零记录）条目: %v", keysOf(entries))
	}
	if len(li) != 1 {
		t.Fatalf("零记录学生应只有表头，实际 %d 行", len(li))
	}

	// 成功审计：export.job，detail.rows/students 与文件一致。
	var audits []model.OperationLog
	if err := db.Where("action = ?", "export.job").Order("id ASC").Find(&audits).Error; err != nil {
		t.Fatalf("读取审计失败: %v", err)
	}
	if len(audits) != 1 {
		t.Fatalf("成功审计条数 = %d, want 1", len(audits))
	}
	audit := audits[0]
	if audit.Service != model.OperationLogServiceCoreData || audit.OperatorID != 300 || audit.OperatorRole != 1 ||
		audit.TargetType != "class" || audit.TargetID != 10 {
		t.Fatalf("审计主体 = %+v", audit)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(audit.Detail), &detail); err != nil {
		t.Fatalf("审计 detail 不是合法 JSON: %v (%q)", err, audit.Detail)
	}
	if detail["mode"] != "async" || detail["jobId"] != reply.JobID || detail["rows"] != float64(job.Rows) ||
		detail["students"] != float64(job.Students) || detail["bytes"] != float64(job.Bytes) {
		t.Fatalf("审计 detail = %v", detail)
	}

	// 幂等：同一 payload 重复投递不重复生成/审计。
	if err := service.RunExportJob(context.Background(), payload); err != nil {
		t.Fatalf("重复投递应幂等返回 nil: %v", err)
	}
	var count int64
	if err := db.Model(&model.OperationLog{}).Where("action = ?", "export.job").Count(&count).Error; err != nil {
		t.Fatalf("统计审计失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("重复投递后审计条数 = %d, want 1", count)
	}
}

// TestExportJobIntegrationFailureAudit 覆盖 worker 双预检失败（too_large / not_found）与失败审计。
func TestExportJobIntegrationFailureAudit(t *testing.T) {
	service, bridge, repo, queue := newExportJobIntegrationEnv(t)
	db := repoDB(t, service)
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 3; i++ {
		seedExportSubmit(t, db, 1, "CodeForces", "1850A", "A+B Problem", "AC", now.Add(-time.Duration(i+1)*time.Minute))
	}
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply, err := service.CreateJob(ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	payload := decodeEnqueuedPayload(t, queue, 0)
	// 创建后上限收紧（模拟排队期间数据增长）：worker 必须 failed(too_large) 且不生成文件。
	service.limits.MaxRows = 2
	if err := service.RunExportJob(context.Background(), payload); err != nil {
		t.Fatalf("worker 超限应返回 nil: %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusFailed || job.ErrorCode != "too_large" {
		t.Fatalf("worker 超限结果 = %+v", job)
	}
	if len(repo.files) != 0 {
		t.Fatalf("失败任务不应产生 ZIP 文件: %v", repo.files)
	}

	// 恢复上限再创建第二个任务（P0 修复后 CreateJob 的行数预检真实生效，3 行 > 上限 2 会 413）。
	service.limits.MaxRows = DefaultExportLimits().MaxRows
	// 排队期间班级被删除 → failed(not_found)（终态，不重试）。
	reply2, err := service.CreateJob(ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	if err != nil {
		t.Fatalf("CreateJob() #2 error = %v", err)
	}
	payload2 := decodeEnqueuedPayload(t, queue, 1)
	delete(bridge.classes, 10)
	if err := service.RunExportJob(context.Background(), payload2); err != nil {
		t.Fatalf("目标不存在应返回 nil: %v", err)
	}
	job2, _ := repo.Get(context.Background(), reply2.JobID)
	if job2.Status != ExportJobStatusFailed || job2.ErrorCode != "not_found" {
		t.Fatalf("目标不存在结果 = %+v", job2)
	}

	// 失败审计：每次失败各一条，rows=0 且带 errorCode。
	var audits []model.OperationLog
	if err := db.Where("action = ?", "export.job").Order("id ASC").Find(&audits).Error; err != nil {
		t.Fatalf("读取失败审计失败: %v", err)
	}
	if len(audits) != 2 {
		t.Fatalf("失败审计条数 = %d, want 2", len(audits))
	}
	var firstDetail map[string]any
	if err := json.Unmarshal([]byte(audits[0].Detail), &firstDetail); err != nil {
		t.Fatalf("失败审计 detail 非法: %v", err)
	}
	if firstDetail["errorCode"] != "too_large" || firstDetail["rows"] != float64(0) {
		t.Fatalf("失败审计 detail = %v", firstDetail)
	}
}

// repoDB 从 service 里取出同一 *gorm.DB（集成测试内查对账/审计用）。
func repoDB(t *testing.T, service *ExportService) *gorm.DB {
	t.Helper()
	if service == nil || service.db == nil {
		t.Fatal("集成测试服务缺少 *gorm.DB")
	}
	return service.db
}

func keysOf(m map[string][][]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

// TestExportJobIntegrationCreateJobTooLarge 回归 Gate2 P0：CreateJob 的整包行数预检必须真实生效
// （此前 DAL Count 恒 0，20 万行上限失效；seed 3 行 + 上限 2 → 必须 413 且不写任务/不投递）。
func TestExportJobIntegrationCreateJobTooLarge(t *testing.T) {
	service, _, repo, queue := newExportJobIntegrationEnv(t)
	db := repoDB(t, service)
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 3; i++ {
		seedExportSubmit(t, db, 1, "CodeForces", "1850A", "A+B Problem", "AC", now.Add(-time.Duration(i+1)*time.Minute))
	}
	service.limits.MaxRows = 2
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	_, err := service.CreateJob(ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	exportErr := mustExportError(t, err, 413, "创建任务行数超上限")
	if exportErr.Code != ExportCodeTooLarge || !strings.Contains(exportErr.Message, "3 行") {
		t.Fatalf("CreateJob 413 = %+v, want 3 行超上限", exportErr)
	}
	if repo.createdCalls != 0 || len(queue.tasks) != 0 {
		t.Fatalf("超限不应写任务/投递: created=%d tasks=%d", repo.createdCalls, len(queue.tasks))
	}
}
