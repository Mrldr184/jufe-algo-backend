package api_test

// 单 ACTIVE 不变式并发保障（advisory xact lock，0 迁移）：端到端证据。
//
// 规范来源：《数据从哪里来》 + private.yaml#postPluginToken。既有用例
// （plugin_authz_contract_http_test.go）只覆盖**顺序**违反：两条 PENDING 先后交换。
// 并发违反的窗口不同：同一 user+platform 的两条不同 PENDING 行同时 POST
// /api/plugin/tokens 时，两条带 NOT EXISTS 守卫的 UPDATE 命中不同行、互不阻塞，
// 各自在自己的 READ COMMITTED 快照里都成立 → 两条 ACTIVE。
//
// 本用例走真实二进制 + 真 PostgreSQL + 真 pgx 事务：每一轮造 2 条同平台 PENDING，
// 两个 goroutine 同时交换，断言**恰好** 1 个 200 + 1 个 409 ALREADY_EXISTS，且
// count(ACTIVE)=1；连跑 5 轮。被拒行必须留在 PENDING（未消费、未发 token），
// 这是「撤销旧 token 后可重试」的前提。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

// tokenOutcome is one goroutine's exchange result (no *testing.T inside the
// goroutine: t.Fatalf off the test goroutine is illegal).
type tokenOutcome struct {
	status      int
	contentType string
	body        []byte
	err         error
}

// postPluginToken performs POST /api/plugin/tokens with a private client so it is
// safe to call from several goroutines (the shared helpers call t.Fatalf).
//
// POST /api/plugin/* is cookie/CSRF exempt by design (httpapi.PluginExempt): the
// credential is the body code + PKCE verifier, so no session is attached.
func postPluginToken(baseURL, code, verifier string) tokenOutcome {
	payload, err := json.Marshal(map[string]any{"code": code, "code_verifier": verifier})
	if err != nil {
		return tokenOutcome{err: fmt.Errorf("marshal token body: %w", err)}
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/plugin/tokens", bytes.NewReader(payload))
	if err != nil {
		return tokenOutcome{err: fmt.Errorf("build token request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Plugin-Protocol-Version", "1")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return tokenOutcome{err: fmt.Errorf("POST /api/plugin/tokens: %w", err)}
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return tokenOutcome{err: fmt.Errorf("read token response: %w", readErr)}
	}
	return tokenOutcome{status: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: body}
}

// racePluginTokenExchange fires the two exchanges at the same instant and returns the
// two outcomes in input order.
func racePluginTokenExchange(baseURL string, codes, verifiers []string) []tokenOutcome {
	outcomes := make([]tokenOutcome, len(codes))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			outcomes[i] = postPluginToken(baseURL, codes[i], verifiers[i])
		}(i)
	}
	close(start)
	wg.Wait()
	return outcomes
}

// TestPluginSingleActiveConcurrentExchange proves the concurrent exchange of
// two PENDING rows of one (user, platform) pair yields exactly one ACTIVE token.
func TestPluginSingleActiveConcurrentExchange(t *testing.T) {
	f := newPermFixture(t)
	const platform = "LUOGU"

	for round := 1; round <= 5; round++ {
		t.Run(fmt.Sprintf("round_%d", round), func(t *testing.T) {
			// 每个平台只允许一条 ACTIVE（《数据从哪里来》）：上一轮的赢家必须先撤销，
			// 否则 CreateGrant 会按契约直接 409（顺序语义，另有用例覆盖）。
			verifierA := pkceVerifier(t)
			grantA := f.createPluginGrant(t, "leader", platform, pkceChallenge(verifierA), nil)
			verifierB := pkceVerifier(t)
			grantB := f.createPluginGrant(t, "leader", platform, pkceChallenge(verifierB), nil)
			claimA := f.claimPluginCode(t, grantA.ClaimCode)
			claimB := f.claimPluginCode(t, grantB.ClaimCode)

			outcomes := racePluginTokenExchange(f.st.baseURL,
				[]string{claimA.PluginCode, claimB.PluginCode},
				[]string{verifierA, verifierB})

			grantIDs := []string{grantA.ID, grantB.ID}
			winners := make([]int, 0, 1)
			for i, out := range outcomes {
				if out.err != nil {
					t.Fatalf("round %d exchange %d: %v", round, i, out.err)
				}
				switch out.status {
				case http.StatusOK:
					winners = append(winners, i)
				case http.StatusConflict:
					if out.contentType != "application/problem+json" {
						t.Fatalf("round %d 409 Content-Type = %q, want application/problem+json; body=%s",
							round, out.contentType, out.body)
					}
					var problemBody struct {
						Code string `json:"code"`
					}
					if err := json.Unmarshal(out.body, &problemBody); err != nil {
						t.Fatalf("round %d decode problem: %v (%s)", round, err, out.body)
					}
					if problemBody.Code != "ALREADY_EXISTS" {
						t.Fatalf("round %d 409 code = %q, want ALREADY_EXISTS; body=%s",
							round, problemBody.Code, out.body)
					}
				default:
					t.Fatalf("round %d exchange %d status = %d, want 200 或 409; body=%s",
						round, i, out.status, out.body)
				}
			}
			if len(winners) != 1 {
				t.Fatalf("round %d: %d 个 200（%v），want 恰好 1 个：并发交换不得留下两条 ACTIVE",
					round, len(winners), tokenOutcomeStatuses(outcomes))
			}
			if got := f.activeAuthorizationCount(t, f.users.leader, platform); got != 1 {
				t.Fatalf("round %d: ACTIVE rows = %d, want 1（《数据从哪里来》 单 ACTIVE 不变式）", round, got)
			}

			// 赢家 ACTIVE + token_hash；输家仍是 PENDING 且未消费、未发 token
			//（撤销旧 token 后同一 code 仍可在 2 分钟窗口内重试）。
			if row := f.authRow(t, grantIDs[winners[0]]); row.Status != "ACTIVE" ||
				row.TokenHash == nil || *row.TokenHash == "" {
				t.Fatalf("round %d winner row = %+v, want ACTIVE + token_hash", round, row)
			}
			loser := grantIDs[(winners[0]+1)%len(grantIDs)]
			if row := f.authRow(t, loser); row.Status != "PENDING" ||
				row.ConsumedAt != nil || row.TokenHash != nil || row.RevokedAt != nil {
				t.Fatalf("round %d loser row = %+v, want PENDING with no token/consumed_at/revoked_at",
					round, row)
			}

			// 撤销赢家，让下一轮重新开始（走真实 DELETE，不直接改库）。
			resp, payload := f.doAs(t, "leader", http.MethodDelete,
				"/api/plugin-authorizations/"+grantIDs[winners[0]], nil)
			requireStatus(t, resp, payload, http.StatusNoContent)
		})
	}
}

// tokenOutcomeStatuses renders the observed status list for failure diagnostics.
func tokenOutcomeStatuses(outcomes []tokenOutcome) []int {
	statuses := make([]int, 0, len(outcomes))
	for _, out := range outcomes {
		statuses = append(statuses, out.status)
	}
	return statuses
}
