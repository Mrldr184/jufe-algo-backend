package service

// 「历史做题记录导出」同步路径单测（不连库）：参数→鉴权→限流→预检→生成→审计 detail。
//
// 用 fakeExportReader 模拟 dal.ExportDal（含筛选/排序），fakeExportOrgBridge 模拟 contracts.OrgBridge，
// 覆盖 03 §11.1 中与同步导出相关的用例；真实 PG 行为见 export_integration_test.go（-tags=integration）。

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// ---------------------------------------------------------------- 测试替身

// fakeExportReader 是 dal.ExportDal 的只读替身：内置筛选/排序逻辑复刻生产 SQL 的语义。
type fakeExportReader struct {
	rows       []model.SubmitLog
	count      int64 // >0 时直接返回，用于构造「预检超上限」场景
	countCalls int
	listCalls  int
	countErr   error
	listErr    error
	lastFilter dal.ExportFilter
}

func (f *fakeExportReader) CountSubmitLogs(_ context.Context, filter dal.ExportFilter) (int64, error) {
	f.countCalls++
	f.lastFilter = filter
	if f.countErr != nil {
		return 0, f.countErr
	}
	if f.count > 0 {
		return f.count, nil
	}
	return int64(len(f.applyFilter(filter))), nil
}

func (f *fakeExportReader) ListSubmitLogs(_ context.Context, filter dal.ExportFilter) ([]model.SubmitLog, error) {
	f.listCalls++
	f.lastFilter = filter
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.applyFilter(filter), nil
}

// CountSubmitLogsByUser 复刻生产 GROUP BY user_id 的语义（异步创建/worker 双预检用）。
func (f *fakeExportReader) CountSubmitLogsByUser(_ context.Context, userIDs []int64, filter dal.ExportFilter) ([]dal.ExportUserRowCount, error) {
	f.countCalls++
	f.lastFilter = filter
	if f.countErr != nil {
		return nil, f.countErr
	}
	result := make([]dal.ExportUserRowCount, 0, len(userIDs))
	for _, userID := range userIDs {
		memberFilter := filter
		memberFilter.UserID = userID
		result = append(result, dal.ExportUserRowCount{UserID: userID, Count: int64(len(f.applyFilter(memberFilter)))})
	}
	return result, nil
}

