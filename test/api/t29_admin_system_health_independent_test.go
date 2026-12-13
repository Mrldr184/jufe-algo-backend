package api_test

// 独立验证（t29）· ADMIN 系统健康接口（L3，真二进制 + 真 PG）。
//
// 期望来源（只读契约与 08 §2.3）：
//   - 权限：仅 ADMIN（admin.system_health）；匿名 401、学生/教师/助教 403 PERMISSION_DENIED；
//   - 形状：body 与 /healthz 同一份快照逐字段一致；version 非空；migration.version 为整数；
//     river.queued 为非负整数；健康库上 status=ok / db=ok / migration.ok=true；
//   - 契约：真实 200 响应与 401/403 problem 体分别用 OpenAPI 文档校验（L3+L4 合流）。
//
// 与 t27 的用例互补：这里额外覆盖 ASSISTANT 403、严格 key 集合与 JSON 类型、
// 以及「真实响应过 schema」而不是只校验手工样本。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"testing"

	"jufe-algo/test/contractkit"
	"jufe-algo/test/testutil"
)

// decodeJSONNumbers decodes one JSON object keeping integer lexemes.
func decodeJSONNumbers(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return object
}

// requireExactObjectKeys asserts an object has exactly the given keys.
func requireExactObjectKeys(t *testing.T, label string, object map[string]any, keys ...string) {
	t.Helper()
	if len(object) != len(keys) {
		t.Fatalf("%s keys = %v, want exactly %v", label, object, keys)
	}
	for _, key := range keys {
		if _, ok := object[key]; !ok {
			t.Fatalf("%s missing key %q: %v", label, key, object)
		}
	}
}

// requireJSONInteger asserts a json.Number is a base-10 integer within [min,max].
func requireJSONInteger(t *testing.T, label string, value any, min int64) int64 {
	t.Helper()
	number, ok := value.(json.Number)
	if !ok {
		t.Fatalf("%s = %v (%T), want a JSON number", label, value, value)
	}
	text := number.String()
	for _, forbidden := range []string{".", "e", "E", "+"} {
		if bytes.Contains([]byte(text), []byte(forbidden)) {
			t.Fatalf("%s = %s, want an integer literal", label, text)
		}
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		t.Fatalf("%s = %s is not an int64: %v", label, text, err)
	}
	if parsed < min {
		t.Fatalf("%s = %d, want >= %d", label, parsed, min)
	}
	return parsed
}

// TestAdminSystemHealthIndependentPermissions covers the role matrix incl. ASSISTANT.
func TestAdminSystemHealthIndependentPermissions(t *testing.T) {
	testutil.RequirePostgres(t, "ADMIN 系统健康权限（独立）")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	resp, body := st.do(t, http.MethodGet, "/api/admin/system/health", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ADMIN = %d, want 200; body=%s", resp.StatusCode, body)
	}

	spec, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI: %v", err)
	}
	for _, fixture := range []struct{ username, name, role string }{
		{"t29_perm_student", "独立学生", "STUDENT"},
		{"t29_perm_teacher", "独立教师", "TEACHER"},
		{"t29_perm_assistant", "独立助教", "ASSISTANT"},
	} {
		seedLoginUser(t, dsn, fixture.username, fixture.name, fixture.role, "ACTIVE", nil)
		client, csrf := loginInto(t, st, fixture.username)
		resp, body = client.do(t, http.MethodGet, "/api/admin/system/health", nil, csrf)
		requireProblemCode(t, resp, body, http.StatusForbidden, "PERMISSION_DENIED",
			fixture.role+" GET /api/admin/system/health")
		if err := contractkit.CheckProblem(spec, "getAdminSystemHealth", http.StatusForbidden,
			resp.Header, body, "PERMISSION_DENIED"); err != nil {
			t.Errorf("%s 403 body violates the problem contract: %v", fixture.role, err)
		}
	}

	resp, body = freshClient(t, st).do(t, http.MethodGet, "/api/admin/system/health", nil, "")
	requireProblemCode(t, resp, body, http.StatusUnauthorized, "UNAUTHENTICATED",
		"anonymous GET /api/admin/system/health")
	if err := contractkit.CheckProblem(spec, "getAdminSystemHealth", http.StatusUnauthorized,
		resp.Header, body, "UNAUTHENTICATED"); err != nil {
		t.Errorf("anonymous 401 body violates the problem contract: %v", err)
	}
}

