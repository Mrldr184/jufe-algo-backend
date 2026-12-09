package api_test

// G-36（P1，矩阵 C47）：插件 risk_version 不一致时的授权/撤销/重授权行为。
//
// 规范来源：08 §2.8-1/2/4、private.yaml#postPluginAuthorization / #deletePluginAuthorization /
// #postPluginToken。断言走真实二进制 + 真 PostgreSQL + 真 scs 会话/CSRF：
//   · 201 授权 + DB risk_version/code_hash/claim_code_hash 落库；
//   · risk_version 不一致在「授权」与「token 交换」两处都要 422，且交换失败不得消费 code（可改正后重试=重授权）；
//   · claim_code 一次性：重放 409 ALREADY_EXISTS；
//   · 撤销后旧 token fail-closed 401，且可重新授权（201）——「撤销→重授权」正例；
//   · 边界：省略 risk_version 视为未确认（NULL 落库、交换时不触发 422）。
//
// 已知实现缺陷另见 w7_g36_plugin_authz_extra_test.go（教师禁止 / 同平台 ACTIVE 唯一）。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// Contract constants mirrored from 08 §2.8 / private.yaml (independent of implementation packages).
const (
	w7PluginScope       = "oj.sync"
	w7PluginRiskVersion = "2026-12-04-v1"
)