func (f *fakeExportReader) applyFilter(filter dal.ExportFilter) []model.SubmitLog {
	platforms := make(map[string]bool, len(filter.Platforms))
	for _, platform := range filter.Platforms {
		platforms[platform] = true
	}
	result := make([]model.SubmitLog, 0, len(f.rows))
	for _, row := range f.rows {
		if row.UserID != filter.UserID {
			continue
		}
		if row.Time.Before(filter.From) || !row.Time.Before(filter.To) {
			continue
		}
		if len(platforms) > 0 && !platforms[row.Platform] {
			continue
		}
		if filter.OnlyAc && row.Verdict != "AC" {
			continue
		}
		result = append(result, row)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if !result[i].Time.Equal(result[j].Time) {
			return result[i].Time.Before(result[j].Time)
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// fakeExportOrgBridge 是 contracts.OrgBridge 的测试替身（user 模块组织只读能力）。
type fakeExportOrgBridge struct {
	users   map[int64]contracts.OrgUser
	classes map[int64]contracts.ClassBrief
	teams   map[int64]contracts.TeamBrief
}

var _ contracts.OrgBridge = (*fakeExportOrgBridge)(nil)

func (f *fakeExportOrgBridge) GetUserOrg(_ context.Context, userID int64) (*contracts.OrgUser, error) {
	user, ok := f.users[userID]
	if !ok {
		return nil, nil
	}
	copied := user
	return &copied, nil
}

func (f *fakeExportOrgBridge) GetUserOrgs(_ context.Context, userIDs []int64) (map[int64]contracts.OrgUser, error) {
	result := make(map[int64]contracts.OrgUser, len(userIDs))
	for _, userID := range userIDs {
		if user, ok := f.users[userID]; ok {
			result[userID] = user
		}
	}
	return result, nil
}

func (f *fakeExportOrgBridge) ListClassMembers(_ context.Context, classID int64) ([]contracts.OrgUser, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		if class.Type == "elective" {
			if user.ElectiveClassID == classID {
				result = append(result, user)
			}
		} else if user.ClassID == classID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeExportOrgBridge) ListTeamMembers(_ context.Context, teamID int64) ([]contracts.OrgUser, error) {
	if _, ok := f.teams[teamID]; !ok {
		return nil, nil
	}
	result := make([]contracts.OrgUser, 0)
	for _, user := range f.users {
		if user.TeamID == teamID {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeExportOrgBridge) GetClassBrief(_ context.Context, classID int64) (*contracts.ClassBrief, error) {
	class, ok := f.classes[classID]
	if !ok {
		return nil, nil
	}
	copied := class
	return &copied, nil
}

func (f *fakeExportOrgBridge) GetTeamBrief(_ context.Context, teamID int64) (*contracts.TeamBrief, error) {
	team, ok := f.teams[teamID]
	if !ok {
		return nil, nil
	}
	copied := team
	return &copied, nil
}

func (f *fakeExportOrgBridge) ListRankingSnapshot(context.Context) (*contracts.OrgRankingSnapshot, error) {
	return &contracts.OrgRankingSnapshot{}, nil
}

func (f *fakeExportOrgBridge) ListTeamsByLeaderClass(context.Context, int64) ([]contracts.TeamBrief, error) {
	return nil, nil
}

// ---------------------------------------------------------------- 测试辅助

// exportSessionCtx 构造登录态上下文（role：0 学生 / 1 助教 / 2 管理员 / 3 教师）。
func exportSessionCtx(userID int64, role int, username, name string) context.Context {
	return auth.WithSession(context.Background(), &auth.Session{
		UserID: userID, RoleID: role, Username: username, Name: name,
	})
}

// newExportTestService 构造注入 fake reader/bridge 的导出服务。
func newExportTestService(reader exportSubmitLogReader, bridge contracts.OrgBridge, limits ExportLimits, now func() time.Time) *ExportService {
	if now == nil {
		now = time.Now
	}
	return newExportService(nil, bridge, nil, nil, limits, now, reader)
}

func mustExportError(t *testing.T, err error, wantStatus int, label string) *ExportError {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 期望 HTTP %d 错误，实际成功", label, wantStatus)
	}
	var exportErr *ExportError
	if !asExportError(err, &exportErr) {
		t.Fatalf("%s: 期望 *ExportError，实际 %T: %v", label, err, err)
	}
	if exportErr.HTTPStatus != wantStatus {
		t.Fatalf("%s: HTTPStatus = %d, want %d (err=%v)", label, exportErr.HTTPStatus, wantStatus, err)
	}
	return exportErr
}

// asExportError 是 errors.As 的薄封装（测试里避免额外 import 冲突）。
func asExportError(err error, target **ExportError) bool {
	for err != nil {
		if typed, ok := err.(*ExportError); ok {
			*target = typed
			return true
		}
		type unwrapper interface{ Unwrap() error }
		if next, ok := err.(unwrapper); ok {
			err = next.Unwrap()
			continue
		}
		return false
	}
	return false
}

// parseExportCSV 去掉 BOM 后用 encoding/csv 解析同步导出内容。
func parseExportCSV(t *testing.T, content []byte) [][]string {
	t.Helper()
	if !bytes.HasPrefix(content, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("导出内容缺少 UTF-8 BOM: % x", content[:minInt(len(content), 8)])
	}
	reader := csv.NewReader(bytes.NewReader(content[3:]))
	record, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("解析导出 CSV 失败: %v", err)
	}
	return record
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// exportFixture 返回「学生 1 三条流水 + 组织桥接」的公共夹具。
func exportFixture(t *testing.T) (*fakeExportReader, *fakeExportOrgBridge) {
	t.Helper()
	reader := &fakeExportReader{rows: []model.SubmitLog{
		{ID: 3, UserID: 1, Platform: "LuoGu", ProblemKey: "P1001", ProblemName: "A+B Problem", Verdict: "AC", Time: time.Date(2026, 3, 13, 1, 2, 44, 0, time.UTC)},
		{ID: 1, UserID: 1, Platform: "CodeForces", ProblemKey: "1850A", ProblemName: "A+B Problem", Verdict: "WA", Time: time.Date(2026, 3, 12, 12, 10, 41, 0, time.UTC)},
		{ID: 2, UserID: 1, Platform: "CodeForces", ProblemKey: "1850A", ProblemName: "A+B Problem", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 11, 3, 0, time.UTC)},
		{ID: 4, UserID: 2, Platform: "CodeForces", ProblemKey: "4A", ProblemName: "Watermelon", Verdict: "AC", Time: time.Date(2026, 3, 12, 12, 12, 0, 0, time.UTC)},
	}}
	bridge := &fakeExportOrgBridge{users: map[int64]contracts.OrgUser{
		1:   {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID7: "023001234", StudentID10: "2023001234"},
		2:   {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "active", StudentID7: "023001235", StudentID10: "2023001235"},
		100: {UserID: 100, Username: "teacher", Name: "王老师", RoleID: 3, Status: "active"},
		200: {UserID: 200, Username: "admin", Name: "管理员", RoleID: 2, Status: "active"},
		300: {UserID: 300, Username: "coach", Name: "助教", RoleID: 1, Status: "active"},
	}}
	return reader, bridge
}

// ---------------------------------------------------------------- 同步导出主流程

func TestExportRecordsSyncHappyPath(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), func() time.Time { return now })
	ctx := exportSessionCtx(1, 0, "stu1", "张三")

	file, err := service.ExportRecords(ctx, &ExportRecordsRequest{})
	if err != nil {
		t.Fatalf("默认参数导出失败: %v", err)
	}
	if file.Rows != 3 || file.Students != 1 {
		t.Fatalf("Rows/Students = %d/%d, want 3/1", file.Rows, file.Students)
	}
	if file.Filename != "2023001234-张三.csv" {
		t.Fatalf("Filename = %q, want 2023001234-张三.csv", file.Filename)
	}
	if file.ASCIIFilename != "export-user-1.csv" {
		t.Fatalf("ASCIIFilename = %q", file.ASCIIFilename)
	}
	if file.ContentType != "text/csv; charset=utf-8" {
		t.Fatalf("ContentType = %q", file.ContentType)
	}
	if file.Format != ExportFormatCSV {
		t.Fatalf("Format = %q", file.Format)
	}
	records := parseExportCSV(t, file.Content)
	if len(records) != 4 {
		t.Fatalf("CSV 行数（含表头）= %d, want 4", len(records))
	}
	wantHeader := []string{"提交时间", "平台", "题号", "题名", "题目链接", "状态"}
	if strings.Join(records[0], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("表头 = %v, want %v", records[0], wantHeader)
	}
	wantFirst := []string{
		// 题号列已归一化（problem.UnifyKey）：1850A → 1850-A。
		"2026-03-12 20:10:41", "CodeForces", "1850-A", "A+B Problem",
		"https://codeforces.com/problemset/problem/1850/A", "WA",
	}
	if strings.Join(records[1], "|") != strings.Join(wantFirst, "|") {
		t.Fatalf("第一行 = %v, want %v", records[1], wantFirst)
	}
	if records[3][1] != "LuoGu" || records[3][4] != "https://www.luogu.com.cn/problem/P1001" {
		t.Fatalf("第三行 = %v, want LuoGu 链接", records[3])
	}
	// 默认全部历史 + 全平台 + 全状态：预检过滤器 To=now、From=0、无平台/状态过滤。
	if !reader.lastFilter.From.Equal(time.Unix(0, 0)) || reader.lastFilter.To.Unix() != now.Unix() {
		t.Fatalf("默认时间窗口 = [%v, %v), want [1970, now]", reader.lastFilter.From, reader.lastFilter.To)
	}
	if len(reader.lastFilter.Platforms) != 0 || reader.lastFilter.OnlyAc {
		t.Fatalf("默认过滤器 = %+v, want 全平台全状态", reader.lastFilter)
	}
	// RFC 5987：ASCII 兜底 + UTF-8 filename*。
	disposition := file.ContentDisposition()
	if !strings.Contains(disposition, `filename="export-user-1.csv"`) || !strings.Contains(disposition, "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition = %q", disposition)
	}
	if !strings.Contains(disposition, "2023001234-") {
		t.Fatalf("Content-Disposition 缺少 UTF-8 学号: %q", disposition)
	}
}

