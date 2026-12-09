package api_test

// W7-02 P2 补测（矩阵 E 组零测试 operation + G-12/G-20/G-33）：
// OPS system-configs / operation-logs、成就、任务红点与对象任务汇总、
// 赛历 phase 闭区间、班级归档/合并、名单导入 5MB 上限。
// 全部从 08 §2.5/§2.16/§2.17、private.yaml 推导，打真实二进制 + 真实 PG（L3）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

// doRaw performs one request with a caller-provided body/content type.
func (s *stack) doRaw(t *testing.T, method, path, csrf string, body io.Reader, contentType string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, s.baseURL+path, body)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	s.injectClientIP(req)
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp, payload
}

// getBody performs an authenticated GET and returns the body.
func getBody(t *testing.T, st *stack, path, csrf string) []byte {
	t.Helper()
	_, payload := st.do(t, http.MethodGet, path, nil, csrf)
	return payload
}

// createClass posts one class and returns its id + summary map.
func createClass(t *testing.T, st *stack, csrf, classType, name string) (string, map[string]any) {
	t.Helper()
	resp, payload := st.do(t, http.MethodPost, "/api/classes", map[string]any{"type": classType, "name": name}, csrf)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create class %q = %d, want 201; body=%s", name, resp.StatusCode, payload)
	}
	body := decodeBodyMap(t, payload)
	return body["id"].(string), body
}

// seedActiveUser inserts one ACTIVE user row (not login-capable) and returns its id.
func seedActiveUser(t *testing.T, dsn, username string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES (gen_random_uuid(), $1, $1, 'STUDENT', 'ACTIVE', 'x')
		RETURNING id::text`, username).Scan(&id); err != nil {
		t.Fatalf("seed user %q: %v", username, err)
	}
	return id
}

// TestOpsSystemConfigsAndLogs covers GET /api/system-configs(?/{key}) 与
// GET /api/operation-logs：ADMIN 200、非 ADMIN 403、列表不回显 value、
// 单键读取原值/不存在 404、日志按 action/target 过滤、from >= to 400。
func TestOpsSystemConfigsAndLogs(t *testing.T) {
	testutil.RequirePostgres(t, "后台配置与审计查询")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	conn := testutil.Connect(t, dsn)
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO ops.system_configs (key, value) VALUES ('w7t2.secret_key', '{"secret":"s3cr3t"}'::jsonb)`); err != nil {
		t.Fatalf("seed system config: %v", err)
	}

	// 列表：只回 key/updated_at/updated_by，按 key 升序，绝不回显 value。
	resp, payload := st.do(t, http.MethodGet, "/api/system-configs", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("configs list = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if strings.Contains(string(payload), "s3cr3t") {
		t.Fatalf("configs list leaked value: %s", payload)
	}
	var keys []map[string]any
	if err := json.Unmarshal(payload, &keys); err != nil {
		t.Fatalf("decode config keys: %v (%s)", err, payload)
	}
	names := make([]string, 0, len(keys))
	found := false
	for _, item := range keys {
		name, _ := item["key"].(string)
		names = append(names, name)
		if name == "w7t2.secret_key" {
			found = true
			if _, hasValue := item["value"]; hasValue {
				t.Fatalf("config key row must not include value: %v", item)
			}
		}
	}
	if !found {
		t.Fatalf("config list missing w7t2.secret_key: %v", names)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("config keys must be sorted ascending: %v", names)
	}

	// 单键读取：value 原样返回；不存在 404。
	resp, payload = st.do(t, http.MethodGet, "/api/system-configs/w7t2.secret_key", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get config = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	single := decodeBodyMap(t, payload)
	value, _ := single["value"].(map[string]any)
	if value["secret"] != "s3cr3t" {
		t.Fatalf("config value = %v, want {secret:s3cr3t}", single["value"])
	}
	resp, payload = st.do(t, http.MethodGet, "/api/system-configs/w7t2.missing", nil, "")
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "missing system config")

	// 非 ADMIN 一律 403（先判权限，不暴露键存在性）。
	studentID := seedLoginUser(t, dsn, "w7t2_ops_student", "后台学生", "STUDENT", "ACTIVE", nil, nil)
	studentClient, studentCSRF := loginInto(t, st, "w7t2_ops_student")
	_ = studentID
	for _, path := range []string{"/api/system-configs", "/api/system-configs/w7t2.secret_key"} {
		resp, payload = studentClient.do(t, http.MethodGet, path, nil, studentCSRF)
		requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "student "+path)
	}

	// 制造一条可过滤的审计行：管理员建班（admin.class.create）。
	classID, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 审计班")
	resp, payload = st.do(t, http.MethodGet,
		"/api/operation-logs?action=admin.class.create&target_type=class&target_id="+classID+"&limit=5", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operation logs = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	logs := decodeBodyMap(t, payload)
	items, _ := logs["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("filtered logs = %v, want exactly 1 (action+target)", logs["items"])
	}
	row := items[0].(map[string]any)
	if row["action"] != "admin.class.create" || row["target_id"] != classID {
		t.Fatalf("audit row = %v, want action=admin.class.create target_id=%s", row, classID)
	}
	if _, ok := row["detail"].(map[string]any); !ok {
		t.Fatalf("audit detail = %v, want a JSON object", row["detail"])
	}
	// 过滤条件组合错误：from >= to → 400。
	now := time.Now().UTC()
	resp, payload = st.do(t, http.MethodGet, fmt.Sprintf(
		"/api/operation-logs?from=%s&to=%s", now.Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)), nil, "")
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "logs from>=to")
	// 非 ADMIN 403。
	resp, payload = studentClient.do(t, http.MethodGet, "/api/operation-logs", nil, studentCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "student operation logs")
}

