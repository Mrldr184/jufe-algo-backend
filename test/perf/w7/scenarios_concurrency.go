package w7perf_test

// W7-03 concurrency scenarios:
//   - login: 50 concurrent x 20 rounds = 1000 real POST /api/auth/session calls with
//     the production Argon2id parameters (m=64MiB/t=3/p=2) and the real PG session
//     store; asserts 0 errors and exactly 1000 new platform.sessions rows.
//   - ranking: 100 concurrent x 10 rounds = 1000 authenticated GET /api/rankings over
//     four scopes; asserts 0 errors and P95 within the 00 §7.4 ranking budget.
//
// The per-IP DoS rate limiters (login 5/min per IP+account, private API 30r/s per IP)
// are security controls and are deliberately outside this harness: the load target is
// the login/session and ranking read path, and 50/100 concurrent clients from one
// loopback IP would otherwise only measure the throttler.

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	budgetLoginP95    = 1500 * time.Millisecond
	budgetRankingConc = 150 * time.Millisecond
	loginWorkers      = 50
	loginRounds       = 20
	rankingWorkers    = 100
	rankingRounds     = 10
)

func (s *perfStack) measureConcurrency(ctx context.Context, readers []sessionState) []scenarioResult {
	login := s.measureLoginConcurrency(ctx)
	ranking := s.measureRankingConcurrency(ctx, readers)
	return []scenarioResult{login, ranking}
}

func (s *perfStack) measureLoginConcurrency(ctx context.Context) scenarioResult {
	before, err := s.sessionRows(ctx)
	if err != nil {
		return scenarioResult{Group: "CONCURRENCY", Name: "login-50x20", BudgetMS: milliseconds(budgetLoginP95),
			Failure: "count sessions before: " + err.Error()}
	}
	client := s.newClient()
	durations := make([]time.Duration, 0, loginWorkers*loginRounds)
	failures := make([]string, 0)
	var mu sync.Mutex
	for round := 0; round < loginRounds; round++ {
		var wg sync.WaitGroup
		for worker := 0; worker < loginWorkers; worker++ {
			userIdx := (round*loginWorkers + worker) % perfUsers
			username := s.Fixture.Usernames[userIdx]
			wg.Add(1)
			go func(username string) {
				defer wg.Done()
				start := time.Now()
				body := []byte(fmt.Sprintf(`{"username":%q,"password":%q}`, username, perfPassword))
				status, raw, header, err := s.do(ctx, client, http.MethodPost, "/api/auth/session", "", "", body)
				elapsed := time.Since(start)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failures = append(failures, username+": "+err.Error())
					return
				}
				if status != http.StatusOK {
					failures = append(failures, fmt.Sprintf("%s: status %d body %s", username, status, truncate(raw, 200)))
					return
				}
				cookies := header.Values("Set-Cookie")
				if len(cookies) == 0 {
					failures = append(failures, username+": no Set-Cookie")
					return
				}
				durations = append(durations, elapsed)
			}(username)
		}
		wg.Wait()
	}
	after, countErr := s.sessionRows(ctx)
	extra := map[string]string{
		"workers": fmt.Sprintf("%d", loginWorkers), "rounds": fmt.Sprintf("%d", loginRounds),
		"requests": fmt.Sprintf("%d", loginWorkers*loginRounds), "errors": fmt.Sprintf("%d", len(failures)),
		"session_rows_before": fmt.Sprintf("%d", before), "session_rows_after": fmt.Sprintf("%d", after),
	}
	if countErr != nil {
		extra["session_count_error"] = countErr.Error()
	}
	result := scenarioResult{Group: "CONCURRENCY", Name: "login-50x20", BudgetMS: milliseconds(budgetLoginP95),
		Extra: extra}
	if len(failures) > 0 {
		result.Failure = fmt.Sprintf("%d failures, first: %s", len(failures), failures[0])
		return result
	}
	if len(durations) != loginWorkers*loginRounds {
		result.Failure = fmt.Sprintf("collected %d durations, want %d", len(durations), loginWorkers*loginRounds)
		return result
	}
	result = summarize("CONCURRENCY", "login-50x20", budgetLoginP95, durations, extra)
	delta := after - before
	result.Extra["session_rows_delta"] = fmt.Sprintf("%d", delta)
	if delta != int64(loginWorkers*loginRounds) {
		result.Pass = false
		result.Failure = fmt.Sprintf("session rows delta = %d, want %d", delta, loginWorkers*loginRounds)
	}
	return result
}

