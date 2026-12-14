package leetcode

// W3 独立测试（第二段）· 力扣 CN fetcher 的零假行 / 上限 / 降级来源 / 状态原样
// （《数据从哪里来》；fetch.go 契约：Verdict 原样、FullHistory 仅全历史平台为 true）。
//
// 用例全部走 httptest，无外网、无 DSN。既有 fixture 测试保留不动，这里用内联
// 响应覆盖实现者 fixture 未覆盖的边界：30 条窗口上限、降级 15 条上限、A_16/A_30。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/oji/internal/fetch"
)

// w3cBackend 按 operationName 返回内联 GraphQL 响应，calendar 单独返回。
type w3cBackend struct {
	calendar  string
	responses map[string]string
}

func (b *w3cBackend) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(request.URL.Path, "/api/user_submission_calendar/") {
			_, _ = writer.Write([]byte(b.calendar))
			return
		}
		var payload struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(request.Body).Decode(&payload)
		body, ok := b.responses[payload.OperationName]
		if !ok {
			http.NotFound(writer, request)
			return
		}
		_, _ = writer.Write([]byte(body))
	})
}

func w3cNewFetcher(t *testing.T, backend *w3cBackend) *Fetcher {
	t.Helper()
	server := httptest.NewServer(backend.handler())
	t.Cleanup(server.Close)
	return New(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithRateLimit(0), WithRetry(1, 0))
}

// w3cRecentRows 生成 n 条 recentSubmissions 行；statuses 不足时用 A_10 填充。
func w3cRecentRows(n int, statuses ...string) string {
	var b strings.Builder
	b.WriteString("[")
	for index := 0; index < n; index++ {
		if index > 0 {
			b.WriteString(",")
		}
		status := "A_10"
		if index < len(statuses) {
			status = statuses[index]
		}
		fmt.Fprintf(&b,
			`{"id":"s%d","status":%q,"lang":"A_10","submitTime":%d,"question":{"titleSlug":"p%d","title":"P%d","translatedTitle":"题%d","questionFrontendId":"%d"}}`,
			index+1, status, 1700000000+index, index+1, index+1, index+1, index+1)
	}
	b.WriteString("]")
	return b.String()
}

func w3cMergedBody(recent string, acTotal, totalSubmits, acSubmits int64) string {
	return fmt.Sprintf(
		`{"data":{"userProfilePublicProfile":{"submissionProgress":{"acTotal":%d,"totalSubmissions":%d,"acSubmissions":%d}},"recentSubmissions":%s}}`,
		acTotal, totalSubmits, acSubmits, recent)
}

func w3cACRows(n int) string {
	var b strings.Builder
	b.WriteString("[")
	for index := 0; index < n; index++ {
		if index > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b,
			`{"submissionId":%d,"submitTime":%d,"lang":"C++","question":{"titleSlug":"acp%d","title":"AC%d","translatedTitle":"","questionFrontendId":"%d"}}`,
			index+1, 1700000000+index, index+1, index+1, index+1)
	}
	b.WriteString("]")
	return b.String()
}

func w3cSubmissionIDs(batch fetch.Batch) []string {
	ids := make([]string, 0, len(batch.Submissions))
	for _, submission := range batch.Submissions {
		ids = append(ids, submission.ExternalSubmitID)
	}
	return ids
}

// TestW3CRecentWindowCapsAt30WithoutSynthesis（《数据从哪里来》：recentSubmissions 30 条；
// 包注释“rows beyond the cap are ignored, never synthesized”）
// 服务端给 35 条时必须恰好取前 30 条，不能补也不能全要。
func TestW3CRecentWindowCapsAt30WithoutSynthesis(t *testing.T) {
	backend := &w3cBackend{
		calendar: "{}",
		responses: map[string]string{
			"leetcodeAggregate": w3cMergedBody(w3cRecentRows(35), 512, 1203, 698),
		},
	}
	fetcher := w3cNewFetcher(t, backend)
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != recentSubmissionLimit {
		t.Fatalf("submissions = %d，want %d（档位上限，不是 35 也不是补满）", len(batch.Submissions), recentSubmissionLimit)
	}
	want := make([]string, 0, recentSubmissionLimit)
	for index := 0; index < recentSubmissionLimit; index++ {
		want = append(want, fmt.Sprintf("s%d", index+1))
	}
	got := w3cSubmissionIDs(batch)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("submission ids = %v，want 前 %d 条 %v", got, recentSubmissionLimit, want)
	}
	if batch.FullHistory {
		t.Fatal("力扣没有全历史流水，FullHistory 必须 false（fetch.go 契约）")
	}
	if batch.Aggregate == nil {
		t.Fatal("Aggregate 必须非空（《数据从哪里来》 生涯汇总为唯一汇总来源）")
	}
	if batch.Aggregate.RecentLogsSource != recentLogsSourceRecentSubmissions {
		t.Fatalf("RecentLogsSource = %q，want %q", batch.Aggregate.RecentLogsSource, recentLogsSourceRecentSubmissions)
	}
	if batch.Aggregate.TotalAC != 512 || batch.Aggregate.TotalSubmits != 1203 || batch.Aggregate.ACSubmits != 698 {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	if len(batch.Solved) != recentSubmissionLimit {
		t.Fatalf("solved = %d，want %d（A_10 每题去重后一条）", len(batch.Solved), recentSubmissionLimit)
	}
}

