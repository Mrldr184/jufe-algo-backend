package nowcoder

// W3 独立测试（第二段）· 牛客 fetcher 的 checkpoint / 失败边界 / verdict 原样
// （《数据从哪里来》；fetch.go 契约；I-168 的 NC 口径待 fetcher 定，这里锁定已实现语义）。
//
// 复用同包既有 fixture 与 newTestFetcher（仅测试文件之间共享，不改任何 _test.go）。
// PR 档可跑：全部走 httptest，无外网、无 DSN。

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"jufe-algo/internal/oji/internal/fetch"
)

// TestW3CCheckpointKeepsOnlyStrictlyNewerRows（《数据从哪里来》 增量窗口；fetch.Request 注释）
//
// checkpoint 落在页中间（104）时，页 [105,104,103] 只需读第 1 页且 keepAfter 必须
// 丢掉 ==checkpoint 的 104 与更老的 103。实现改成 >=、或继续翻页都会红。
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
		t.Fatalf("submission ids = %v，want %v（只保留 > checkpoint 的 105）", got, want)
	}
	pages, _ := rec.snapshot()
	if want := []string{"1"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v，want %v（已触达 checkpoint 不再翻页）", pages, want)
	}
}

// TestW3CIncrementalMalformedPageFailsWholeFetch（《数据从哪里来》；包注释“失败不越过断点”）
//
// 第 1 页正常、第 2 页含坏时间：整次 Fetch 必须报错并返回空 batch，不能在跳过
// 坏行后把第 1 页当成成功结果（否则 worker 可能推进 checkpoint 丢掉第 2 页的行）。
func TestW3CIncrementalMalformedPageFailsWholeFetch(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "incremental_page1.html",
		"2": "bad_time_page.html",
	}), WithPageSize(3))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", SinceSubmitID: "100"})
	if err == nil || !strings.Contains(err.Error(), "invalid submit time") {
		t.Fatalf("err = %v，want invalid submit time（坏行必须让整批失败）", err)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 || batch.Aggregate != nil {
		t.Fatalf("失败时返回了部分 batch: %+v", batch)
	}
	pages, _ := rec.snapshot()
	if want := []string{"1", "2"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v，want %v（坏页确实被读到才失败）", pages, want)
	}
}

// w3cPartialPage 是两行 9 列练习页：部分正确（score=100）与答案正确。
func w3cPartialPage() string {
	return `<!DOCTYPE html>
<html lang="zh-CN"><body>
<div class="my-state-item"><span class="state-label">次提交</span><span class="state-num">2</span></div>
<table class="table-hover"><thead><tr><th>运行号</th><th>题目</th><th>结果</th><th>得分</th><th>时间</th><th>内存</th><th>代码长度</th><th>语言</th><th>提交时间</th></tr></thead>
<tbody>
<tr><td>201</td><td><a href="/acm/problem/9001">Partial</a></td><td>部分正确</td><td>100</td><td>1ms</td><td>2KB</td><td>3B</td><td>C++</td><td>2024-01-03 10:00:00</td></tr>
<tr><td>202</td><td><a href="/acm/problem/9002">Accepted</a></td><td>答案正确</td><td>100</td><td>1ms</td><td>2KB</td><td>3B</td><td>C++</td><td>2024-01-03 09:00:00</td></tr>
</tbody></table>
</body></html>`
}

// TestW3CVerdictsStayRawAndPartialIsNotAC（fetch.go：Verdict 原样；Solved 仅本批 AC）
//
// fetcher 不得把“部分正确”归一成 WA/AC，也不得因 score=100 就把部分正确算过题。
func TestW3CVerdictsStayRawAndPartialIsNotAC(t *testing.T) {
	page := w3cPartialPage()
	fetcher := newTestFetcher(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte(page))
	}))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != 2 {
		t.Fatalf("submissions = %d，want 2", len(batch.Submissions))
	}
	if got := batch.Submissions[0].Verdict; got != "部分正确" {
		t.Fatalf("verdict = %q，want 原样 %q（fetcher 不做归一）", got, "部分正确")
	}
	if got := batch.Submissions[1].Verdict; got != "答案正确" {
		t.Fatalf("verdict = %q，want 原样 %q", got, "答案正确")
	}
	if len(batch.Solved) != 1 {
		t.Fatalf("solved = %+v，want 只有答案正确的一题（部分正确不是 AC）", batch.Solved)
	}
	if batch.Solved[0].ProblemKey != batch.Submissions[1].ProblemKey {
		t.Fatalf("solved key = %q，want 答案正确行的 key %q",
			batch.Solved[0].ProblemKey, batch.Submissions[1].ProblemKey)
	}
}
