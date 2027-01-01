package api_test

// 契约回归：private.yaml#deletePluginAuthorization 要求撤销幂等返回 204，
// 本文件与绿测试一起作为永久回归（任何回退都会变红）。

import (
	"net/http"
	"testing"
)

// TestW7PluginRevokeIdempotencyGapG15: private.yaml#deletePluginAuthorization
// 「幂等：已撤销仍返回 204」：第二次 DELETE 必须返回 204 且不覆盖首次 revoked_at。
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
