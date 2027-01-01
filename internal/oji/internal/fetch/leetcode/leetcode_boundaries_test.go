package leetcode

// 力扣 CN fetcher 的零假行 / 上限 / 降级来源 / 状态原样
// （《数据从哪里来》；fetch.go 契约：Verdict 原样、FullHistory 仅全历史平台为 true）。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jufe-algo/internal/oji/internal/fetch"
)

// boundaryBackend 按 operationName 返回内联 GraphQL 响应。
type boundaryBackend struct{ responses map[string]string }

func (b *boundaryBackend) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		body, ok := b.responses[graphQLOperation(request)]
		if !ok {
			http.NotFound(writer, request)
			return
		}
		_, _ = writer.Write([]byte(body))
	})
}

func newBoundaryFetcher(t *testing.T, backend *boundaryBackend) *Fetcher {
	t.Helper()
	server := httptest.NewServer(backend.handler())
	t.Cleanup(server.Close)
	return New(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithRateLimit(0), WithRetry(1, 0))
}

// boundaryRecentRows 生成 n 条 recentSubmissions 行；statuses 不足时用 A_10 填充。
func boundaryRecentRows(n int, statuses ...string) string {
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

func boundaryMergedBody(recent string, acTotal, totalSubmits, acSubmits int64) string {
	return fmt.Sprintf(
		`{"data":{"userProfilePublicProfile":{"submissionProgress":{"acTotal":%d,"totalSubmissions":%d,"acSubmissions":%d}},"recentSubmissions":%s}}`,
		acTotal, totalSubmits, acSubmits, recent)
}

func boundaryACRows(n int) string {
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

// TestW3CRecentWindowCapsAt30WithoutSynthesis：服务端给 35 条时必须恰好取前 30 条。
func TestW3CRecentWindowCapsAt30WithoutSynthesis(t *testing.T) {
	backend := &boundaryBackend{responses: map[string]string{
		"leetcodeAggregate": boundaryMergedBody(boundaryRecentRows(35), 512, 1203, 698),
	}}
	batch, err := newBoundaryFetcher(t, backend).Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != recentSubmissionLimit {
		t.Fatalf("submissions = %d, want %d（档位上限）", len(batch.Submissions), recentSubmissionLimit)
	}
	want := make([]string, 0, recentSubmissionLimit)
	for index := 0; index < recentSubmissionLimit; index++ {
		want = append(want, fmt.Sprintf("s%d", index+1))
	}
	if got := submissionIDs(batch); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("submission ids = %v, want 前 %d 条 %v", got, recentSubmissionLimit, want)
	}
	if batch.FullHistory {
		t.Fatal("力扣没有全历史流水，FullHistory 必须 false")
	}
	if batch.Aggregate == nil || batch.Aggregate.RecentLogsSource != recentLogsSourceRecentSubmissions {
		t.Fatalf("aggregate = %+v, want source=%q", batch.Aggregate, recentLogsSourceRecentSubmissions)
	}
	if batch.Aggregate.TotalAC != 512 || batch.Aggregate.TotalSubmits != 1203 || batch.Aggregate.ACSubmits != 698 {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	if len(batch.Solved) != recentSubmissionLimit {
		t.Fatalf("solved = %d, want %d", len(batch.Solved), recentSubmissionLimit)
	}
}

// TestW3CDegradedWindowCapsAt15AndMarksSource：recentSubmissions 为 null 时必须走 AC 兜底、上限 15、全部 AC。
func TestW3CDegradedWindowCapsAt15AndMarksSource(t *testing.T) {
	backend := &boundaryBackend{responses: map[string]string{
		"leetcodeAggregate":   boundaryMergedBody("null", 20, 40, 25),
		"recentACSubmissions": fmt.Sprintf(`{"data":{"recentACSubmissions":%s}}`, boundaryACRows(20)),
	}}
	batch, err := newBoundaryFetcher(t, backend).Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if batch.Aggregate == nil || batch.Aggregate.RecentLogsSource != recentLogsSourceRecentAC {
		t.Fatalf("aggregate = %+v, want source=%q", batch.Aggregate, recentLogsSourceRecentAC)
	}
	if len(batch.Submissions) != recentACSubmissionLimit {
		t.Fatalf("submissions = %d, want %d", len(batch.Submissions), recentACSubmissionLimit)
	}
	for index, submission := range batch.Submissions {
		if submission.Verdict != "AC" {
			t.Fatalf("submissions[%d].Verdict = %q, want AC", index, submission.Verdict)
		}
	}
	if batch.FullHistory {
		t.Fatal("FullHistory 必须 false")
	}
	if len(batch.Solved) != recentACSubmissionLimit {
		t.Fatalf("solved = %d, want %d", len(batch.Solved), recentACSubmissionLimit)
	}
}

// TestW3CStatusesPassThroughAndA16A30AreNotAC：A_10/A_11/A_16/A_30 原样透传，仅 A_10 算 AC。
func TestW3CStatusesPassThroughAndA16A30AreNotAC(t *testing.T) {
	rows, err := os.ReadFile(filepath.Join("testdata", "statuses_rows.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	backend := &boundaryBackend{responses: map[string]string{
		"leetcodeAggregate": boundaryMergedBody(string(rows), 3, 4, 1),
	}}
	batch, err := newBoundaryFetcher(t, backend).Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != 4 {
		t.Fatalf("submissions = %d, want 4", len(batch.Submissions))
	}
	for index, want := range []string{"A_10", "A_11", "A_16", "A_30"} {
		if got := batch.Submissions[index].Verdict; got != want {
			t.Fatalf("submissions[%d].Verdict = %q, want 原样 %q", index, got, want)
		}
	}
	if len(batch.Solved) != 1 || batch.Solved[0].ProblemKey != "two-sum" {
		t.Fatalf("solved = %+v, want 仅 two-sum 一题", batch.Solved)
	}
}
