//go:build integration

package service

// 「历史做题记录导出」同步路径集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（v1 基线）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -count=1 -tags=integration -run TestExportIntegration ./app/core_data/internal/service
//
// 覆盖 03 §11.2 中 PR1 相关用例：行数对账、时间边界（from 含 / to 不含）、平台 / onlyAc、
// 文件名与 BOM、CSV 注入、空学生、413 上限、成功/失败审计（detail.rows = 文件行数）。
// 组织数据用 fakeExportOrgBridge（export_test.go）模拟 user 模块；users 表不参与导出查询。

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	migrate2 "jufe-algo/app/common/data/migrate"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/migrations"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const exportIntegrationHost = "127.0.0.1"
const exportIntegrationPort = "15433"

// openExportIntegrationDB 连接一次性测试容器（硬护栏：只允许 127.0.0.1:15433/localhost:15433）。
func openExportIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过导出集成测试")
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("JUFE_TEST_POSTGRES_DSN 不是合法 URL: %v", err)
	}
	host, port := parsed.Hostname(), parsed.Port()
	if (host != exportIntegrationHost && host != "localhost") || port != exportIntegrationPort {
		t.Fatalf("拒绝执行：DSN 必须指向一次性测试容器 %s:%s，实际 host=%q port=%q",
			exportIntegrationHost, exportIntegrationPort, host, port)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrate2.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	resetExportIntegrationTables(t, sqlDB)
	return db
}

func resetExportIntegrationTables(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec("TRUNCATE submit_logs, operation_logs RESTART IDENTITY"); err != nil {
		t.Fatalf("清理导出测试表失败: %v", err)
	}
}

// newExportIntegrationService 构造真实 DB + fake 组织桥接的导出服务。
func newExportIntegrationService(t *testing.T, limits ExportLimits) (*gorm.DB, *ExportService, *fakeExportOrgBridge) {
	t.Helper()
	db := openExportIntegrationDB(t)
	bridge := &fakeExportOrgBridge{
		users: map[int64]contracts.OrgUser{
			1: {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID7: "023001234", StudentID10: "2023001234"},
			2: {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "active", StudentID7: "023001235", StudentID10: "2023001235"},
		},
	}
	service := newExportService(&data.Data{DB: db}, bridge, nil, nil, limits, time.Now, nil)
	return db, service, bridge
}

// seedExportSubmit 写入一条 submit_logs（SubmitID 由 user/platform/key/时间保证唯一）。
func seedExportSubmit(t *testing.T, db *gorm.DB, userID int64, platform, problemKey, problemName, verdict string, at time.Time) {
	t.Helper()
	row := &model.SubmitLog{
		UserID: userID, Platform: platform,
		SubmitID:    fmt.Sprintf("%s-%s-%d", platform, problemKey, at.UnixNano()),
		ProblemKey:  problemKey,
		ProblemName: problemName,
		Language:    "GNU C++17",
		Verdict:     verdict,
		RawStatus:   verdict,
		Time:        at,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 submit_logs 失败: %v", err)
	}
}

func exportShanghaiTime(t time.Time) string {
	location, err := time.LoadLocation(exportTimezone)
	if err != nil {
		location = time.FixedZone(exportTimezone, 8*60*60)
	}
	return t.In(location).Format(exportTimeLayout)
}

// parseExportIntegrationCSV 去掉 BOM 后解析同步导出内容。
func parseExportIntegrationCSV(t *testing.T, content []byte) [][]string {
	t.Helper()
	if len(content) < 3 || content[0] != 0xEF || content[1] != 0xBB || content[2] != 0xBF {
		t.Fatalf("导出内容缺少 UTF-8 BOM")
	}
	reader := csv.NewReader(strings.NewReader(string(content[3:])))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("解析导出 CSV 失败: %v", err)
	}
	return records
}

