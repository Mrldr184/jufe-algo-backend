package contract_test

// GET /api/admin/system/health 的契约门禁（不需要 PostgreSQL）。
//
// 期望来源（只读契约）：
//   - private.yaml#getAdminSystemHealth：只读、无请求体、无 CSRF 参数（GET 不是不安全方法）；
//     响应闭集 200/401/403 —— 降级不声明 503（降级写在 body，失败响应必须 problem+json）；
//   - 200 schema 与 /healthz 同形：五个必填字段 + 嵌套 migration/river 且 additionalProperties:false；
//   - 401/403 是 problem+json + 稳定错误码；
//   - root.yaml 的合并文档能解析出这个 operation，且 /healthz 仍不进任何契约。
//
// 与 HTTP 层 TestAdminSystemHealthHTTP 互补的断言：参数/请求体为空、嵌套对象拒绝多余成员、枚举闭集、
// 整数/字符串类型、/healthz 不在合并文档。

import (
	"net/http"
	"testing"

	"jufe-algo/test/contractkit"
)

// t29EnumValues extracts the string enum of a schema.
func t29EnumValues(t *testing.T, label string, values []any, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s enum contains a non-string %v", label, value)
		}
		got[text] = true
	}
	if len(got) != len(want) {
		t.Fatalf("%s enum = %v, want exactly %v", label, values, want)
	}
	for _, value := range want {
		if !got[value] {
			t.Fatalf("%s enum = %v, want %q", label, values, value)
		}
	}
}

