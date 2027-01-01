package api_test

// ADMIN 系统健康读口 GET /api/admin/system/health（L3，真二进制 + 真 PG）。
//
// 一个用例锁住完整口径（合并原三项重复测试的全部断言）：
//  1) ADMIN 200 + application/json，五个字段与同一时刻 /healthz 逐字段一致、严格 key 集合与 JSON 类型；
//  2) 学生/教师/助教 403 PERMISSION_DENIED，未登录 401 UNAUTHENTICATED，problem 体过契约；
//  3) 真实 200 响应过 OpenAPI getAdminSystemHealth schema（不是只校验手写样本）。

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

func TestAdminSystemHealthHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "ADMIN 系统健康接口")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	spec, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI: %v", err)
	}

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
	for _, member := range []string{"status", "db", "migration", "river", "version"} {
		if !reflect.DeepEqual(fromAdmin[member], fromHealthz[member]) {
			t.Fatalf("admin %s = %v, want identical to /healthz %v", member, fromAdmin[member], fromHealthz[member])
		}
	}
	requireExactObjectKeys(t, "healthz", fromHealthz, "status", "db", "migration", "river", "version")
	// sources 是后台独有的可选追加段；当前没有服务端探测源，因此也不应出现。
	requireExactObjectKeys(t, "admin health", fromAdmin, "status", "db", "migration", "river", "version")
	if fromAdmin["status"] != "ok" || fromAdmin["db"] != "ok" {
		t.Fatalf("healthy server = status %v / db %v, want ok/ok", fromAdmin["status"], fromAdmin["db"])
	}
	if version, _ := fromAdmin["version"].(string); version == "" {
		t.Fatal("version is empty; the binary version must be visible to the admin page")
	}
	migration, ok := fromAdmin["migration"].(map[string]any)
	if !ok {
		t.Fatalf("migration = %T, want JSON object", fromAdmin["migration"])
	}
	requireExactObjectKeys(t, "migration", migration, "version", "ok")
	if requireJSONInteger(t, "migration.version", migration["version"], 1) < 1 {
		t.Fatal("migration.version must be a real applied migration")
	}
	if migrationOK, _ := migration["ok"].(bool); !migrationOK {
		t.Fatal("migration.ok = false on a freshly migrated test database")
	}
	river, ok := fromAdmin["river"].(map[string]any)
	if !ok {
		t.Fatalf("river = %T, want JSON object", fromAdmin["river"])
	}
	requireExactObjectKeys(t, "river", river, "queued")
	requireJSONInteger(t, "river.queued", river["queued"], 0)
	contractkit.AssertResponse(t, spec, "getAdminSystemHealth", http.StatusOK, resp.Header, body)

	for _, fixture := range []struct{ username, name, role string }{
		{"health_perm_student", "独立学生", "STUDENT"},
		{"health_perm_teacher", "独立教师", "TEACHER"},
		{"health_perm_assistant", "独立助教", "ASSISTANT"},
	} {
		seedLoginUser(t, dsn, fixture.username, fixture.name, fixture.role, "ACTIVE", nil)
		client, csrf := loginInto(t, st, fixture.username)
		resp, body = client.do(t, http.MethodGet, "/api/admin/system/health", nil, csrf)
		requireProblemCode(t, resp, body, http.StatusForbidden, "PERMISSION_DENIED",
			fixture.role+" GET /api/admin/system/health")
		if err := contractkit.CheckProblem(spec, "getAdminSystemHealth", http.StatusForbidden,
			resp.Header, body, "PERMISSION_DENIED"); err != nil {
			t.Errorf("%s 403 body violates problem contract: %v", fixture.role, err)
		}
	}
	resp, body = freshClient(t, st).do(t, http.MethodGet, "/api/admin/system/health", nil, "")
	requireProblemCode(t, resp, body, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous GET /api/admin/system/health")
	if err := contractkit.CheckProblem(spec, "getAdminSystemHealth", http.StatusUnauthorized,
		resp.Header, body, "UNAUTHENTICATED"); err != nil {
		t.Errorf("anonymous 401 body violates problem contract: %v", err)
	}
}