// w7PKCEVerifier mints an RFC 7636 S256 verifier (32 random bytes -> 43 base64url chars).
func w7PKCEVerifier(t *testing.T) string {
	t.Helper()
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("random verifier: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

// w7PKCEChallenge derives S256(verifier) independently of the implementation.
func w7PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// w7PluginGrant is the 201 body of POST /api/plugin-authorizations.
type w7PluginGrant struct {
	ID                 string `json:"id"`
	Platform           string `json:"platform"`
	AuthorizationURL   string `json:"authorization_url"`
	ClaimCode          string `json:"claim_code"`
	ClaimCodeExpiresAt string `json:"claim_code_expires_at"`
}

// w7PluginAuthorization is one row of GET /api/plugin-authorizations.
type w7PluginAuthorization struct {
	ID          string  `json:"id"`
	Platform    string  `json:"platform"`
	Status      string  `json:"status"`
	Scope       string  `json:"scope"`
	RiskVersion *string `json:"risk_version"`
	RevokedAt   *string `json:"revoked_at"`
	ExpiresAt   *string `json:"expires_at"`
	CreatedAt   string  `json:"created_at"`
}

// w7PluginToken is the 200 body of POST /api/plugin/tokens.
type w7PluginToken struct {
	Token       string  `json:"token"`
	ExpiresAt   string  `json:"expires_at"`
	Scope       string  `json:"scope"`
	RiskVersion *string `json:"risk_version"`
}

// w7PluginClaims is the 200 body of POST /api/plugin/claims.
type w7PluginClaims struct {
	PluginCode      string `json:"plugin_code"`
	ExpiresAt       string `json:"expires_at"`
	ChallengeMethod string `json:"challenge_method"`
}

// doWithHeaders performs a request as one cached role with extra headers.
func (f *w4PermFixture) doWithHeaders(t *testing.T, key, method, path string, body any,
	headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.st.baseURL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if session.csrf != "" {
		req.Header.Set("X-CSRF-Token", session.csrf)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	f.st.injectClientIP(req)
	resp, err := f.st.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp, payload
}

// pluginHeaders is the mandatory protocol version on /api/plugin/* (cmd/server gate).
func pluginHeaders() map[string]string {
	return map[string]string{"X-Plugin-Protocol-Version": "1"}
}

// w7CreateGrant posts one plugin authorization as key and returns the parsed 201 body.
func (f *w4PermFixture) w7CreateGrant(t *testing.T, key, platform, challenge string, riskVersion *string) w7PluginGrant {
	t.Helper()
	body := map[string]any{"platform": platform, "code_challenge": challenge}
	if riskVersion != nil {
		body["risk_version"] = *riskVersion
	}
	resp, payload := f.doAs(t, key, http.MethodPost, "/api/plugin-authorizations", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/plugin-authorizations = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	var grant w7PluginGrant
	if err := json.Unmarshal(payload, &grant); err != nil {
		t.Fatalf("decode grant: %v (%s)", err, payload)
	}
	if grant.ID == "" || grant.ClaimCode == "" || grant.AuthorizationURL == "" {
		t.Fatalf("grant = %+v, want id/claim_code/authorization_url", grant)
	}
	if location := resp.Header.Get("Location"); location != "/api/plugin-authorizations/"+grant.ID {
		t.Fatalf("201 Location = %q, want /api/plugin-authorizations/%s", location, grant.ID)
	}
	return grant
}

// w7Claim exchanges a claim_code for a one-time code.
func (f *w4PermFixture) w7Claim(t *testing.T, claimCode string) w7PluginClaims {
	t.Helper()
	resp, payload := f.doWithHeaders(t, "leader", http.MethodPost, "/api/plugin/claims",
		map[string]any{"claim_code": claimCode}, pluginHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/plugin/claims = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	var claim w7PluginClaims
	if err := json.Unmarshal(payload, &claim); err != nil {
		t.Fatalf("decode claim: %v (%s)", err, payload)
	}
	if claim.PluginCode == "" {
		t.Fatalf("claim body = %+v, want a one-time plugin_code", claim)
	}
	return claim
}

// w7ExchangeRaw posts a token exchange and returns the raw response.
func (f *w4PermFixture) w7ExchangeRaw(t *testing.T, code, verifier string, riskVersion *string) (*http.Response, []byte) {
	t.Helper()
	body := map[string]any{"code": code, "code_verifier": verifier}
	if riskVersion != nil {
		body["risk_version"] = *riskVersion
	}
	return f.doWithHeaders(t, "leader", http.MethodPost, "/api/plugin/tokens", body, pluginHeaders())
}

// w7PluginAuthRow reads one authorization straight from the database.
type w7PluginAuthRow struct {
	Platform      string
	Status        string
	Scope         string
	RiskVersion   *string
	CodeHash      *string
	ClaimCodeHash *string
	TokenHash     *string
	ClaimedAt     *string
	ConsumedAt    *string
	RevokedAt     *string
	ExpiresAt     *string
}

func (f *w4PermFixture) w7AuthRow(t *testing.T, id string) w7PluginAuthRow {
	t.Helper()
	var row w7PluginAuthRow
	err := f.conn.QueryRow(context.Background(), `
		SELECT platform, status, scope, risk_version, code_hash, claim_code_hash, token_hash,
		       claimed_at::text, consumed_at::text, revoked_at::text, expires_at::text
		FROM oj.plugin_authorizations WHERE id = $1::uuid`, id).
		Scan(&row.Platform, &row.Status, &row.Scope, &row.RiskVersion, &row.CodeHash,
			&row.ClaimCodeHash, &row.TokenHash, &row.ClaimedAt, &row.ConsumedAt,
			&row.RevokedAt, &row.ExpiresAt)
	if err != nil {
		t.Fatalf("read plugin authorization %s: %v", id, err)
	}
	return row
}

func (f *w4PermFixture) w7AuthCount(t *testing.T) int {
	t.Helper()
	var count int
	if err := f.conn.QueryRow(context.Background(),
		"SELECT count(*) FROM oj.plugin_authorizations").Scan(&count); err != nil {
		t.Fatalf("count plugin authorizations: %v", err)
	}
	return count
}

// w7RequireProblemCode asserts status + problem code for a plugin response.
func w7RequireProblemCode(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, wantStatus, payload)
	}
	var problemBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload, &problemBody); err != nil {
		t.Fatalf("decode problem: %v (%s)", err, payload)
	}
	if problemBody.Code != wantCode {
		t.Fatalf("problem code = %q, want %q; body=%s", problemBody.Code, wantCode, payload)
	}
}

// TestW7PluginRiskVersionG36 covers the risk_version state machine end to end.
func TestW7PluginRiskVersionG36(t *testing.T) {
	f := newW4PermFixture(t)
	before := f.w7AuthCount(t)

	// ---- 正例：当前 risk_version → 201 + DB 完整落库 ----
	verifier := w7PKCEVerifier(t)
	challenge := w7PKCEChallenge(verifier)
	risk := w7PluginRiskVersion
	grant := f.w7CreateGrant(t, "leader", "LUOGU", challenge, &risk)
	row := f.w7AuthRow(t, grant.ID)
	if row.Status != "PENDING" || row.Platform != "LUOGU" || row.Scope != w7PluginScope {
		t.Fatalf("grant row = %+v, want PENDING/LUOGU/%s", row, w7PluginScope)
	}
	if row.RiskVersion == nil || *row.RiskVersion != risk {
		t.Fatalf("stored risk_version = %v, want %q", row.RiskVersion, risk)
	}
	if row.CodeHash == nil || *row.CodeHash == "" || row.ClaimCodeHash == nil || *row.ClaimCodeHash == "" {
		t.Fatalf("grant row must store code/claim hashes: %+v", row)
	}
	// 凭据纪律：列表与 201 之外的响应不得出现 claim_code/code_hash/token。
	resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/plugin-authorizations", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if bytes.Contains(payload, []byte("claim_code")) || bytes.Contains(payload, []byte("code_hash")) ||
		bytes.Contains(payload, []byte("token_hash")) {
		t.Fatalf("authorization list leaks credential fields: %s", payload)
	}

	// ---- 反例：陈旧 risk_version → 422，且不落库（整批拒绝） ----
	stale := "2026-11-01-v0"
	resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/plugin-authorizations", map[string]any{
		"platform": "QOJ", "code_challenge": w7PKCEChallenge(w7PKCEVerifier(t)), "risk_version": stale,
	})
	w7RequireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	if after := f.w7AuthCount(t); after != before+1 {
		t.Fatalf("stale risk_version inserted a row: count %d -> %d", before, after)
	}

	// ---- 边界：省略 risk_version → 201，NULL 落库（未确认状态允许发起授权） ----
	noRiskChallenge := w7PKCEChallenge(w7PKCEVerifier(t))
	noRiskGrant := f.w7CreateGrant(t, "leader", "QOJ", noRiskChallenge, nil)
	if noRiskRow := f.w7AuthRow(t, noRiskGrant.ID); noRiskRow.RiskVersion != nil {
		t.Fatalf("omitted risk_version stored %q, want NULL", *noRiskRow.RiskVersion)
	}

	// ---- 交换：陈旧 risk_version → 422 且不消费 code；改正后重试 → 200（重授权正例） ----
	claim := f.w7Claim(t, grant.ClaimCode)
	tokenResp, tokenPayload := f.w7ExchangeRaw(t, claim.PluginCode, verifier, &stale)
	w7RequireProblemCode(t, tokenResp, tokenPayload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	pending := f.w7AuthRow(t, grant.ID)
	if pending.Status != "PENDING" || pending.ConsumedAt != nil {
		t.Fatalf("failed exchange consumed the code: %+v", pending)
	}
	tokenResp, tokenPayload = f.w7ExchangeRaw(t, claim.PluginCode, verifier, &risk)
	requireW4Status(t, tokenResp, tokenPayload, http.StatusOK)
	var token w7PluginToken
	if err := json.Unmarshal(tokenPayload, &token); err != nil {
		t.Fatalf("decode token: %v (%s)", err, tokenPayload)
	}
	if token.Token == "" || token.Scope != w7PluginScope {
		t.Fatalf("token = %+v, want token+scope %s", token, w7PluginScope)
	}
	active := f.w7AuthRow(t, grant.ID)
	if active.Status != "ACTIVE" || active.TokenHash == nil || *active.TokenHash == "" ||
		active.ConsumedAt == nil || active.ExpiresAt == nil {
		t.Fatalf("activated row = %+v, want ACTIVE + token_hash + consumed_at + expires_at", active)
	}

	// ---- 409：claim_code 一次性，重放 ALREADY_EXISTS ----
	replayResp, replayPayload := f.doWithHeaders(t, "leader", http.MethodPost, "/api/plugin/claims",
		map[string]any{"claim_code": grant.ClaimCode}, pluginHeaders())
	w7RequireProblemCode(t, replayResp, replayPayload, http.StatusConflict, "ALREADY_EXISTS")

	// ---- 撤销 → 204；旧 token fail-closed 401；随后重授权 → 201 ----
	revokeResp, revokePayload := f.doAs(t, "leader", http.MethodDelete,
		"/api/plugin-authorizations/"+grant.ID, nil)
	requireW4Status(t, revokeResp, revokePayload, http.StatusNoContent)
	revoked := f.w7AuthRow(t, grant.ID)
	if revoked.Status != "REVOKED" || revoked.RevokedAt == nil {
		t.Fatalf("revoked row = %+v, want REVOKED + revoked_at", revoked)
	}
	// device token 已撤销：任何同步调用都必须 401（fail-closed）。
	syncResp, syncPayload := f.doWithHeaders(t, "leader", http.MethodPost, "/api/plugin/sync-sessions",
		map[string]any{"platform": "LUOGU", "request_id": "w7-g36-revoked", "per_page": 20, "remote_count": 1},
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token.Token})
	w7RequireProblemCode(t, syncResp, syncPayload, http.StatusUnauthorized, "UNAUTHENTICATED")

	// 撤销后同平台重新授权：201（撤销释放重授权门）。
	reGrant := f.w7CreateGrant(t, "leader", "LUOGU", w7PKCEChallenge(w7PKCEVerifier(t)), &risk)
	if regrantRow := f.w7AuthRow(t, reGrant.ID); regrantRow.Status != "PENDING" {
		t.Fatalf("re-authorization row = %+v, want PENDING", regrantRow)
	}
}