// TestExportIntegrationSyncRecords 覆盖行数对账/时间边界/平台/onlyAc/链接/BOM/注入/审计。
func TestExportIntegrationSyncRecords(t *testing.T) {
	db, service, _ := newExportIntegrationService(t, DefaultExportLimits())
	now := time.Now().UTC().Truncate(time.Second)
	from := now.Add(-48 * time.Hour)
	to := now.Add(-24 * time.Hour)

	seedExportSubmit(t, db, 1, "CodeForces", "1850A", "A+B Problem", "AC", from) // from 边界：包含
	seedExportSubmit(t, db, 1, "CodeForces", "1850A", "=cmd|' /C calc'!A0", "WA", from.Add(time.Hour))
	seedExportSubmit(t, db, 1, "LuoGu", "P1001", "采药", "AC", to.Add(-time.Second))             // to 前 1 秒：包含
	seedExportSubmit(t, db, 1, "AtCoder", "abc372_c", "", "AC", to)                            // to 边界：不包含
	seedExportSubmit(t, db, 1, "CodeForces", "4A", "Watermelon", "AC", from.Add(-time.Second)) // from 前：不包含
	seedExportSubmit(t, db, 2, "CodeForces", "4A", "Watermelon", "AC", from.Add(2*time.Hour))  // 别人的：不包含

	ctx := exportSessionCtx(1, 0, "stu1", "张三")
	request := &ExportRecordsRequest{From: from.Unix(), To: to.Unix()}
	file, err := service.ExportRecords(ctx, request)
	if err != nil {
		t.Fatalf("同步导出失败: %v", err)
	}

	// 与同一条件的 SQL 对账（03 §11.4）。
	var expected int64
	if err := db.Raw("SELECT COUNT(*) FROM submit_logs WHERE user_id = ? AND time >= ? AND time < ?",
		1, from, to).Scan(&expected).Error; err != nil {
		t.Fatalf("对账 SQL 失败: %v", err)
	}
	if expected != 3 || int64(file.Rows) != expected {
		t.Fatalf("行数对账 = 导出 %d / SQL %d, want 3", file.Rows, expected)
	}
	if file.Students != 1 || file.Filename != "2023001234-张三.csv" || file.ASCIIFilename != "export-user-1.csv" {
		t.Fatalf("文件元信息 = %+v", file)
	}
	records := parseExportIntegrationCSV(t, file.Content)
	if len(records) != 4 {
		t.Fatalf("CSV 行数（含表头）= %d, want 4", len(records))
	}
	wantHeader := "提交时间,平台,题号,题名,题目链接,状态"
	if strings.Join(records[0], ",") != wantHeader {
		t.Fatalf("表头 = %v", records[0])
	}
	// 时间升序 + Asia/Shanghai；CSV 注入防护前缀单引号。
	if records[1][0] != exportShanghaiTime(from) || records[1][5] != "AC" {
		t.Fatalf("第一行 = %v, want 时间 %q", records[1], exportShanghaiTime(from))
	}
	if records[2][3] != "'=cmd|' /C calc'!A0" {
		t.Fatalf("CSV 注入未防护: %q", records[2][3])
	}
	if records[3][1] != "LuoGu" || records[3][4] != "https://www.luogu.com.cn/problem/P1001" {
		t.Fatalf("洛谷行 = %v", records[3])
	}
	// atcoder 行在 to 边界（不包含），任何行都不应是 AtCoder。
	for _, record := range records[1:] {
		if record[1] == "AtCoder" {
			t.Fatalf("to 边界行被错误包含: %v", record)
		}
	}

	// 仅 AC：窗口内 CF AC + LuoGu AC = 2。
	onlyAcFile, err := service.ExportRecords(ctx, &ExportRecordsRequest{From: from.Unix(), To: to.Unix(), OnlyAc: true})
	if err != nil {
		t.Fatalf("仅 AC 导出失败: %v", err)
	}
	if onlyAcFile.Rows != 2 {
		t.Fatalf("仅 AC 行数 = %d, want 2", onlyAcFile.Rows)
	}
	onlyAcRecords := parseExportIntegrationCSV(t, onlyAcFile.Content)
	for _, record := range onlyAcRecords[1:] {
		if record[5] != "AC" {
			t.Fatalf("仅 AC 导出出现非 AC 行: %v", record)
		}
	}

	// 平台过滤：只导洛谷。
	luoguFile, err := service.ExportRecords(ctx, &ExportRecordsRequest{From: from.Unix(), To: to.Unix(), PlatformsCSV: "LuoGu"})
	if err != nil {
		t.Fatalf("平台过滤导出失败: %v", err)
	}
	if luoguFile.Rows != 1 {
		t.Fatalf("洛谷行数 = %d, want 1", luoguFile.Rows)
	}

	// 成功审计：3 次成功导出各一条 export.records，detail.rows 与文件行数一致。
	var audits []model.OperationLog
	if err := db.Where("action = ?", "export.records").Order("id ASC").Find(&audits).Error; err != nil {
		t.Fatalf("读取审计失败: %v", err)
	}
	if len(audits) != 3 {
		t.Fatalf("成功审计条数 = %d, want 3", len(audits))
	}
	last := audits[len(audits)-1]
	if last.Service != model.OperationLogServiceCoreData || last.OperatorID != 1 || last.OperatorRole != 0 ||
		last.TargetType != "user" || last.TargetID != 1 {
		t.Fatalf("审计主体字段 = %+v", last)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(last.Detail), &detail); err != nil {
		t.Fatalf("审计 detail 不是合法 JSON: %v (%q)", err, last.Detail)
	}
	if detail["scope"] != ExportScopeSelf || detail["targetId"] != float64(1) || detail["format"] != ExportFormatCSV {
		t.Fatalf("审计 detail 基础字段 = %v", detail)
	}
	if detail["rows"] != float64(luoguFile.Rows) || detail["students"] != float64(1) {
		t.Fatalf("审计 rows/students = %v, want %d/1", detail, luoguFile.Rows)
	}
	if detail["bytes"] != float64(len(luoguFile.Content)) || detail["durationMs"] == nil {
		t.Fatalf("审计 bytes/durationMs = %v", detail)
	}
}