func (s *perfStack) sessionRows(ctx context.Context) (int64, error) {
	var count int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM platform.sessions`).Scan(&count)
	return count, err
}

func (s *perfStack) measureRankingConcurrency(ctx context.Context, readers []sessionState) scenarioResult {
	endpoints := []string{
		"/api/rankings?scope=GLOBAL&period=CAREER&limit=50",
		"/api/rankings?scope=GLOBAL&period=WEEK&limit=50",
		"/api/rankings?scope=CLASS&scope_id=" + s.Fixture.Classes[0] + "&period=CAREER&limit=50",
		"/api/rankings?scope=TEAM&scope_id=" + s.Fixture.Teams[0] + "&period=CAREER&limit=50",
	}
	client := s.newClient()
	warmupStart := time.Now()
	warmupErr := s.expectStatusOK(ctx, client, endpoints[0], readers[0].Cookie)
	warmupMS := milliseconds(time.Since(warmupStart))
	roundP50 := make([]string, 0, rankingRounds)
	durations := make([]time.Duration, 0, rankingWorkers*rankingRounds)
	failures := make([]string, 0)
	var mu sync.Mutex
	for round := 0; round < rankingRounds; round++ {
		roundTmp := make([]time.Duration, 0, rankingWorkers)
		var wg sync.WaitGroup
		for worker := 0; worker < rankingWorkers; worker++ {
			endpoint := endpoints[(round+worker)%len(endpoints)]
			cookie := readers[worker%len(readers)].Cookie
			wg.Add(1)
			go func(endpoint, cookie string) {
				defer wg.Done()
				start := time.Now()
				status, raw, _, err := s.do(ctx, client, http.MethodGet, endpoint, cookie, "", nil)
				elapsed := time.Since(start)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failures = append(failures, endpoint+": "+err.Error())
					return
				}
				if status != http.StatusOK {
					failures = append(failures, fmt.Sprintf("%s: status %d body %s", endpoint, status, truncate(raw, 200)))
					return
				}
				durations = append(durations, elapsed)
				roundTmp = append(roundTmp, elapsed)
			}(endpoint, cookie)
		}
		wg.Wait()
		sort.Slice(roundTmp, func(i, j int) bool { return roundTmp[i] < roundTmp[j] })
		if len(roundTmp) > 0 {
			roundP50 = append(roundP50, fmt.Sprintf("%.1f", milliseconds(percentile(roundTmp, 50))))
		}
	}
	var snapshotRows int64
	_ = s.Pool.QueryRow(ctx, `SELECT count(*) FROM ojdata.ranking_snapshots`).Scan(&snapshotRows)
	extra := map[string]string{
		"warm_ms": fmt.Sprintf("%.2f", warmupMS), "warm_err": fmt.Sprint(warmupErr),
		"snapshots": fmt.Sprintf("%d", snapshotRows), "round_p50_ms": strings.Join(roundP50, ","),
		"workers": fmt.Sprintf("%d", rankingWorkers), "rounds": fmt.Sprintf("%d", rankingRounds),
		"requests": fmt.Sprintf("%d", rankingWorkers*rankingRounds), "errors": fmt.Sprintf("%d", len(failures)),
		"endpoints": "GLOBAL/CAREER, GLOBAL/WEEK, CLASS/CAREER, TEAM/CAREER",
	}
	if len(failures) > 0 {
		return scenarioResult{Group: "CONCURRENCY", Name: "ranking-100x10", BudgetMS: milliseconds(budgetRankingConc),
			Extra: extra, Failure: fmt.Sprintf("%d failures, first: %s", len(failures), failures[0])}
	}
	if len(durations) != rankingWorkers*rankingRounds {
		return scenarioResult{Group: "CONCURRENCY", Name: "ranking-100x10", BudgetMS: milliseconds(budgetRankingConc),
			Extra: extra, Failure: fmt.Sprintf("collected %d durations, want %d", len(durations), rankingWorkers*rankingRounds)}
	}
	return summarize("CONCURRENCY", "ranking-100x10", budgetRankingConc, durations, extra)
}
