package atcoder

// 上游全局窗口探测（《数据从哪里来》）：v3/from/<from_second> 是判断「源还在不在更新」的唯一匿名依据。
//
// 口径：窗口非空 → 回报窗口内最新的 epoch_second；窗口为空 → (零值, 0, nil)，不是错误；
// 非 200 / 解析失败 → error（由 app 层记 unknown 并脱敏）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newProbeFetcher builds a fetcher whose base URL is the real user-submissions shape, so
// the probe can derive the /from/<second> window from it.
func newProbeFetcher(t *testing.T, handler http.Handler) *Fetcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(
		WithBaseURL(server.URL+"/atcoder/atcoder-api/v3/user/submissions"),
		WithHTTPDoer(server.Client()),
		WithPageDelay(0),
	)
}

func TestProbeNewestSinceReadsGlobalWindow(t *testing.T) {
	since := time.Unix(1_700_000_000, 0).UTC()
	var gotPath string
	fetcher := newProbeFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		writeBody(w, readFixture(t, "parse_fixture.json"))
	}))

	newest, rows, err := fetcher.ProbeNewestSince(context.Background(), since)
	if err != nil {
		t.Fatalf("ProbeNewestSince: %v", err)
	}
	wantPath := "/atcoder/atcoder-api/v3/from/" + strconv.FormatInt(since.Unix(), 10)
	if gotPath != wantPath {
		t.Fatalf("probe path = %q, want %q（全局窗口按 since 的 epoch 秒）", gotPath, wantPath)
	}
	if rows != 4 {
		t.Fatalf("rows = %d, want 4", rows)
	}
	// parse_fixture.json 的最新 epoch 是 1700000100。
	if !newest.Equal(time.Unix(1_700_000_100, 0).UTC()) {
		t.Fatalf("newest = %v, want 1700000100", newest)
	}
}

func TestProbeEmptyWindowIsNotAnError(t *testing.T) {
	fetcher := newProbeFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBody(w, "[]")
	}))
	newest, rows, err := fetcher.ProbeNewestSince(context.Background(), time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatalf("an empty window must not be an error: %v", err)
	}
	if !newest.IsZero() || rows != 0 {
		t.Fatalf("newest/rows = %v/%d, want zero/0（空窗口 = 上游没有新数据）", newest, rows)
	}
}

func TestProbeRequiresSubmissionsBaseURL(t *testing.T) {
	fetcher := New(WithBaseURL("https://example.test/atcoder/atcoder-api/v3"))
	_, _, err := fetcher.ProbeNewestSince(context.Background(), time.Unix(1_700_000_000, 0))
	if err == nil || !strings.Contains(err.Error(), "/user/submissions") {
		t.Fatalf("err = %v, want a loud complaint about the unexpected base url", err)
	}
}

func TestProbeHTTPErrorIsReported(t *testing.T) {
	fetcher := newProbeFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeBody(w, "<html>maintenance</html>")
	}))
	_, _, err := fetcher.ProbeNewestSince(context.Background(), time.Unix(1_700_000_000, 0))
	if err == nil {
		t.Fatal("a non-200 window response must be an error")
	}
	if !strings.Contains(err.Error(), "http 503") {
		t.Fatalf("err = %v, want the status code (app 层据此脱敏)", err)
	}
}

func TestProbeParseFailureIsReported(t *testing.T) {
	fetcher := newProbeFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBody(w, "<html>not json</html>")
	}))
	_, _, err := fetcher.ProbeNewestSince(context.Background(), time.Unix(1_700_000_000, 0))
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("err = %v, want a decode failure", err)
	}
}
