package api_test

// G-36 附带契约断言（W7-R38 D2/D3；同一规范段 08 §2.8-4 与
// private.yaml#postPluginAuthorization 的明文要求）：
//
//   1. 教师禁止：「POST /api/plugin-authorizations ... 教师禁止（403）」（08 §2.8-4 + private.yaml）。
//   2. 同平台已有 ACTIVE 授权时再次发起授权 → 409 ALREADY_EXISTS（需先撤销）。
//
// 永久回归：W7-R38 已按契约修实现（CreateGrant 首步 authz + ActiveExists 预检）；
// 这两条不再是「红测试」，任何回退都会让本用例变红。

import (
	"context"
	"net/http"
	"testing"
)

// TestW7PluginAuthContractExtrasG36 pins the two contract statements that the
// risk_version work exposed as missing from the plugin authorization use case.
func TestW7PluginAuthContractExtrasG36(t *testing.T) {
	f := newW4PermFixture(t)

	t.Run("teacher is forbidden", func(t *testing.T) {
		resp, payload := f.doAs(t, "teacher", http.MethodPost, "/api/plugin-authorizations", map[string]any{
			"platform": "LUOGU", "code_challenge": w7PKCEChallenge(w7PKCEVerifier(t)),
		})
		w7RequireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("second grant while ACTIVE is conflict", func(t *testing.T) {
		grant, _ := f.w7Exchange(t, "leader", "LUOGU")
		if row := f.w7AuthRow(t, grant.ID); row.Status != "ACTIVE" {
			t.Fatalf("fixture grant = %+v, want ACTIVE", row)
		}
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/plugin-authorizations", map[string]any{
			"platform": "LUOGU", "code_challenge": w7PKCEChallenge(w7PKCEVerifier(t)),
		})
		w7RequireProblemCode(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")
	})
}

// w7ActiveCount counts the live (ACTIVE) authorizations of one user/platform.
func (f *w4PermFixture) w7ActiveCount(t *testing.T, userID, platform string) int {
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

// TestW7PluginSingleActiveInvariantG36 covers the *sequential* violation of the
// single-ACTIVE rule (08 §2.8-7): a user could open N PENDING grants and exchange
// them one after another, leaving N live device tokens. The PENDING→ACTIVE UPDATE
// carries the guard now; a blocked exchange must answer 409 ALREADY_EXISTS and
// leave the row PENDING (not consumed, not revoked), so after revoking the live
// token the same one-time code can be retried inside its 2-minute window.
func TestW7PluginSingleActiveInvariantG36(t *testing.T) {
	f := newW4PermFixture(t)

	// Two PENDING grants on the same (user, platform) are allowed; only ACTIVE is unique.
	verifierA := w7PKCEVerifier(t)
	grantA := f.w7CreateGrant(t, "leader", "LUOGU", w7PKCEChallenge(verifierA), nil)
	verifierB := w7PKCEVerifier(t)
	grantB := f.w7CreateGrant(t, "leader", "LUOGU", w7PKCEChallenge(verifierB), nil)

	claimA := f.w7Claim(t, grantA.ClaimCode)
	resp, payload := f.w7ExchangeRaw(t, claimA.PluginCode, verifierA, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if row := f.w7AuthRow(t, grantA.ID); row.Status != "ACTIVE" {
		t.Fatalf("first exchange row = %+v, want ACTIVE", row)
	}

	claimB := f.w7Claim(t, grantB.ClaimCode)
	resp, payload = f.w7ExchangeRaw(t, claimB.PluginCode, verifierB, nil)
	w7RequireProblemCode(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")

	// The rejected row must stay PENDING and unconsumed (no REVOKED / token):
	// the same code stays retryable once the live token is revoked.
	blocked := f.w7AuthRow(t, grantB.ID)
	if blocked.Status != "PENDING" || blocked.ConsumedAt != nil ||
		blocked.TokenHash != nil || blocked.RevokedAt != nil {
		t.Fatalf("blocked exchange mutated the row: %+v, want PENDING with no token/consumed_at/revoked_at", blocked)
	}
	if got := f.w7ActiveCount(t, f.users.leader, "LUOGU"); got != 1 {
		t.Fatalf("ACTIVE rows for leader/LUOGU = %d, want exactly 1 (08 §2.8-7)", got)
	}

	// Revoke the live token, then retry the same code: it must activate now.
	resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/plugin-authorizations/"+grantA.ID, nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)

	resp, payload = f.w7ExchangeRaw(t, claimB.PluginCode, verifierB, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if row := f.w7AuthRow(t, grantB.ID); row.Status != "ACTIVE" ||
		row.TokenHash == nil || *row.TokenHash == "" {
		t.Fatalf("retried exchange row = %+v, want ACTIVE + token_hash", row)
	}
	if got := f.w7ActiveCount(t, f.users.leader, "LUOGU"); got != 1 {
		t.Fatalf("ACTIVE rows after revoke+retry = %d, want exactly 1", got)
	}

	// The code is still one-shot: replaying it answers 422, not 409. This pins the
	// self-exclusion in the guard (an already-activated row is not "another" ACTIVE).
	resp, payload = f.w7ExchangeRaw(t, claimB.PluginCode, verifierB, nil)
	w7RequireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
}
