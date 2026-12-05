package service

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	bizservice "jufe-algo/app/core_data/internal/biz/service"
	spiderpkg "jufe-algo/app/core_data/internal/spider"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func wantSyncError(t *testing.T, err error, code int, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %d/%s, got nil", code, reason)
	}
	if got := int(kerrors.Code(err)); got != code {
		t.Fatalf("code = %d, want %d (err=%v)", got, code, err)
	}
	if got := kerrors.Reason(err); got != reason {
		t.Fatalf("reason = %q, want %q (err=%v)", got, reason, err)
	}
}

func TestMapPluginTokenError(t *testing.T) {
	cases := []struct {
		err    error
		code   int
		reason string
	}{
		{contracts.ErrPluginTokenScope, 403, "INVALID_SCOPE"},
		{contracts.ErrPluginTokenRevoked, 401, "TOKEN_REVOKED"},
		{contracts.ErrPluginTokenExpired, 401, "TOKEN_EXPIRED"},
		{contracts.ErrPluginTokenRiskReaccept, 403, "RISK_VERSION_MISMATCH"},
		{contracts.ErrPluginTokenInvalid, 401, "CONNECT_REQUIRED"},
		{errors.New("db down"), 503, "SYNC_UNAVAILABLE"},
	}
	for _, tc := range cases {
		wantSyncError(t, mapPluginTokenError(tc.err), tc.code, tc.reason)
	}
}

func TestTotalSyncPages(t *testing.T) {
	cases := []struct {
		remote, perPage, want int32
	}{
		{-1, 20, 0}, {0, 20, 0}, {1, 20, 1}, {20, 20, 1}, {21, 20, 2}, {100, 20, 5}, {101, 20, 6},
	}
	for _, tc := range cases {
		if got := totalSyncPages(tc.remote, tc.perPage); got != tc.want {
			t.Fatalf("totalSyncPages(%d,%d) = %d, want %d", tc.remote, tc.perPage, got, tc.want)
		}
	}
}

func TestDigestSyncPage(t *testing.T) {
	req := &ClientSyncPageRequest{Page: 1, RemoteCount: 20, PerPage: 20, OJUID: "1"}
	first := digestSyncPage(req)
	if len(first) != 64 || first != digestSyncPage(req) {
		t.Fatalf("digest 不稳定或长度异常: %q", first)
	}
	req.Page = 2
	if digestSyncPage(req) == first {
		t.Fatal("不同页内容 digest 必须不同")
	}
}

func TestSyncCompletionReason(t *testing.T) {
	luogu := &clientSyncSession{Platform: spiderpkg.LuoGu, OldCheckpoint: "123"}
	req := &ClientSyncPageRequest{Page: 1, RemoteCount: 100, PerPage: 20, Records: []ClientSyncRecord{{SubmitID: "123"}}}
	if got := syncCompletionReason(luogu, req); got != bizservice.ClientSyncCompletionCheckpoint {
		t.Fatalf("断点命中 = %q, want checkpoint", got)
	}
	req.Records = nil
	req.Page = 5
	if got := syncCompletionReason(luogu, req); got != bizservice.ClientSyncCompletionRemoteEnd {
		t.Fatalf("洛谷最后一页 = %q, want remote_end", got)
	}
	req.Page = 3
	if got := syncCompletionReason(luogu, req); got != "" {
		t.Fatalf("未完成页 = %q, want 空", got)
	}
	qoj := &clientSyncSession{Platform: spiderpkg.QOJ}
	if got := syncCompletionReason(qoj, &ClientSyncPageRequest{Page: 2, HasNext: true}); got != "" {
		t.Fatalf("QOJ has_next 未完成 = %q, want 空", got)
	}
	if got := syncCompletionReason(qoj, &ClientSyncPageRequest{Page: 2}); got != bizservice.ClientSyncCompletionRemoteEnd {
		t.Fatalf("QOJ 无下一页 = %q, want remote_end", got)
	}
}