// TestAchievementsAndTaskBadges covers GET /api/achievements 与
// GET /api/task-badge-counts：登录用户 200、结构契约、隐藏成就未解锁不泄露条件、匿名 401。
func TestAchievementsAndTaskBadges(t *testing.T) {
	testutil.RequirePostgres(t, "成就与任务红点")
	st, dsn := startServer(t)
	_ = st.unlockAdmin(t)
	seedLoginUser(t, dsn, "w7t2_ach_student", "成就学生", "STUDENT", "ACTIVE", nil, nil)
	studentClient, _ := loginInto(t, st, "w7t2_ach_student")

	resp, payload := studentClient.do(t, http.MethodGet, "/api/achievements", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("achievements = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	achievements := decodeBodyMap(t, payload)
	ruleVersion, _ := achievements["rule_version"].(string)
	if ruleVersion == "" {
		t.Fatalf("rule_version = %v, want non-empty", achievements["rule_version"])
	}
	items, _ := achievements["items"].([]any)
	if len(items) == 0 {
		t.Fatal("achievements items must not be empty")
	}
	hiddenUnlocked, hiddenLocked := 0, 0
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("achievement item = %v, want object", raw)
		}
		for _, field := range []string{"key", "title", "hidden", "unlocked", "progress"} {
			if _, present := item[field]; !present {
				t.Fatalf("achievement item missing %q: %v", field, item)
			}
		}
		if item["hidden"] == true {
			if item["unlocked"] == true {
				hiddenUnlocked++
			} else {
				hiddenLocked++
				if item["description"] != nil || item["target"] != nil {
					t.Fatalf("locked hidden achievement leaks condition: %v", item)
				}
			}
		}
		if item["unlocked"] == true && item["unlocked_at"] == nil {
			t.Fatalf("unlocked achievement without unlocked_at: %v", item)
		}
	}
	if hiddenLocked == 0 {
		t.Fatal("catalog must contain at least one locked hidden achievement (附录 G)")
	}
	_ = hiddenUnlocked

	// 任务红点：新用户 0；匿名 401。
	resp, payload = studentClient.do(t, http.MethodGet, "/api/task-badge-counts", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("task badge = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	badge := decodeBodyMap(t, payload)
	if badge["unfinished_count"] != float64(0) {
		t.Fatalf("unfinished_count = %v, want 0", badge["unfinished_count"])
	}
	resp, payload = (&stack{baseURL: st.baseURL, client: &http.Client{Timeout: st.client.Timeout}}).do(
		t, http.MethodGet, "/api/task-badge-counts", nil, "")
	requireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous task badge")
}

// TestTaskTargetSummary covers GET /api/task-targets/{type}/{id}/summary:
// staff/成员 200（空汇总）、非成员学生 403、对象不存在 404、非法 type 400。
func TestTaskTargetSummary(t *testing.T) {
	testutil.RequirePostgres(t, "对象任务汇总")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	classID, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 汇总班")
	seedActiveUser(t, dsn, "w7t2_summary_outsider")

	resp, payload := st.do(t, http.MethodGet, "/api/task-targets/CLASS/"+classID+"/summary", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("target summary = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	page := decodeBodyMap(t, payload)
	if items, _ := page["items"].([]any); len(items) != 0 {
		t.Fatalf("empty class summary items = %v, want []", page["items"])
	}

	// 非成员学生 → 403（修复旧 IDOR：staff 或对象成员才可读）。
	seedLoginUser(t, dsn, "w7t2_summary_student", "汇总外班学生", "STUDENT", "ACTIVE", nil, nil)
	studentClient, _ := loginInto(t, st, "w7t2_summary_student")
	resp, payload = studentClient.do(t, http.MethodGet, "/api/task-targets/CLASS/"+classID+"/summary", nil, "")
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "outsider target summary")

	// 对象不存在 404；非法 type 400。
	resp, payload = st.do(t, http.MethodGet, "/api/task-targets/CLASS/01930000-0000-7000-8000-000000000404/summary", nil, "")
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "missing class summary")
	// 非法 path enum → 400 INVALID_ARGUMENT（path 参数是请求形状错误，R30-5；
	// body enum 才走 422 UNPROCESSABLE）。
	resp, payload = st.do(t, http.MethodGet, "/api/task-targets/BOGUS/"+classID+"/summary", nil, "")
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "bad target type")
}

// TestContestCalendarPhaseG20 covers private.yaml#getContestCalendar + 08 §2.16-2:
// phase 为闭区间计算值（结束前 RUNNING、结束后 FINISHED、开始前 UPCOMING），
// phase/platform/from-to 过滤与 limit 边界。
func TestContestCalendarPhaseG20(t *testing.T) {
	testutil.RequirePostgres(t, "赛历 phase 边界")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	_ = adminCSRF
	conn := testutil.Connect(t, dsn)
	type seeded struct {
		id       string
		platform string
		phase    string
	}
	rows := []seeded{
		{"", "CODEFORCES", "RUNNING"},
		{"", "ATCODER", "FINISHED"},
		{"", "NOWCODER", "UPCOMING"},
	}
	// RUNNING 的 end_at 只留 3s 余量，验证「结束前仍是 RUNNING」（闭区间左半段）；
	// 精确 now==end_at 由 L1 TestPhaseBoundaries 覆盖（HTTP 层无法冻结时钟）。
	windows := []string{
		"now() - interval '1 hour', now() + interval '3 seconds'",
		"now() - interval '2 days', now() - interval '1 day'",
		"now() + interval '1 day', now() + interval '2 days'",
	}
	for i, row := range rows {
		if err := conn.QueryRow(context.Background(), fmt.Sprintf(`
			INSERT INTO ojdata.contest_calendar (id, platform, external_contest_id, title, url, start_at, end_at)
			VALUES (gen_random_uuid(), $1, $2, $3, '', %s) RETURNING id::text`, windows[i]),
			row.platform, "w7t2-ext-"+row.platform, "赛历 "+row.platform).Scan(&rows[i].id); err != nil {
			t.Fatalf("seed calendar row %d: %v", i, err)
		}
	}

	all := decodeBodyMap(t, getBody(t, st, "/api/contest-calendar?limit=200", ""))
	items, _ := all["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("calendar items = %d, want 3: %v", len(items), all["items"])
	}
	byID := make(map[string]string, 3)
	for _, raw := range items {
		item := raw.(map[string]any)
		byID[item["id"].(string)] = item["phase"].(string)
	}
	for _, row := range rows {
		if got := byID[row.id]; got != row.phase {
			t.Fatalf("calendar phase for %s = %q, want %q", row.platform, got, row.phase)
		}
	}

	// phase 过滤：只回对应阶段。
	for _, row := range rows {
		body := decodeBodyMap(t, getBody(t, st, "/api/contest-calendar?phase="+row.phase+"&limit=200", ""))
		filtered, _ := body["items"].([]any)
		if len(filtered) != 1 {
			t.Fatalf("phase=%s items = %v, want exactly [%s]", row.phase, body["items"], row.id)
		}
		if filtered[0].(map[string]any)["id"] != row.id {
			t.Fatalf("phase=%s item = %v, want %s", row.phase, filtered[0], row.id)
		}
	}
	// platform 过滤。
	body := decodeBodyMap(t, getBody(t, st, "/api/contest-calendar?platform=ATCODER&limit=200", ""))
	platformItems, _ := body["items"].([]any)
	if len(platformItems) != 1 || platformItems[0].(map[string]any)["platform"] != "ATCODER" {
		t.Fatalf("platform=ATCODER items = %v", body["items"])
	}
	// from/to 区间：只命中 UPCOMING（+1d..+2d）。
	from := time.Now().UTC().Add(20 * time.Hour).Format(time.RFC3339)
	to := time.Now().UTC().Add(49 * time.Hour).Format(time.RFC3339)
	body = decodeBodyMap(t, getBody(t, st,
		"/api/contest-calendar?from="+from+"&to="+to+"&limit=200", ""))
	windowItems, _ := body["items"].([]any)
	if len(windowItems) != 1 || windowItems[0].(map[string]any)["platform"] != "NOWCODER" {
		t.Fatalf("from/to items = %v, want only NOWCODER", body["items"])
	}
	// limit 越界 → 400 INVALID_ARGUMENT：契约 schema 是 1..200（default 50），
	// 越界不得静默夹取（R30-2）；显式 limit=0 等价缺省仍走默认页。
	for _, limit := range []string{"201", "-1"} {
		resp, payload := st.do(t, http.MethodGet, "/api/contest-calendar?limit="+limit, nil, "")
		requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "calendar limit="+limit)
	}
}