func TestExportRecordsSyncFilterPlatformAndOnlyAc(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), func() time.Time { return now })
	ctx := exportSessionCtx(1, 0, "stu1", "张三")

	file, err := service.ExportRecords(ctx, &ExportRecordsRequest{
		PlatformsCSV: "LuoGu, CodeForces, LuoGu",
		OnlyAc:       true,
	})
	if err != nil {
		t.Fatalf("平台+仅AC 导出失败: %v", err)
	}
	if file.Rows != 2 {
		t.Fatalf("Rows = %d, want 2（CF AC + LuoGu AC）", file.Rows)
	}
	if len(reader.lastFilter.Platforms) != 2 || reader.lastFilter.Platforms[0] != "LuoGu" || reader.lastFilter.Platforms[1] != "CodeForces" {
		t.Fatalf("平台过滤/去重 = %v", reader.lastFilter.Platforms)
	}
	if !reader.lastFilter.OnlyAc {
		t.Fatal("OnlyAc 未透传到查询过滤器")
	}
	records := parseExportCSV(t, file.Content)
	for _, record := range records[1:] {
		if record[5] != "AC" {
			t.Fatalf("仅 AC 导出出现非 AC 行: %v", record)
		}
	}
}

func TestExportRecordsSyncTeacherSelfForbidden(t *testing.T) {
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(100, 3, "teacher", "王老师")

	_, err := service.ExportRecords(ctx, &ExportRecordsRequest{})
	exportErr := mustExportError(t, err, 403, "教师导自己")
	if exportErr.Code != ExportCodeForbidden || !strings.Contains(exportErr.Message, "教师账号没有 OJ 数据") {
		t.Fatalf("教师 403 = %+v", exportErr)
	}
	if reader.countCalls != 0 || reader.listCalls != 0 {
		t.Fatalf("鉴权失败不应查库: count=%d list=%d", reader.countCalls, reader.listCalls)
	}
}