func TestRestartNeeded(t *testing.T) {
	state := &clientSyncSession{Platform: spiderpkg.LuoGu, RemoteCount: 100, PerPage: 20, LastPage: 1, LastPageDigest: "old"}
	if !restartNeeded(state, &ClientSyncPageRequest{Page: 2, RemoteCount: 200, PerPage: 20}, "new") {
		t.Fatal("remote_count 变化必须 restart")
	}
	if !restartNeeded(state, &ClientSyncPageRequest{Page: 2, RemoteCount: 100, PerPage: 10}, "new") {
		t.Fatal("per_page 变化必须 restart")
	}
	if !restartNeeded(state, &ClientSyncPageRequest{Page: 1, RemoteCount: 100, PerPage: 20}, "new") {
		t.Fatal("同页 digest 变化必须 restart")
	}
	if restartNeeded(state, &ClientSyncPageRequest{Page: 2, RemoteCount: 100, PerPage: 20}, "new") {
		t.Fatal("正常下一页不应 restart")
	}
	qoj := &clientSyncSession{Platform: spiderpkg.QOJ, RemoteCount: 100, PerPage: 20, LastPage: 1, LastPageDigest: "old"}
	if restartNeeded(qoj, &ClientSyncPageRequest{Page: 2, RemoteCount: 999, PerPage: 50}, "new") {
		t.Fatal("QOJ 不公开稳定总数，不应因 remote/per_page 变化 restart")
	}
}

func TestDecodeSyncSession(t *testing.T) {
	state := decodeSyncSession(map[string]string{
		"id": "s1", "token_hash": "h1", "authorization_id": "9", "user_id": "3",
		"oj_uid": "1904399", "platform": spiderpkg.LuoGu, "client_kind": "userscript",
		"client_version": "1.0.0", "request_id_hash": "r1", "generation": "2",
		"expected_page": "3", "first_submit_id": "100", "remote_count": "100", "per_page": "20",
		"old_checkpoint": "90", "inserted": "42", "processed_pages": "2", "restarts": "1",
		"last_page": "2", "last_page_digest": "d2", "last_response": "{}",
		"last_processed_ms": "1700000000000", "started_ms": "1699999999000",
		"expires_at": "1700001800", "next_available_at": "1700000300", "done": "1",
	})
	if state.ID != "s1" || state.UserID != 3 || state.AuthorizationID != 9 || state.Generation != 2 ||
		state.ExpectedPage != 3 || state.Inserted != 42 || state.Restarts != 1 || !state.Done {
		t.Fatalf("会话反序列化异常: %+v", state)
	}
	if state.LastProcessedMS != 1700000000000 || state.ExpiresAt != 1700001800 {
		t.Fatalf("会话时间字段异常: %+v", state)
	}
	// 非法数字按 0 处理，且 done=0 时为 false。
	empty := decodeSyncSession(map[string]string{"id": "s2", "done": "0", "inserted": "bad"})
	if empty.Inserted != 0 || empty.Done {
		t.Fatalf("异常字段兜底失败: %+v", empty)
	}
}

