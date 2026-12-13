package contract_test

// 独立验证：ADMIN 系统健康读口 GET /api/admin/system/health 的契约门禁（不需要 PostgreSQL）。
//
// 期望来源（只读契约）：
//   - api/openapi/private.yaml 的 operationId getAdminSystemHealth；
//   - 08 §0.1 admin.system_health（仅 ADMIN）与 §2.3（健康口径）；
//   - 00 §5.1 #2（私有契约的失败响应必须是 problem+json）。
//
// 关键点：/healthz 仍只允许本机，不因为它存在就进私有契约；本接口必须与 /healthz 同形，
// 且恒定 200（降级写在 body 里），所以 503 不得出现在声明的响应集合中。

import (
	"net/http"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// qaJSONResponseSchema resolves the JSON body schema of one declared status.
func qaJSONResponseSchema(t *testing.T, operationID string, op *openapi3.Operation, status int) *openapi3.Schema {
	t.Helper()
	response := op.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s declares no %d response", operationID, status)
	}
	media := response.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("%s %d has no application/json schema", operationID, status)
	}
	return media.Schema.Value
}

// TestAdminSystemHealthContract pins the health operation for the admin console.
func TestAdminSystemHealthContract(t *testing.T) {
	doc := privateSpec(t)
	op := qaOperation(t, doc, "getAdminSystemHealth", http.MethodGet, "/api/admin/system/health")

	// 只声明 200/401/403：降级不是 HTTP 失败（私有契约的失败必须是 problem+json，
	// 而 503 会带走 status/db/migration/river 这些页面要展示的字段）。
	qaRequireStatuses(t, "getAdminSystemHealth", op, "200", "401", "403")
	requireNoStatus(t, "getAdminSystemHealth", op, http.StatusServiceUnavailable)
	// 只读诊断：不写审计、无请求体、无 CSRF 令牌参数（GET 不是不安全方法）。
	qaRequireProblemSample(t, doc, "getAdminSystemHealth", http.StatusForbidden, "PERMISSION_DENIED")
	qaRequireProblemSample(t, doc, "getAdminSystemHealth", http.StatusUnauthorized, "UNAUTHENTICATED")

	// 响应体必须与 /healthz 同形：五个顶层字段 + 两个嵌套对象。
	schema := qaJSONResponseSchema(t, "getAdminSystemHealth", op, http.StatusOK)
	requireRequiredMembers(t, "AdminSystemHealth", schema, "status", "db", "migration", "river", "version")
	qaRequireEnumContains(t, "AdminSystemHealth.status", schema.Properties["status"].Value, "ok", "degraded")
	qaRequireEnumContains(t, "AdminSystemHealth.db", schema.Properties["db"].Value, "ok", "down")
	migration := schema.Properties["migration"].Value
	requireRequiredMembers(t, "AdminSystemHealth.migration", migration, "version", "ok")
	river := schema.Properties["river"].Value
	requireRequiredMembers(t, "AdminSystemHealth.river", river, "queued")
	if version := schema.Properties["version"].Value; version.Type == nil || !version.Type.Is("string") {
		t.Errorf("AdminSystemHealth.version type = %v, want string", version.Type)
	}

	// 追加段（08 §2.7-8）：sources 声明 per-platform 上游新鲜度，但**不在 required 里**
	// ——老客户端/老服务不需要它，删掉它也不该让响应非法（向后兼容）。
	for _, member := range schema.Required {
		if member == "sources" {
			t.Error("AdminSystemHealth.sources must stay optional (追加字段，向后兼容)")
		}
	}
	sourcesRef := schema.Properties["sources"]
	if sourcesRef == nil || sourcesRef.Value == nil {
		t.Fatal("AdminSystemHealth.sources is missing from the contract")
	}
	sources := sourcesRef.Value
	if sources.Type == nil || !sources.Type.Is("array") {
		t.Errorf("AdminSystemHealth.sources type = %v, want array", sources.Type)
	}
	if sources.Items == nil || sources.Items.Value == nil {
		t.Fatal("AdminSystemHealth.sources must declare its item schema")
	}
	source := sources.Items.Value
	requireRequiredMembers(t, "AdminSystemHealthSource", source,
		"platform", "status", "last_upstream_at", "checked_at", "consecutive_empty", "last_error")
	qaRequireEnumContains(t, "AdminSystemHealthSource.status", source.Properties["status"].Value,
		"ok", "stale", "unknown")

	// 合法样本必须通过；多余字段/错枚举必须被拒。
	qaRequireSchemaAccepts(t, schema, "healthy sample",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"v3.4.0"}`)
	qaRequireSchemaAccepts(t, schema, "degraded sample",
		`{"status":"degraded","db":"down","migration":{"version":1,"ok":false},"river":{"queued":2},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "unknown status",
		`{"status":"broken","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev"}`)
	qaRequireSchemaRejects(t, schema, "extra member",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev","uptime":1}`)
	// 停更样本：stale + 可空时间戳为 null + 固定文案；四态里 ok/unknown 同样合法。
	qaRequireSchemaAccepts(t, schema, "stale source sample",
		`{"status":"degraded","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"stale","last_upstream_at":"2026-12-10T11:39:00Z",
		              "checked_at":"2026-12-13T05:00:00Z","consecutive_empty":3,
		              "last_error":"上游连续 3 次返回空窗口，数据源疑似停更。"}]}`)
	qaRequireSchemaAccepts(t, schema, "never-probed source sample",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"unknown","last_upstream_at":null,
		              "checked_at":null,"consecutive_empty":0,"last_error":null}]}`)
	qaRequireSchemaRejects(t, schema, "unknown source status",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"dead","last_upstream_at":null,
		              "checked_at":null,"consecutive_empty":0,"last_error":null}]}`)
	qaRequireSchemaRejects(t, schema, "extra member in source",
		`{"status":"ok","db":"ok","migration":{"version":1,"ok":true},"river":{"queued":0},"version":"dev",
		  "sources":[{"platform":"ATCODER","status":"ok","last_upstream_at":null,
		              "checked_at":null,"consecutive_empty":0,"last_error":null,"uptime":1}]}`)

	// /healthz 不进私有契约（它继续只对本机开放，由 Nginx 与 router 负责）。
	if doc.Paths.Value("/healthz") != nil {
		t.Error("/healthz must stay outside the private contract (local-only probe)")
	}
}