func TestExportRecordsSyncStudentOtherUserForbidden(t *testing.T) {
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(1, 0, "stu1", "张三")

	_, err := service.ExportRecords(ctx, &ExportRecordsRequest{Scope: ExportScopeUser, UserID: 2})
	mustExportError(t, err, 403, "学生导他人")
	if reader.countCalls != 0 || reader.listCalls != 0 {
		t.Fatalf("鉴权失败不应查库: count=%d list=%d", reader.countCalls, reader.listCalls)
	}
}

func TestExportRecordsSyncStaffExportOtherUser(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), func() time.Time { return now })

	for _, role := range []int{1, 2, 3} {
		ctx := exportSessionCtx(int64(300+role), role, "staff", "老师")
		file, err := service.ExportRecords(ctx, &ExportRecordsRequest{Scope: ExportScopeUser, UserID: 2})
		if err != nil {
			t.Fatalf("role=%d 导出指定学生失败: %v", role, err)
		}
		if file.Rows != 1 || file.Filename != "2023001235-李四.csv" {
			t.Fatalf("role=%d 导出结果 = rows %d filename %q", role, file.Rows, file.Filename)
		}
	}
}

func TestExportRecordsSyncUserNotFound(t *testing.T) {
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")

	_, err := service.ExportRecords(ctx, &ExportRecordsRequest{Scope: ExportScopeUser, UserID: 999})
	exportErr := mustExportError(t, err, 404, "指定学生不存在")
	if exportErr.Code != ExportCodeNotFound {
		t.Fatalf("404 code = %d, want %d", exportErr.Code, ExportCodeNotFound)
	}
	if reader.countCalls != 0 {
		t.Fatalf("目标不存在不应继续查流水: count=%d", reader.countCalls)
	}
}

func TestExportRecordsSyncScopeClassOrTeam(t *testing.T) {
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), nil)

	// 学生调班级同步导出 → 403（越权优先于「请用异步」）。
	_, studentErr := service.ExportRecords(exportSessionCtx(1, 0, "stu1", "张三"),
		&ExportRecordsRequest{Scope: ExportScopeClass})
	mustExportError(t, studentErr, 403, "学生 scope=class")

	// staff 调班级同步导出 → 400「请使用异步导出」。
	for _, role := range []int{1, 2, 3} {
		_, staffErr := service.ExportRecords(exportSessionCtx(int64(300+role), role, "staff", "老师"),
			&ExportRecordsRequest{Scope: ExportScopeTeam})
		exportErr := mustExportError(t, staffErr, 400, "staff scope=team")
		if exportErr.Code != ExportCodeInvalidParam || !strings.Contains(exportErr.Message, "异步导出") {
			t.Fatalf("role=%d 同步接口 class/team 400 = %+v", role, exportErr)
		}
	}
}