// TestAdminSystemHealthIndependentShapeAndSnapshot pins the exact JSON shape and
// proves the response is the same snapshot /healthz serves (same collector).
func TestAdminSystemHealthIndependentShapeAndSnapshot(t *testing.T) {
	testutil.RequirePostgres(t, "ADMIN 系统健康形状（独立）")
	st, _ := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	healthzResp, healthzBody := freshClient(t, st).do(t, http.MethodGet, "/healthz", nil, "")
	if healthzResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200; body=%s", healthzResp.StatusCode, healthzBody)
	}

	resp, body := st.do(t, http.MethodGet, "/api/admin/system/health", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/system/health = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}

	fromHealthz := decodeJSONNumbers(t, healthzBody)
	fromAdmin := decodeJSONNumbers(t, body)

	// 五个基础字段与 /healthz **逐字段一致**（同一份采集实现）；sources 是后台独有的
	// 追加段（08 §2.7-8），所以这里按字段比而不是整份 DeepEqual——/healthz 的 body
	// 必须仍是 08 §2.3 的五个字段。
	for _, member := range []string{"status", "db", "migration", "river", "version"} {
		if !reflect.DeepEqual(fromAdmin[member], fromHealthz[member]) {
			t.Fatalf("admin %s = %v, want identical to /healthz %v", member, fromAdmin[member], fromHealthz[member])
		}
	}
	requireExactObjectKeys(t, "healthz", fromHealthz, "status", "db", "migration", "river", "version")
	requireExactObjectKeys(t, "admin health", fromAdmin,
		"status", "db", "migration", "river", "version", "sources")
	status, _ := fromAdmin["status"].(string)
	db, _ := fromAdmin["db"].(string)
	if status != "ok" || db != "ok" {
		t.Fatalf("healthy server = status %q / db %q, want ok/ok", status, db)
	}
	version, _ := fromAdmin["version"].(string)
	if version == "" {
		t.Fatal("version is empty; the binary version must be visible to the admin page")
	}

	migration, ok := fromAdmin["migration"].(map[string]any)
	if !ok {
		t.Fatalf("migration = %T, want a JSON object", fromAdmin["migration"])
	}
	requireExactObjectKeys(t, "migration", migration, "version", "ok")
	migrationVersion := requireJSONInteger(t, "migration.version", migration["version"], 1)
	if migrationVersion < 1 {
		t.Fatalf("migration.version = %d, want a real applied migration", migrationVersion)
	}
	if migrationOK, _ := migration["ok"].(bool); !migrationOK {
		t.Fatal("migration.ok = false on a freshly migrated test database")
	}

	river, ok := fromAdmin["river"].(map[string]any)
	if !ok {
		t.Fatalf("river = %T, want a JSON object", fromAdmin["river"])
	}
	requireExactObjectKeys(t, "river", river, "queued")
	requireJSONInteger(t, "river.queued", river["queued"], 0)

	// sources：每个接线了探测的平台一条（当前 ATCODER），字段与类型钉死。
	// 新库还没跑过同步，所以状态只要求落在 ok/stale/unknown 三态，不要求一定是 ok。
	sources, ok := fromAdmin["sources"].([]any)
	if !ok || len(sources) == 0 {
		t.Fatalf("admin sources = %v, want a non-empty array", fromAdmin["sources"])
	}
	sawAtCoder := false
	for _, raw := range sources {
		source, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("source = %T, want a JSON object", raw)
		}
		requireExactObjectKeys(t, "source", source,
			"platform", "status", "last_upstream_at", "checked_at", "consecutive_empty", "last_error")
		platform, _ := source["platform"].(string)
		if platform == "" {
			t.Fatalf("source platform = %v, want a platform code", source["platform"])
		}
		if platform == "ATCODER" {
			sawAtCoder = true
		}
		switch source["status"] {
		case "ok", "stale", "unknown":
		default:
			t.Fatalf("source %s status = %v, want ok/stale/unknown", platform, source["status"])
		}
		requireJSONInteger(t, "source.consecutive_empty", source["consecutive_empty"], 0)
	}
	if !sawAtCoder {
		t.Fatalf("admin sources = %v, want the wired ATCODER reading", sources)
	}

	// 真实响应必须过 OpenAPI（不是只把手写样本过一遍）。
	spec, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI: %v", err)
	}
	contractkit.AssertResponse(t, spec, "getAdminSystemHealth", http.StatusOK, resp.Header, body)
}