func TestResolveSyncBinding(t *testing.T) {
	s := &ClientSyncService{}
	identity := &contracts.PluginTokenInfo{UserID: 3, Platform: "LuoGu", OjUID: "1904399"}

	platform, uid, err := s.resolveSyncBinding(context.Background(), identity, &ClientSyncStartRequest{})
	if err != nil || platform != spiderpkg.LuoGu || uid != "1904399" {
		t.Fatalf("默认洛谷绑定解析异常: platform=%q uid=%q err=%v", platform, uid, err)
	}
	platform, uid, err = s.resolveSyncBinding(context.Background(), identity, &ClientSyncStartRequest{Platform: "QOJ", OJUID: "alice"})
	if err != nil || platform != spiderpkg.QOJ || uid != "alice" {
		t.Fatalf("QOJ 解析异常: platform=%q uid=%q err=%v", platform, uid, err)
	}
	// 请求 UID 与设备授权 UID 不一致时回退授权 UID（防止串号同步）。
	platform, uid, err = s.resolveSyncBinding(context.Background(), identity, &ClientSyncStartRequest{Platform: "luogu", OJUID: "123"})
	if err != nil || platform != spiderpkg.LuoGu || uid != "1904399" {
		t.Fatalf("UID 不一致回退异常: platform=%q uid=%q err=%v", platform, uid, err)
	}
	_, _, err = s.resolveSyncBinding(context.Background(), identity, &ClientSyncStartRequest{Platform: "CodeForces"})
	wantSyncError(t, err, 400, "INVALID_PLATFORM")
}

func TestNormalizeSyncPlatformAndSubject(t *testing.T) {
	if normalizeSyncPlatform("qoj") != spiderpkg.QOJ || normalizeSyncPlatform("") != spiderpkg.LuoGu {
		t.Fatal("平台归一化异常")
	}
	if syncSubject(spiderpkg.LuoGu, "1904399") != "1904399" {
		t.Fatal("洛谷 subject 应为纯 UID")
	}
	if syncSubject(spiderpkg.QOJ, "alice") != "QOJ:alice" {
		t.Fatal("QOJ subject 应加前缀")
	}
}

func luoguRecord(id string) ClientSyncRecord {
	return ClientSyncRecord{
		SubmitID: id, SubmitTime: 1_800_000_000, Status: 12, Language: 2,
		Problem: &ClientSyncProblem{PID: "P1001", Title: "A+B Problem", Difficulty: 1},
	}
}

func TestValidatePageRequestLuogu(t *testing.T) {
	now := time.Unix(1_800_000_100, 0).UTC()
	state := &clientSyncSession{Platform: spiderpkg.LuoGu, OJUID: "1904399"}
	req := &ClientSyncPageRequest{Page: 1, RemoteCount: 21, PerPage: 20, Records: []ClientSyncRecord{}}
	for i := 0; i < 20; i++ {
		req.Records = append(req.Records, luoguRecord(strconv.Itoa(1000+i)))
	}
	if err := (&ClientSyncService{}).validatePageRequest(state, req, now); err != nil {
		t.Fatalf("合法洛谷页被拒绝: %v", err)
	}
	// 最后一页只应有 1 条；给 20 条应判非法。
	bad := *req
	bad.Page = 2
	if err := (&ClientSyncService{}).validatePageRequest(state, &bad, now); err == nil {
		t.Fatal("末页条数不符必须拒绝")
	}
	// per_page 超过 20。
	bad = *req
	bad.PerPage = 21
	bad.Records = bad.Records[:20]
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "LUOGU_LAYOUT_CHANGED")
	// remote_count 超过 10,000,000。
	bad = *req
	bad.RemoteCount = clientSyncMaxRemote + 1
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "LUOGU_LAYOUT_CHANGED")
	// 重复 submit_id。
	bad = *req
	bad.Records = append([]ClientSyncRecord{}, req.Records...)
	bad.Records[1] = bad.Records[0]
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "LUOGU_LAYOUT_CHANGED")
	// 平台与会话不匹配。
	bad = *req
	bad.Platform = spiderpkg.QOJ
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "CONNECT_REQUIRED")
	// UID 与绑定不一致。
	bad = *req
	bad.OJUID = "999"
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 409, "LUOGU_UID_MISMATCH")
}

func qojRecord(id string) ClientSyncRecord {
	return ClientSyncRecord{
		SubmitID: id, Verdict: "Accepted", LanguageName: "C++17", SubmitTimeText: "2026-12-01 12:00:00",
		Problem: &ClientSyncProblem{PID: "1001", Title: "A+B"},
	}
}