// TestW3CDegradedWindowCapsAt15AndMarksSource（《数据从哪里来》：降级为最近 15 条 AC；
// 包注释：记录实际来源 recent_ac）
// recentSubmissions 为 null 时必须走 AC 兜底、上限 15、全部 AC，且 Aggregate 不丢。
func TestW3CDegradedWindowCapsAt15AndMarksSource(t *testing.T) {
	backend := &w3cBackend{
		calendar: "{}",
		responses: map[string]string{
			"leetcodeAggregate":   w3cMergedBody("null", 20, 40, 25),
			"recentACSubmissions": fmt.Sprintf(`{"data":{"recentACSubmissions":%s}}`, w3cACRows(20)),
		},
	}
	fetcher := w3cNewFetcher(t, backend)
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if batch.Aggregate == nil || batch.Aggregate.RecentLogsSource != recentLogsSourceRecentAC {
		t.Fatalf("aggregate = %+v，want source=%q", batch.Aggregate, recentLogsSourceRecentAC)
	}
	if len(batch.Submissions) != recentACSubmissionLimit {
		t.Fatalf("submissions = %d，want %d（降级窗口上限）", len(batch.Submissions), recentACSubmissionLimit)
	}
	for index, submission := range batch.Submissions {
		if submission.Verdict != "AC" {
			t.Fatalf("submissions[%d].Verdict = %q，want AC（recentACSubmissions 本身只含 AC）", index, submission.Verdict)
		}
	}
	if batch.FullHistory {
		t.Fatal("FullHistory 必须 false")
	}
	if len(batch.Solved) != recentACSubmissionLimit {
		t.Fatalf("solved = %d，want %d", len(batch.Solved), recentACSubmissionLimit)
	}
}

// TestW3CStatusesPassThroughAndA16A30AreNotAC（《数据从哪里来》：A_10=AC / A_16 Internal Error /
// A_30 Timeout；fetch.go：Verdict 原样、OJD 才归一）
// 把 A_30 当 TLE、把 A_16 当 AC、或在 fetcher 里改写字串都会红。
func TestW3CStatusesPassThroughAndA16A30AreNotAC(t *testing.T) {
	rows := `[
  {"id":"1001","status":"A_10","lang":"A_10","submitTime":1700000000,"question":{"titleSlug":"two-sum","title":"Two Sum","translatedTitle":"两数之和","questionFrontendId":"1"}},
  {"id":"1002","status":"A_11","lang":"A_11","submitTime":1700000001,"question":{"titleSlug":"two-sum","title":"Two Sum","translatedTitle":"两数之和","questionFrontendId":"1"}},
  {"id":"1003","status":"A_16","lang":"A_11","submitTime":1700000002,"question":{"titleSlug":"internal-error","title":"Internal","translatedTitle":"内部错误","questionFrontendId":"2"}},
  {"id":"1004","status":"A_30","lang":"A_11","submitTime":1700000003,"question":{"titleSlug":"timeout","title":"Timeout","translatedTitle":"超时","questionFrontendId":"3"}}
]`
	backend := &w3cBackend{
		calendar: "{}",
		responses: map[string]string{
			"leetcodeAggregate": w3cMergedBody(rows, 3, 4, 1),
		},
	}
	fetcher := w3cNewFetcher(t, backend)
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != 4 {
		t.Fatalf("submissions = %d，want 4（真实行一条不能少、也不能补）", len(batch.Submissions))
	}
	wantVerdicts := []string{"A_10", "A_11", "A_16", "A_30"}
	for index, want := range wantVerdicts {
		if got := batch.Submissions[index].Verdict; got != want {
			t.Fatalf("submissions[%d].Verdict = %q，want 原样 %q（fetcher 不归一）", index, got, want)
		}
	}
	if len(batch.Solved) != 1 || batch.Solved[0].ProblemKey != "two-sum" {
		t.Fatalf("solved = %+v，want 仅 two-sum 一题（A_11/A_16/A_30 都不是 AC）", batch.Solved)
	}
}
