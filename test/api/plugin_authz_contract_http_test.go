package api_test

// 插件授权附带契约断言（同一规范段 《数据从哪里来》 与
// private.yaml#postPluginAuthorization 的明文要求）：
//
//   1. 教师禁止：「POST /api/plugin-authorizations ... 教师禁止（403）」（《数据从哪里来》 + private.yaml）。
//   2. 同平台已有 ACTIVE 授权时再次发起授权 → 409 ALREADY_EXISTS（需先撤销）。
//
// 回归锁定契约：CreateGrant 首步 authz + ActiveExists 预检，任何回退都会让本用例变红。

import (
	"context"
	"net/http"
	"testing"
)

// TestPluginAuthContractExtras pins the two contract statements that the
// risk_version work exposed as missing from the plugin authorization use case.
func TestPluginAuthContractExtras(t *testing.T) {
	f := newPermFixture(t)

	t.Run("teacher is forbidden", func(t *testing.T) {
		resp, payload := f.doAs(t, "teacher", http.MethodPost, "/api/plugin-authorizations", map[string]any{
			"platform": "LUOGU", "code_challenge": pkceChallenge(pkceVerifier(t)),
		})
		requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("second grant while ACTIVE is conflict", func(t *testing.T) {
		grant, _ := f.exchangePluginToken(t, "leader", "LUOGU")
		if row := f.authRow(t, grant.ID); row.Status != "ACTIVE" {
			t.Fatalf("fixture grant = %+v, want ACTIVE", row)
		}
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/plugin-authorizations", map[string]any{
			"platform": "LUOGU", "code_challenge": pkceChallenge(pkceVerifier(t)),
		})
		requireProblem(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")
	})
}

// activeAuthorizationCount counts the live (ACTIVE) authorizations of one user/platform.
func (f *permFixture) activeAuthorizationCount(t *testing.T, userID, platform string) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(), `
		SELECT count(*) FROM oj.plugin_authorizations
		WHERE user_id = $1::uuid AND platform = $2 AND status = 'ACTIVE'`,
		userID, platform).Scan(&n); err != nil {
		t.Fatalf("count ACTIVE authorizations: %v", err)
	}
	return n
}

// TestPluginSingleActiveInvariant covers the *sequential* violation of the
// single-ACTIVE rule (《数据从哪里来》): a user could open N PENDING grants and exchange
// them one after another, leaving N live device tokens. The PENDING→ACTIVE UPDATE
// carries the guard now; a blocked exchange must answer 409 ALREADY_EXISTS and
// leave the row PENDING (not consumed, not revoked), so after revoking the live
// token the same one-time code can be retried inside its 2-minute window.
func TestPluginSingleActiveInvariant(t *testing.T) {
	f := newPermFixture(t)

	// Two PENDING grants on the same (user, platform) are allowed; only ACTIVE is unique.
	verifierA := pkceVerifier(t)
	grantA := f.createPluginGrant(t, "leader", "LUOGU", pkceChallenge(verifierA), nil)
	verifierB := pkceVerifier(t)
	grantB := f.createPluginGrant(t, "leader", "LUOGU", pkceChallenge(verifierB), nil)

	claimA := f.claimPluginCode(t, grantA.ClaimCode)
	resp, payload := f.exchangePluginTokenRaw(t, claimA.PluginCode, verifierA, nil)
	requireStatus(t, resp, payload, http.StatusOK)
	if row := f.authRow(t, grantA.ID); row.Status != "ACTIVE" {
		t.Fatalf("first exchange row = %+v, want ACTIVE", row)
	}

	claimB := f.claimPluginCode(t, grantB.ClaimCode)
	resp, payload = f.exchangePluginTokenRaw(t, claimB.PluginCode, verifierB, nil)
	requireProblem(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")

	// The rejected row must stay PENDING and unconsumed (no REVOKED / token):
	// the same code stays retryable once the live token is revoked.
	blocked := f.authRow(t, grantB.ID)
	if blocked.Status != "PENDING" || blocked.ConsumedAt != nil ||
		blocked.TokenHash != nil || blocked.RevokedAt != nil {
		t.Fatalf("blocked exchange mutated the row: %+v, want PENDING with no token/consumed_at/revoked_at", blocked)
	}
	if got := f.activeAuthorizationCount(t, f.users.leader, "LUOGU"); got != 1 {
		t.Fatalf("ACTIVE rows for leader/LUOGU = %d, want exactly 1 (《数据从哪里来》)", got)
	}

	// Revoke the live token, then retry the same code: it must activate now.
	resp, payload = f.call(t, "leader", http.MethodDelete, "/api/plugin-authorizations/"+grantA.ID, nil, http.StatusNoContent, "")

	resp, payload = f.exchangePluginTokenRaw(t, claimB.PluginCode, verifierB, nil)
	requireStatus(t, resp, payload, http.StatusOK)
	if row := f.authRow(t, grantB.ID); row.Status != "ACTIVE" ||
		row.TokenHash == nil || *row.TokenHash == "" {
		t.Fatalf("retried exchange row = %+v, want ACTIVE + token_hash", row)
	}
	if got := f.activeAuthorizationCount(t, f.users.leader, "LUOGU"); got != 1 {
		t.Fatalf("ACTIVE rows after revoke+retry = %d, want exactly 1", got)
	}

	// The code is still one-shot: replaying it answers 422, not 409. This pins the
	// self-exclusion in the guard (an already-activated row is not "another" ACTIVE).
	resp, payload = f.exchangePluginTokenRaw(t, claimB.PluginCode, verifierB, nil)
	requireProblem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
}