func TestValidatePageRequestQOJ(t *testing.T) {
	now := time.Unix(1_800_000_100, 0).UTC()
	state := &clientSyncSession{Platform: spiderpkg.QOJ, OJUID: "alice"}
	req := &ClientSyncPageRequest{Page: 1, RemoteCount: 0, PerPage: 100, Records: []ClientSyncRecord{qojRecord("1"), qojRecord("2")}}
	if err := (&ClientSyncService{}).validatePageRequest(state, req, now); err != nil {
		t.Fatalf("合法 QOJ 页被拒绝: %v", err)
	}
	bad := *req
	bad.Records = []ClientSyncRecord{qojRecord("1")}
	bad.HasNext = true
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "QOJ_LAYOUT_CHANGED")
	bad = *req
	bad.Records = []ClientSyncRecord{qojRecord("1"), {SubmitID: "2", Verdict: "", LanguageName: "C++", Problem: &ClientSyncProblem{PID: "1001"}}}
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 400, "QOJ_LAYOUT_CHANGED")
	bad = *req
	bad.OJUID = "bob"
	wantSyncError(t, (&ClientSyncService{}).validatePageRequest(state, &bad, now), 409, "QOJ_ACCOUNT_MISMATCH")
}

func TestSyncRecordsToSubmitLogs(t *testing.T) {
	logs, err := syncRecordsToSubmitLogs(7, spiderpkg.LuoGu, []ClientSyncRecord{luoguRecord("1001")})
	if err != nil || len(logs) != 1 {
		t.Fatalf("洛谷记录转换失败: logs=%v err=%v", logs, err)
	}
	if logs[0].Platform != spiderpkg.LuoGu || logs[0].SubmitID != "1001" || logs[0].Verdict != "AC" ||
		logs[0].ProblemKey != "P1001" || logs[0].Language == "" || logs[0].UserID != 7 {
		t.Fatalf("洛谷记录字段异常: %+v", logs[0])
	}
	logs, err = syncRecordsToSubmitLogs(7, spiderpkg.QOJ, []ClientSyncRecord{qojRecord("2001")})
	if err != nil || len(logs) != 1 || logs[0].Verdict != "AC" || logs[0].ProblemKey != "1001" {
		t.Fatalf("QOJ 记录转换失败: logs=%v err=%v", logs, err)
	}
	bad := qojRecord("2002")
	bad.Verdict = ""
	if _, err := syncRecordsToSubmitLogs(7, spiderpkg.QOJ, []ClientSyncRecord{bad}); err == nil {
		t.Fatal("空 QOJ verdict 必须拒绝")
	}
}

func TestPluginSyncOperationDetailWhitelist(t *testing.T) {
	detail := pluginSyncOperationDetail(9, spiderpkg.LuoGu, "1904399", "sess-1", 42, 100)
	wantKeys := map[string]struct{}{
		"authorizationId": {}, "platform": {}, "ojUid": {}, "sessionId": {}, "inserted": {}, "remoteCount": {},
	}
	if len(detail) != len(wantKeys) {
		t.Fatalf("审计摘要字段数 = %d, want %d（禁止夹带 token/Cookie/HTML）", len(detail), len(wantKeys))
	}
	for key := range detail {
		if _, ok := wantKeys[key]; !ok {
			t.Fatalf("审计摘要出现白名单外字段 %q", key)
		}
	}
	encoded, _ := json.Marshal(detail)
	lower := strings.ToLower(string(encoded))
	for _, banned := range []string{"token", "cookie", "html", "password"} {
		if strings.Contains(lower, banned) {
			t.Fatalf("审计摘要不得包含 %q: %s", banned, lower)
		}
	}
}

// forbiddenSyncWriteTables 是 JUFE 不存在的 goalgo 表 / 明确禁止写入的汇总表（v5 §6.3 写入红线）。
var forbiddenSyncWriteTables = []string{
	"daily_user_stats",
	"user_ac_problems",
	"user_ac_problem_days",
	"user_problem_status",
	"user_platform_stats",
	"user_platform_daily_stats",
}

