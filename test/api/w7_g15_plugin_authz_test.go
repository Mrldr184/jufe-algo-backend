package api_test

// G-15（P2，矩阵 E49/E51）：插件授权的跨用户隔离与撤销语义。
//
// 规范来源：《权限与可见性》（仅本人可见/可撤销，教师禁止）、private.yaml#getPluginAuthorizations
// （「返回本人授权」、不含任何凭据）与 #deletePluginAuthorization（「幂等：已撤销仍返回 204」）。
// 断言：A 看不到 B 的授权；B 撤销 A 的授权 → 404 且 A 的行原样；本人撤销 → 204 + REVOKED；
// 重复撤销按契约仍 204；撤销后 device token fail-closed 401。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

// w7ListAuthorizations returns the caller's authorization list.
func (f *w4PermFixture) w7ListAuthorizations(t *testing.T, key string) []w7PluginAuthorization {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/plugin-authorizations", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page struct {
		Items []w7PluginAuthorization `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode authorization list: %v (%s)", err, payload)
	}
	if page.Items == nil {
		t.Fatalf("items must be [] (not null) for an empty list; body=%s", payload)
	}
	return page.Items
}

// w7Exchange mints a device token from a fresh grant (helper for ACTIVE fixtures).
func (f *w4PermFixture) w7Exchange(t *testing.T, key, platform string) (w7PluginGrant, w7PluginToken) {
	t.Helper()
	verifier := w7PKCEVerifier(t)
	grant := f.w7CreateGrant(t, key, platform, w7PKCEChallenge(verifier), nil)
	claim := f.w7Claim(t, grant.ClaimCode)
	resp, payload := f.w7ExchangeRaw(t, claim.PluginCode, verifier, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var token w7PluginToken
	if err := json.Unmarshal(payload, &token); err != nil {
		t.Fatalf("decode token: %v (%s)", err, payload)
	}
	if token.Token == "" {
		t.Fatalf("exchange returned an empty token: %s", payload)
	}
	return grant, token
}

// TestW7PluginAuthorizationIsolationG15 covers cross-user isolation and revoke semantics.
func TestW7PluginAuthorizationIsolationG15(t *testing.T) {
	f := newW4PermFixture(t)

	// A（leader）与 B（member）各一条 PENDING 授权：彼此都只能看到自己的一条。
	grantA := f.w7CreateGrant(t, "leader", "LUOGU", w7PKCEChallenge(w7PKCEVerifier(t)), nil)
	grantB := f.w7CreateGrant(t, "member", "QOJ", w7PKCEChallenge(w7PKCEVerifier(t)), nil)

	listA := f.w7ListAuthorizations(t, "leader")
	if len(listA) != 1 || listA[0].ID != grantA.ID {
		t.Fatalf("A list = %+v, want exactly A's grant %s", listA, grantA.ID)
	}
	listB := f.w7ListAuthorizations(t, "member")
	if len(listB) != 1 || listB[0].ID != grantB.ID {
		t.Fatalf("B list = %+v, want exactly B's grant %s", listB, grantB.ID)
	}
	if listA[0].Status != "PENDING" || listA[0].Scope != w7PluginScope {
		t.Fatalf("A row = %+v, want PENDING/%s", listA[0], w7PluginScope)
	}
	// 凭据纪律：列表 JSON 不含 claim_code / code_hash / token_hash。
	resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/plugin-authorizations", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	for _, forbidden := range []string{"claim_code", "code_hash", "token_hash", "authorization_url"} {
		if containsFold(string(payload), forbidden) {
			t.Fatalf("list leaks %q: %s", forbidden, payload)
		}
	}

	// B 撤销 A 的授权 → 404，且 A 的行保持不变（不泄露存在性、不产生副作用）。
	resp, payload = f.doAs(t, "member", http.MethodDelete, "/api/plugin-authorizations/"+grantA.ID, nil)
	w7RequireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	unchanged := f.w7AuthRow(t, grantA.ID)
	if unchanged.Status != "PENDING" || unchanged.RevokedAt != nil {
		t.Fatalf("cross-user revoke mutated A's row: %+v", unchanged)
	}

	// 本人撤销 → 204 + REVOKED/revoked_at。
	resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/plugin-authorizations/"+grantA.ID, nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	revoked := f.w7AuthRow(t, grantA.ID)
	if revoked.Status != "REVOKED" || revoked.RevokedAt == nil {
		t.Fatalf("revoked row = %+v, want REVOKED + revoked_at", revoked)
	}
	// 契约「重复撤销仍 204」的断言见 w7_gap_contract_red_test.go（当前实现 404，缺陷信号）。
	if listA = f.w7ListAuthorizations(t, "leader"); len(listA) != 1 || listA[0].RevokedAt == nil {
		t.Fatalf("A list after revoke = %+v, want one REVOKED row with revoked_at", listA)
	}

	// ACTIVE 授权被撤销 → device token fail-closed 401（isolated per user）。
	activeGrant, token := f.w7Exchange(t, "member", "QOJ")
	// B 自己能看到 ACTIVE 行。
	found := false
	for _, row := range f.w7ListAuthorizations(t, "member") {
		if row.ID == activeGrant.ID && row.Status == "ACTIVE" {
			found = true
		}
	}
	if !found {
		t.Fatalf("B list does not show the ACTIVE authorization %s", activeGrant.ID)
	}
	// 撤销前 token 可用（建同步会话 201）。
	resp, payload = f.doWithHeaders(t, "member", http.MethodPost, "/api/plugin/sync-sessions",
		map[string]any{"platform": "QOJ", "request_id": "w7-g15-before-revoke", "per_page": 20, "remote_count": 1},
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token.Token})
	requireW4Status(t, resp, payload, http.StatusCreated)
	resp, payload = f.doAs(t, "member", http.MethodDelete, "/api/plugin-authorizations/"+activeGrant.ID, nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	resp, payload = f.doWithHeaders(t, "member", http.MethodPost, "/api/plugin/sync-sessions",
		map[string]any{"platform": "QOJ", "request_id": "w7-g15-after-revoke", "per_page": 20, "remote_count": 1},
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token.Token})
	w7RequireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

	// 边界：没有任何授权的角色（teacher）列表为空数组；匿名 → 401。
	if teacherList := f.w7ListAuthorizations(t, "teacher"); len(teacherList) != 0 {
		t.Fatalf("teacher list = %+v, want empty", teacherList)
	}
	anonJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	previous := f.st.client.Jar
	f.st.client.Jar = anonJar
	resp, payload = f.st.do(t, http.MethodGet, "/api/plugin-authorizations", nil, "anonymous-request")
	f.st.client.Jar = previous
	w7RequireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

	// 数据库侧最终状态：A 的行 REVOKED、B 的两条（PENDING + REVOKED）。
	var states []string
	rows, err := f.conn.Query(context.Background(),
		"SELECT status FROM oj.plugin_authorizations WHERE user_id IN ($1::uuid, $2::uuid) ORDER BY status",
		f.users.leader, f.users.member)
	if err != nil {
		t.Fatalf("query DB states: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			t.Fatalf("scan state: %v", err)
		}
		states = append(states, state)
	}
	if len(states) != 3 || states[0] != "PENDING" || states[1] != "REVOKED" || states[2] != "REVOKED" {
		t.Fatalf("DB states = %v, want [PENDING REVOKED REVOKED]", states)
	}
}
