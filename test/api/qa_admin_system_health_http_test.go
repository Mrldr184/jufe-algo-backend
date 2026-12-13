package api_test

// G-02 追加：ADMIN 系统健康读口 GET /api/admin/system/health（L3，真二进制 + 真 PG）。
//
// 背景：后台「运维与系统」页原先直连 /healthz，而生产 Nginx 对非本机一律 404，
// 远端管理员永远拿不到状态。本用例锁三件事：
//   1) ADMIN 200，且五个字段与同一时刻的 /healthz **完全一致**（同一份采集实现）；
//   2) 学生/教师 403 PERMISSION_DENIED；未登录 401 UNAUTHENTICATED；
//   3) /healthz 本身的行为不变（本机可读、不进私有契约）。

import (
	"encoding/json"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

// healthSnapshot mirrors the /healthz body (private.yaml#/AdminSystemHealth).
type healthSnapshot struct {
	Status    string `json:"status"`
	DB        string `json:"db"`
	Migration struct {
		Version int64 `json:"version"`
		OK      bool  `json:"ok"`
	} `json:"migration"`
	River struct {
		Queued int64 `json:"queued"`
	} `json:"river"`
	Version string `json:"version"`
	// Sources 是后台接口独有的追加段（08 §2.7-8）：/healthz 的 body 不带它。
	Sources []struct {
		Platform         string  `json:"platform"`
		Status           string  `json:"status"`
		ConsecutiveEmpty int     `json:"consecutive_empty"`
		LastError        *string `json:"last_error"`
	} `json:"sources"`
}

// TestAdminSystemHealthHTTP pins the ADMIN diagnostics endpoint.
func TestAdminSystemHealthHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "ADMIN 系统健康接口")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	// /healthz 本机直读（生产里浏览器打不到，测试直连服务进程可以）。
	healthzClient := freshClient(t, st)
	healthzResp, healthzBody := healthzClient.do(t, http.MethodGet, "/healthz", nil, "")
	if healthzResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200; body=%s", healthzResp.StatusCode, healthzBody)
	}
	var fromHealthz healthSnapshot
	if err := json.Unmarshal(healthzBody, &fromHealthz); err != nil {
		t.Fatalf("decode /healthz: %v (%s)", err, healthzBody)
	}

	// ADMIN：200 + 五个字段与 /healthz 一致（同一份 httpapi.Snapshot）。
	resp, payload := st.do(t, http.MethodGet, "/api/admin/system/health", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/system/health = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	var fromAdmin healthSnapshot
	if err := json.Unmarshal(payload, &fromAdmin); err != nil {
		t.Fatalf("decode admin health: %v (%s)", err, payload)
	}
	if fromAdmin.Status != fromHealthz.Status {
		t.Fatalf("status = %q, want %q (same collector as /healthz)", fromAdmin.Status, fromHealthz.Status)
	}
	if fromAdmin.DB != fromHealthz.DB {
		t.Fatalf("db = %q, want %q", fromAdmin.DB, fromHealthz.DB)
	}
	if fromAdmin.Migration != fromHealthz.Migration {
		t.Fatalf("migration = %+v, want %+v", fromAdmin.Migration, fromHealthz.Migration)
	}
	if fromAdmin.River != fromHealthz.River {
		t.Fatalf("river = %+v, want %+v", fromAdmin.River, fromHealthz.River)
	}
	if fromAdmin.Version != fromHealthz.Version {
		t.Fatalf("version = %q, want %q", fromAdmin.Version, fromHealthz.Version)
	}
	if fromAdmin.Status != "ok" || fromAdmin.DB != "ok" || !fromAdmin.Migration.OK {
		t.Fatalf("healthy server reported %+v", fromAdmin)
	}

	// 数据源新鲜度（08 §2.7-8）：后台接口必须带 per-platform 状态；
	// 未鉴权的 /healthz 不带这一段（它的 body 仍是 08 §2.3 的五个字段）。
	if len(fromHealthz.Sources) != 0 {
		t.Fatalf("/healthz must not carry source readings: %+v", fromHealthz.Sources)
	}
	if len(fromAdmin.Sources) == 0 {
		t.Fatal("admin health must carry per-platform source readings")
	}
	for _, source := range fromAdmin.Sources {
		if source.Platform == "" {
			t.Fatalf("source reading without a platform: %+v", source)
		}
		switch source.Status {
		case "ok", "stale", "unknown":
		default:
			t.Fatalf("source %s status = %q, want ok/stale/unknown", source.Platform, source.Status)
		}
		if source.ConsecutiveEmpty < 0 {
			t.Fatalf("source %s consecutive_empty = %d, want >= 0", source.Platform, source.ConsecutiveEmpty)
		}
	}

	// 非 ADMIN：学生与教师都 403（先在能力层拦住，再谈状态）。
	seedLoginUser(t, dsn, "t27_health_student", "健康学生", "STUDENT", "ACTIVE", nil)
	seedLoginUser(t, dsn, "t27_health_teacher", "健康教师", "TEACHER", "ACTIVE", nil)
	for _, fixture := range []struct{ username, role string }{
		{"t27_health_student", "STUDENT"},
		{"t27_health_teacher", "TEACHER"},
	} {
		client, csrf := loginInto(t, st, fixture.username)
		resp, payload = client.do(t, http.MethodGet, "/api/admin/system/health", nil, csrf)
		requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED",
			fixture.role+" GET /api/admin/system/health")
	}

	// 未登录：401（且与 403 一样不泄露任何健康细节）。
	resp, payload = freshClient(t, st).do(t, http.MethodGet, "/api/admin/system/health", nil, "")
	requireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED",
		"anonymous GET /api/admin/system/health")
}