// TestSyncWriteTablesWhitelist 扫描 B3 的两个实现文件，确保写入只落在 submit_logs /
// user_solved_problems 以及本卡新增的审计/回执/断点/状态表，没有 goalgo 的 4 张汇总表。
func TestSyncWriteTablesWhitelist(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	files := []string{
		filepath.Join(root, "app", "core_data", "internal", "service", "client_sync.go"),
		filepath.Join(root, "app", "core_data", "internal", "biz", "service", "client_sync_import.go"),
	}
	fset := token.NewFileSet()
	sawSubmitLogs, sawSolved := false, false
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", path, err)
		}
		if strings.Contains(string(src), "INSERT INTO submit_logs") || strings.Contains(string(src), "CreateInBatches(&logs") {
			sawSubmitLogs = true
		}
		if strings.Contains(string(src), "solvedProblemsIncrementalStatements") {
			sawSolved = true
		}
		f, parseErr := parser.ParseFile(fset, path, src, 0)
		if parseErr != nil {
			t.Fatalf("解析 %s 失败: %v", path, parseErr)
		}
		ast.Inspect(f, func(node ast.Node) bool {
			lit, okLit := node.(*ast.BasicLit)
			if !okLit || lit.Kind != token.STRING {
				return true
			}
			lower := strings.ToLower(lit.Value)
			for _, banned := range forbiddenSyncWriteTables {
				if strings.Contains(lower, banned) {
					t.Fatalf("%s 出现禁止写入的表 %q（v5 §6.3 写入红线）", path, banned)
				}
			}
			return true
		})
	}
	if !sawSubmitLogs || !sawSolved {
		t.Fatalf("未找到 submit_logs / user_solved_problems 写入路径: submit=%v solved=%v", sawSubmitLogs, sawSolved)
	}
}

func TestSyncBadRequestReasonPerPlatform(t *testing.T) {
	if reason := kerrors.Reason(clientSyncBadRequest(spiderpkg.QOJ, "x")); reason != "QOJ_LAYOUT_CHANGED" {
		t.Fatalf("QOJ 错误码 = %q", reason)
	}
	if reason := kerrors.Reason(clientSyncBadRequest(spiderpkg.LuoGu, "x")); reason != "LUOGU_LAYOUT_CHANGED" {
		t.Fatalf("洛谷错误码 = %q", reason)
	}
	if code := int(kerrors.Code(clientSyncBadRequest(spiderpkg.LuoGu, "x"))); code != http.StatusBadRequest {
		t.Fatalf("HTTP code = %d", code)
	}
}

func TestValidateStartRequest(t *testing.T) {
	identity := &contracts.PluginTokenInfo{UserID: 3, ClientKind: "userscript"}
	valid := &ClientSyncStartRequest{
		ClientKind: "userscript", ClientVersion: "1.0.0",
		RequestID: strings.Repeat("r", 43), Platform: "LuoGu", OJUID: "1904399",
	}
	if err := validateStartRequest(valid, identity); err != nil {
		t.Fatalf("合法 start 请求被拒绝: %v", err)
	}
	cases := []struct {
		name   string
		reason string
		mutate func(*ClientSyncStartRequest)
	}{
		{"客户端类型错误", "INVALID_CLIENT_KIND", func(r *ClientSyncStartRequest) { r.ClientKind = "chrome" }},
		{"客户端版本为空", "INVALID_CLIENT_VERSION", func(r *ClientSyncStartRequest) { r.ClientVersion = " " }},
		{"requestId 非 43 字符", "INVALID_REQUEST", func(r *ClientSyncStartRequest) { r.RequestID = "short" }},
	}
	for _, tc := range cases {
		req := *valid
		tc.mutate(&req)
		wantSyncError(t, validateStartRequest(&req, identity), 400, tc.reason)
	}
	if err := validateStartRequest(nil, identity); kerrors.Reason(err) != "INVALID_REQUEST" {
		t.Fatalf("nil 请求应拒绝: %v", err)
	}
}