// TestExportIntegrationEmptyAndTooLarge 覆盖空学生文件、413 上限与失败审计。
func TestExportIntegrationEmptyAndTooLarge(t *testing.T) {
	limits := DefaultExportLimits()
	limits.MaxRows = 2
	db, service, _ := newExportIntegrationService(t, limits)
	now := time.Now().UTC().Truncate(time.Second)

	// 空学生：BOM + 表头，rows=0（班级包对账不漏人）。
	emptyFile, err := service.ExportRecords(exportSessionCtx(2, 0, "stu2", "李四"), &ExportRecordsRequest{})
	if err != nil {
		t.Fatalf("空学生导出失败: %v", err)
	}
	if emptyFile.Rows != 0 || emptyFile.Filename != "2023001235-李四.csv" {
		t.Fatalf("空学生导出 = %+v", emptyFile)
	}
	wantEmpty := "\xEF\xBB\xBF" + strings.Join(exportColumnHeader, ",") + "\r\n"
	if string(emptyFile.Content) != wantEmpty {
		t.Fatalf("空学生文件内容 = %q, want %q", string(emptyFile.Content), wantEmpty)
	}

	// 413：3 行 > 上限 2，且不查明细（listCalls 概念在真实 DAL 不适用，这里验证错误码与失败审计）。
	// 时间必须严格早于默认 to=now（[from,to) 不含 to），否则 now 那条会被边界排除造成 flake。
	for i := 0; i < 3; i++ {
		seedExportSubmit(t, db, 1, "CodeForces", "1850A", "A+B Problem", "AC", now.Add(-time.Duration(i+1)*time.Minute))
	}
	_, err = service.ExportRecords(exportSessionCtx(1, 0, "stu1", "张三"), &ExportRecordsRequest{})
	exportErr := mustExportError(t, err, 413, "行数超上限")
	if exportErr.Code != ExportCodeTooLarge {
		t.Fatalf("413 = %+v", exportErr)
	}
	var failure model.OperationLog
	if err := db.Where("action = ?", "export.records").Order("id DESC").First(&failure).Error; err != nil {
		t.Fatalf("读取失败审计失败: %v", err)
	}
	var failureDetail map[string]any
	if err := json.Unmarshal([]byte(failure.Detail), &failureDetail); err != nil {
		t.Fatalf("失败审计 detail 不是合法 JSON: %v", err)
	}
	if failureDetail["errorCode"] != "too_large" || failureDetail["rows"] != float64(0) {
		t.Fatalf("失败审计 detail = %v", failureDetail)
	}
}

// TestExportIntegrationPermissions 覆盖权限矩阵在真实服务装配下的行为（不查库即可失败）。
func TestExportIntegrationPermissions(t *testing.T) {
	_, service, _ := newExportIntegrationService(t, DefaultExportLimits())

	// 学生导他人 → 403。
	_, err := service.ExportRecords(exportSessionCtx(1, 0, "stu1", "张三"),
		&ExportRecordsRequest{Scope: ExportScopeUser, UserID: 2})
	mustExportError(t, err, 403, "学生导他人")
	// 教师导自己 → 403。
	_, err = service.ExportRecords(exportSessionCtx(100, 3, "teacher", "王老师"), &ExportRecordsRequest{})
	exportErr := mustExportError(t, err, 403, "教师导自己")
	if !strings.Contains(exportErr.Message, "教师账号没有 OJ 数据") {
		t.Fatalf("教师 403 = %+v", exportErr)
	}
	// 不存在的学生 → 404。
	_, err = service.ExportRecords(exportSessionCtx(300, 1, "coach", "助教"),
		&ExportRecordsRequest{Scope: ExportScopeUser, UserID: 999})
	mustExportError(t, err, 404, "学生不存在")
}
