package nowcoder

// 牛客 fetcher 的 checkpoint / 失败边界 / verdict 原样（《数据从哪里来》）。

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"jufe-algo/internal/oji/internal/fetch"
)

// TestW3CCheckpointKeepsOnlyStrictlyNewerRows：checkpoint 落在页中间（104）时只保留 > 104。
func TestW3CCheckpointKeepsOnlyStrictlyNewerRows(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "incremental_page1.html",
	}), WithPageSize(3))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", SinceSubmitID: "104"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got, want := submissionIDs(batch), []string{"105"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("submission ids = %v, want %v", got, want)
	}
	if pages, _ := rec.snapshot(); !reflect.DeepEqual(pages, []string{"1"}) {
		t.Fatalf("requested pages = %v, want [1]", pages)
	}
}

// TestW3CIncrementalMalformedPageFailsWholeFetch：第 2 页坏行必须让整次 Fetch 失败且返回空 batch。
func TestW3CIncrementalMalformedPageFailsWholeFetch(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "incremental_page1.html",
		"2": "bad_time_page.html",
	}), WithPageSize(3))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", SinceSubmitID: "100"})
	if err == nil || !strings.Contains(err.Error(), "invalid submit time") {
		t.Fatalf("err = %v, want invalid submit time", err)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 || batch.Aggregate != nil {
		t.Fatalf("失败时返回了部分 batch: %+v", batch)
	}
	if pages, _ := rec.snapshot(); !reflect.DeepEqual(pages, []string{"1", "2"}) {
		t.Fatalf("requested pages = %v, want [1 2]", pages)
	}
}

// TestW3CVerdictsStayRawAndPartialIsNotAC：部分正确不归一、也不算过题。
func TestW3CVerdictsStayRawAndPartialIsNotAC(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writeFixture(t, writer, "partial_page.html")
	}))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != 2 {
		t.Fatalf("submissions = %d, want 2", len(batch.Submissions))
	}
	if got := batch.Submissions[0].Verdict; got != "部分正确" {
		t.Fatalf("verdict = %q, want 部分正确", got)
	}
	if got := batch.Submissions[1].Verdict; got != "答案正确" {
		t.Fatalf("verdict = %q, want 答案正确", got)
	}
	if len(batch.Solved) != 1 || batch.Solved[0].ProblemKey != batch.Submissions[1].ProblemKey {
		t.Fatalf("solved = %+v, want only the 答案正确 row's key %q",
			batch.Solved, batch.Submissions[1].ProblemKey)
	}
}