// TestSyncSessionRejectReason 验证撤销授权后 Page 被拒（P1-1），以及 done 会话 Page 仍拒绝（P1-4）。
func TestSyncSessionRejectReason(t *testing.T) {
	active := &clientSyncSession{Status: "running"}
	if err := syncSessionRejectReason(active, false); err != nil {
		t.Fatalf("运行中会话不应被拒绝: %v", err)
	}
	for _, tc := range []struct {
		name    string
		state   *clientSyncSession
		revoked bool
		reason  string
	}{
		{"授权已撤销", active, true, "SESSION_TERMINATED"},
		{"会话已终止", &clientSyncSession{Status: "terminated", Done: true}, false, "SESSION_TERMINATED"},
		{"会话已完成", &clientSyncSession{Status: "running", Done: true}, false, "SESSION_EXPIRED"},
		{"会话不存在", nil, false, "SESSION_EXPIRED"},
	} {
		err := syncSessionRejectReason(tc.state, tc.revoked)
		if kerrors.Reason(err) != tc.reason {
			t.Fatalf("%s: reason = %q, want %q", tc.name, kerrors.Reason(err), tc.reason)
		}
		if code := int(kerrors.Code(err)); code != http.StatusUnauthorized {
			t.Fatalf("%s: HTTP code = %d, want 401", tc.name, code)
		}
	}
}

// TestStartNextAvailableAtIsImmediate 验证 P1-2：创建会话不写 5 分钟冷却，响应 nextAvailableAt 立即生效。
func TestStartNextAvailableAtIsImmediate(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if got := nextAvailableAtForStart(now); got != now.Unix() {
		t.Fatalf("nextAvailableAtForStart = %d, want %d（不写冷却）", got, now.Unix())
	}
}

// TestSyncCompletionReasonEmptyHistory 验证 P1-3：洛谷空历史账号 remote_count=0 第 1 页即完成。
func TestSyncCompletionReasonEmptyHistory(t *testing.T) {
	state := &clientSyncSession{Platform: spiderpkg.LuoGu}
	req := &ClientSyncPageRequest{Page: 1, RemoteCount: 0, PerPage: 20, Records: nil}
	if got := syncCompletionReason(state, req); got != bizservice.ClientSyncCompletionRemoteEnd {
		t.Fatalf("空历史账号 completionReason = %q, want remote_end", got)
	}
	if got := syncCompletionReason(state, &ClientSyncPageRequest{Page: 2, RemoteCount: 0, PerPage: 20}); got != "" {
		t.Fatalf("非第 1 页 completionReason = %q, want 空", got)
	}
}

// TestBuildSyncStatusReplyDoneRecoverable 验证 P1-4：done/terminated 会话仍可经 Status 幂等读取最终结果。
func TestBuildSyncStatusReplyDoneRecoverable(t *testing.T) {
	done := &clientSyncSession{
		ID: "s1", Platform: spiderpkg.LuoGu, Done: true, Inserted: 42,
		ProcessedPages: 2, RemoteCount: 40, PerPage: 20,
		LastResponse: `{"connected":true,"done":true,"completionReason":"remote_end"}`,
	}
	reply := buildSyncStatusReply(done)
	if !reply.Done || reply.CompletionReason != "remote_end" || reply.Inserted != 42 || !reply.Connected {
		t.Fatalf("done 会话 status 回复异常: %+v", reply)
	}
	terminated := &clientSyncSession{ID: "s2", Platform: spiderpkg.LuoGu, Done: true, Status: "terminated"}
	if got := buildSyncStatusReply(terminated); !got.Done {
		t.Fatalf("terminated 会话 status 必须返回 done=true: %+v", got)
	}
}
