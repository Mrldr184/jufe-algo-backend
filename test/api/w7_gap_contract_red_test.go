package api_test

// 契约回归（W7-R38 D1）。用例是 private.yaml 的明文要求；W7-R38 已修实现（撤销幂等 204），
// 本文件与 W7-T3 的绿测试同批保留，作为永久回归（任何回退都会变红）。

import (
	"net/http"
	"testing"
)

// TestW7PluginRevokeIdempotencyGapG15: private.yaml#deletePluginAuthorization
// 「幂等：已撤销仍返回 204」。W7-R38 前第二次 DELETE → 404 NOT_FOUND；现在必须 204
// 且不覆盖首次 revoked_at。
func TestW7PluginRevokeIdempotencyGapG15(t *testing.T) {
	f := newW4PermFixture(t)
	grant := f.w7CreateGrant(t, "leader", "LUOGU", w7PKCEChallenge(w7PKCEVerifier(t)), nil)

	resp, payload := f.doAs(t, "leader", http.MethodDelete, "/api/plugin-authorizations/"+grant.ID, nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	first := f.w7AuthRow(t, grant.ID)
	if first.RevokedAt == nil {
		t.Fatalf("first revoke wrote no revoked_at")
	}

	resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/plugin-authorizations/"+grant.ID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("repeated DELETE = %d, want 204（private.yaml#deletePluginAuthorization："+
			"幂等：已撤销仍返回 204）；body=%s", resp.StatusCode, payload)
	}
	again := f.w7AuthRow(t, grant.ID)
	if again.Status != "REVOKED" || again.RevokedAt == nil || *again.RevokedAt != *first.RevokedAt {
		t.Fatalf("repeated DELETE mutated the row: %+v (first revoked_at=%s)", again, *first.RevokedAt)
	}
}