func TestExportRecordsSyncTooLarge(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	reader, bridge := exportFixture(t)
	limits := DefaultExportLimits()
	limits.MaxRows = 2
	service := newExportTestService(reader, bridge, limits, func() time.Time { return now })

	_, err := service.ExportRecords(exportSessionCtx(1, 0, "stu1", "张三"),
		&ExportRecordsRequest{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()})
	exportErr := mustExportError(t, err, 413, "行数超上限")
	if exportErr.Code != ExportCodeTooLarge {
		t.Fatalf("413 code = %d, want %d", exportErr.Code, ExportCodeTooLarge)
	}
	if !strings.Contains(exportErr.Message, "3 行") || !strings.Contains(exportErr.Message, "上限 2 行") {
		t.Fatalf("413 文案 = %q", exportErr.Message)
	}
	if reader.countCalls != 1 || reader.listCalls != 0 {
		t.Fatalf("超上限应立即拒绝: count=%d list=%d", reader.countCalls, reader.listCalls)
	}
}

func TestExportRecordsSyncUnauthorized(t *testing.T) {
	reader, bridge := exportFixture(t)
	service := newExportTestService(reader, bridge, DefaultExportLimits(), nil)

	_, err := service.ExportRecords(context.Background(), &ExportRecordsRequest{})
	if err == nil || kerrors.Code(err) != 401 {
		t.Fatalf("未登录应返回 401，实际 %v", err)
	}
	if reader.countCalls != 0 {
		t.Fatalf("未登录不应查库: count=%d", reader.countCalls)
	}
}

func TestExportRecordsSyncListErrorMapsTo500(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	reader, bridge := exportFixture(t)
	reader.listErr = fmt.Errorf("db down")
	service := newExportTestService(reader, bridge, DefaultExportLimits(), func() time.Time { return now })

	_, err := service.ExportRecords(exportSessionCtx(1, 0, "stu1", "张三"), &ExportRecordsRequest{})
	exportErr := mustExportError(t, err, 500, "查询失败")
	if exportErr.Code != ExportCodeInternal || strings.Contains(exportErr.Message, "db down") {
		t.Fatalf("500 错误不应泄露内部细节: %+v", exportErr)
	}
}

// ---------------------------------------------------------------- 审计 detail

func TestExportSyncAuditDetail(t *testing.T) {
	query := &ExportQuery{Scope: ExportScopeSelf, Format: ExportFormatCSV}
	success := exportSyncAuditDetail(query, 42, 137, 1, 2048, 35, "", "")
	for _, key := range []string{"scope", "targetId", "format", "rows", "students", "bytes", "durationMs"} {
		if _, ok := success[key]; !ok {
			t.Fatalf("成功审计 detail 缺少字段 %q: %v", key, success)
		}
	}
	if success["rows"] != 137 || success["students"] != 1 || success["bytes"] != 2048 {
		t.Fatalf("成功审计计数 = %v", success)
	}
	if _, ok := success["errorCode"]; ok {
		t.Fatalf("成功审计不应带 errorCode: %v", success)
	}
	encoded, err := json.Marshal(success)
	if err != nil || !json.Valid(encoded) {
		t.Fatalf("成功审计 detail 无法序列化为 JSON: %v %s", err, encoded)
	}
	failure := exportSyncAuditDetail(query, 42, 0, 0, 0, 8, "too_large", "行数超限")
	if failure["rows"] != 0 || failure["errorCode"] != "too_large" || failure["errorMessage"] != "行数超限" {
		t.Fatalf("失败审计 detail = %v", failure)
	}
	if encoded, err := json.Marshal(failure); err != nil || !json.Valid(encoded) {
		t.Fatalf("失败审计 detail 无法序列化: %v %s", err, encoded)
	}
}