// TestAdminSystemHealthIndependentContract pins the operation surface.
func TestAdminSystemHealthIndependentContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "getAdminSystemHealth", http.MethodGet, "/api/admin/system/health")

	// 只读诊断：无请求体、无参数（因此也没有 CSRF 头）；GET 是安全方法。
	if op.RequestBody != nil {
		t.Error("getAdminSystemHealth must stay read-only (no request body)")
	}
	if len(op.Parameters) != 0 {
		t.Errorf("getAdminSystemHealth parameters = %v, want none (no CSRF on a safe method)", op.Parameters)
	}
	if pathItem := qaPathItem(t, doc, "/api/admin/system/health"); len(pathItem.Parameters) != 0 {
		t.Errorf("path-level parameters = %v, want none", pathItem.Parameters)
	}
	tagFound := false
	for _, tag := range op.Tags {
		if tag == "ops" {
			tagFound = true
		}
	}
	if !tagFound {
		t.Errorf("getAdminSystemHealth tags = %v, want the ops tag", op.Tags)
	}

	// 响应闭集：200 成功，401/403 是 problem+json；降级不是 HTTP 失败，503/5xx 不得声明。
	qaRequireStatuses(t, "getAdminSystemHealth", op, "200", "401", "403")
	requireNoStatus(t, "getAdminSystemHealth", op, http.StatusServiceUnavailable)
	requireNoStatus(t, "getAdminSystemHealth", op, http.StatusInternalServerError)
	qaRequireProblemSample(t, doc, "getAdminSystemHealth", http.StatusUnauthorized, "UNAUTHENTICATED")
	qaRequireProblemSample(t, doc, "getAdminSystemHealth", http.StatusForbidden, "PERMISSION_DENIED")

	// 200 body 与 /healthz 同形：五个必填，嵌套对象也必须闭合。
	schema := qaJSONResponseSchema(t, "getAdminSystemHealth", op, http.StatusOK)
	requireRequiredMembers(t, "AdminSystemHealth", schema, "status", "db", "migration", "river", "version")
	t29EnumValues(t, "AdminSystemHealth.status", schema.Properties["status"].Value.Enum, "ok", "degraded")
	t29EnumValues(t, "AdminSystemHealth.db", schema.Properties["db"].Value.Enum, "ok", "down")
	if version := schema.Properties["version"].Value; version.Type == nil || !version.Type.Is("string") {
		t.Errorf("AdminSystemHealth.version type = %v, want string", version.Type)
	}

	migration := schema.Properties["migration"].Value
	requireRequiredMembers(t, "AdminSystemHealth.migration", migration, "version", "ok")
	migrationVersion := migration.Properties["version"].Value
	if migrationVersion.Type == nil || !migrationVersion.Type.Is("integer") {
		t.Errorf("migration.version type = %v, want integer", migrationVersion.Type)
	}
	if migrationVersion.Format != "int64" {
		t.Errorf("migration.version format = %q, want int64", migrationVersion.Format)
	}
	if okType := migration.Properties["ok"].Value; okType.Type == nil || !okType.Type.Is("boolean") {
		t.Errorf("migration.ok type = %v, want boolean", okType.Type)
	}
	river := schema.Properties["river"].Value
	requireRequiredMembers(t, "AdminSystemHealth.river", river, "queued")
	if queued := river.Properties["queued"].Value; queued.Type == nil || !queued.Type.Is("integer") {
		t.Errorf("river.queued type = %v, want integer", queued.Type)
	}

	// 追加段（《数据从哪里来》）：sources 是可选数组（不在 required，老客户端不用管它），
	// 每项是平台级新鲜度：platform/status 必填、两个时间可空、计数非负、错误文案可空。
	for _, member := range schema.Required {
		if member == "sources" {
			t.Error("AdminSystemHealth.sources must stay optional (追加字段，向后兼容)")
		}
	}
	sourcesRef := schema.Properties["sources"]
	if sourcesRef == nil || sourcesRef.Value == nil {
		t.Fatal("AdminSystemHealth.sources is missing from the contract")
	}
	if !sourcesRef.Value.Type.Is("array") {
		t.Errorf("AdminSystemHealth.sources type = %v, want array", sourcesRef.Value.Type)
	}
	if sourcesRef.Value.Items == nil || sourcesRef.Value.Items.Value == nil {
		t.Fatal("AdminSystemHealth.sources must declare its item schema")
	}
	source := sourcesRef.Value.Items.Value
	requireRequiredMembers(t, "AdminSystemHealthSource", source,
		"platform", "status", "last_upstream_at", "checked_at", "consecutive_empty", "last_error")
	t29EnumValues(t, "AdminSystemHealthSource.status", source.Properties["status"].Value.Enum,
		"ok", "stale", "unknown")
	if platform := source.Properties["platform"].Value; platform.Type == nil || !platform.Type.Is("string") {
		t.Errorf("AdminSystemHealthSource.platform type = %v, want string", platform.Type)
	}
	if empty := source.Properties["consecutive_empty"].Value; empty.Type == nil || !empty.Type.Is("integer") {
		t.Errorf("AdminSystemHealthSource.consecutive_empty type = %v, want integer", empty.Type)
	}
	for _, nullable := range []string{"last_upstream_at", "checked_at", "last_error"} {
		member := source.Properties[nullable]
		if member == nil || member.Value == nil {
			t.Errorf("AdminSystemHealthSource.%s is missing from the contract", nullable)
			continue
		}
		if !member.Value.Type.Includes("string") || !member.Value.Type.IncludesNull() {
			t.Errorf("AdminSystemHealthSource.%s type = %v, want [string, null]", nullable, member.Value.Type)
		}
	}

	// 合法样本（健康/降级）必须过；多余成员（顶层与嵌套）、缺失字段、错枚举、
	// 小数版本号都必须被拒。
	qaRequireSchemaAccepts(t, schema, "healthy sample",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"v3.4.0"}`)
	qaRequireSchemaAccepts(t, schema, "degraded sample",
		`{"status":"degraded","db":"down","migration":{"version":1,"ok":false},"river":{"queued":2},"version":"dev"}`)
	// 停更样本必须合法：这是本次改动的验收点（源停更在 body 里显式可见）。
	qaRequireSchemaAccepts(t, schema, "stale source sample",
		`{"status":"degraded","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"stale","last_upstream_at":"2026-12-10T11:39:00Z",
		              "checked_at":"2026-12-13T05:00:00Z","consecutive_empty":3,
		              "last_error":"上游最新数据滞后超过阈值，数据源疑似停更。"}]}`)
	qaRequireSchemaRejects(t, schema, "source missing last_error member",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"ok","last_upstream_at":null,
		              "checked_at":null,"consecutive_empty":0}]}`)
	qaRequireSchemaRejects(t, schema, "missing version",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0}}`)
	qaRequireSchemaRejects(t, schema, "extra top-level member",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev","uptime":1}`)
	qaRequireSchemaRejects(t, schema, "extra nested migration member",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true,"checked_at":"x"},"river":{"queued":0},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "extra nested river member",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0,"running":1},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "unknown status",
		`{"status":"broken","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "unknown db",
		`{"status":"ok","db":"broken","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "fractional migration version",
		`{"status":"ok","db":"ok","migration":{"version":1.5,"ok":true},"river":{"queued":0},"version":"dev"}`)
}

// TestAdminSystemHealthIndependentRootReachability pins the merged document: the
// operation must be reachable from root.yaml, while /healthz stays contract-free.
func TestAdminSystemHealthIndependentRootReachability(t *testing.T) {
	merged := spec(t)
	ref, err := contractkit.FindOperation(merged, "getAdminSystemHealth")
	if err != nil {
		t.Fatalf("root contract does not expose getAdminSystemHealth: %v", err)
	}
	if ref.Method != http.MethodGet || ref.Path != "/api/admin/system/health" {
		t.Fatalf("getAdminSystemHealth = %s %s", ref.Method, ref.Path)
	}
	if ref.Operation.Deprecated {
		t.Error("getAdminSystemHealth must not be deprecated")
	}
	if merged.Paths.Value("/healthz") != nil {
		t.Fatal("/healthz must stay outside the API contract (local-only probe)")
	}
}