// TestClassesArchiveMergeG12 covers private.yaml#deleteClass/#postClassMerge +
// 08 §2.5-2/3：有成员禁删 409、空班归档 204 且默认列表隐藏、合并迁成员并归档源班、
// 重复合并 409、目标不存在 404。
func TestClassesArchiveMergeG12(t *testing.T) {
	testutil.RequirePostgres(t, "班级归档与合并")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	withMember, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 有成员班")
	memberID := seedActiveUser(t, dsn, "w7t2_class_member")
	conn := testutil.Connect(t, dsn)
	if _, err := conn.Exec(context.Background(),
		`INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`, memberID, withMember); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	resp, payload := st.do(t, http.MethodDelete, "/api/classes/"+withMember, nil, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION", "delete class with members")

	// 空班 → 204 归档；默认列表只回 ACTIVE，status=ARCHIVED 可查。
	empty, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 空班")
	if resp, payload := st.do(t, http.MethodDelete, "/api/classes/"+empty, nil, adminCSRF); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete empty class = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	// 缺省省略 status 只返回 ACTIVE（显式 ARCHIVED 才查归档；R30-3），
	// 显式 status=ACTIVE 与缺省等价。
	defaultList := decodeBodyMap(t, getBody(t, st, "/api/classes?limit=100", ""))
	if strings.Contains(fmt.Sprint(defaultList["items"]), empty) {
		t.Fatalf("archived class must not appear in the default (ACTIVE) list: %v", defaultList["items"])
	}
	if !strings.Contains(fmt.Sprint(defaultList["items"]), withMember) {
		t.Fatalf("active class missing from the default (ACTIVE) list: %v", defaultList["items"])
	}
	activeList := decodeBodyMap(t, getBody(t, st, "/api/classes?status=ACTIVE&limit=100", ""))
	if strings.Contains(fmt.Sprint(activeList["items"]), empty) {
		t.Fatalf("archived class must not appear in status=ACTIVE list: %v", activeList["items"])
	}
	archivedList := decodeBodyMap(t, getBody(t, st, "/api/classes?status=ARCHIVED&limit=100", ""))
	if !strings.Contains(fmt.Sprint(archivedList["items"]), empty) {
		t.Fatalf("archived class missing from status=ARCHIVED list: %v", archivedList["items"])
	}

	// 合并：源班 1 名成员 → 目标班；源班归档、成员归属迁移。
	source, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 合并源")
	target, _ := createClass(t, st, adminCSRF, "ADMIN", "W7T2 合并目标")
	// memberships 以 user_id 为主键（一人一行），把该成员改挂到源班。
	if _, err := conn.Exec(context.Background(),
		`UPDATE org.memberships SET admin_class_id = $2 WHERE user_id = $1`, memberID, source); err != nil {
		t.Fatalf("seed source membership: %v", err)
	}
	resp, payload = st.do(t, http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": source, "target_class_id": target}, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("merge classes = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	merged := decodeBodyMap(t, payload)
	if merged["moved_members"] != float64(1) {
		t.Fatalf("moved_members = %v, want 1", merged["moved_members"])
	}
	sourceClass, _ := merged["source_class"].(map[string]any)
	targetClass, _ := merged["target_class"].(map[string]any)
	if sourceClass["status"] != "ARCHIVED" || targetClass["status"] != "ACTIVE" {
		t.Fatalf("merge statuses = source=%v target=%v", sourceClass["status"], targetClass["status"])
	}
	var movedClassID string
	if err := conn.QueryRow(context.Background(),
		`SELECT admin_class_id::text FROM org.memberships WHERE user_id = $1`, memberID).Scan(&movedClassID); err != nil {
		t.Fatalf("read membership after merge: %v", err)
	}
	if movedClassID != target {
		t.Fatalf("membership after merge = %s, want %s", movedClassID, target)
	}
	// 重复合并（源已归档）→ 409；目标不存在 → 404。
	resp, payload = st.do(t, http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": source, "target_class_id": target}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION", "repeat class merge")
	resp, payload = st.do(t, http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": target, "target_class_id": "01930000-0000-7000-8000-000000000777"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "merge missing target")
}

// TestRosterUploadTooLargeG33 covers private.yaml#postRosterImport 5MB 上限:
// multipart 文件超过 5MiB → 413 PAYLOAD_TOO_LARGE（不进入解析）。
func TestRosterUploadTooLargeG33(t *testing.T) {
	testutil.RequirePostgres(t, "名单导入 413")
	st, _ := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", "ADMIN"); err != nil {
		t.Fatalf("write kind: %v", err)
	}
	part, err := writer.CreateFormFile("file", "oversize.csv")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(bytes.Repeat([]byte("a"), 5*1024*1024+1)); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	resp, payload := st.doRaw(t, http.MethodPost, "/api/roster-imports", adminCSRF, &buf, writer.FormDataContentType())
	requireProblemCode(t, resp, payload, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "oversize roster upload")
}

// TestRosterUploadUnsupportedExtensionG43 covers private.yaml#postRosterImport R43:
// 扩展名既不是 .xlsx 也不是 .csv → 415 UNSUPPORTED_MEDIA_TYPE（媒体类型错误，
// 不是 400 INVALID_ARGUMENT；parser.UnsupportedMediaTypeError 由 ORG HTTP 边界映射）。
func TestRosterUploadUnsupportedExtensionG43(t *testing.T) {
	testutil.RequirePostgres(t, "名单导入 415")
	st, _ := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", "ADMIN"); err != nil {
		t.Fatalf("write kind: %v", err)
	}
	part, err := writer.CreateFormFile("file", "roster.txt")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write([]byte("2202507021,甲,信息,计科,W7")); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	resp, payload := st.doRaw(t, http.MethodPost, "/api/roster-imports", adminCSRF, &buf, writer.FormDataContentType())
	requireProblemCode(t, resp, payload, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE",
		"unsupported roster extension")
}
