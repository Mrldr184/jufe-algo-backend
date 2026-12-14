package nowcoder

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

// recorder records the page/pageSize query of every fixture request.
type recorder struct {
	mu    sync.Mutex
	pages []string
	sizes []string
}

func (r *recorder) record(request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pages = append(r.pages, request.URL.Query().Get("page"))
	r.sizes = append(r.sizes, request.URL.Query().Get("pageSize"))
}

func (r *recorder) snapshot() (pages, sizes []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.pages...), append([]string(nil), r.sizes...)
}

func newTestFetcher(t *testing.T, handler http.Handler, opts ...Option) *Fetcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base := []Option{
		WithBaseURL(server.URL),
		WithHTTPDoer(server.Client()),
		WithPageDelay(0),
	}
	return New(append(base, opts...)...)
}

func writeFixture(t *testing.T, writer http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = writer.Write(body)
}

// paginatedHandler serves one fixture per page number.
func paginatedHandler(t *testing.T, rec *recorder, pages map[string]string) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if rec != nil {
			rec.record(request)
		}
		name, ok := pages[request.URL.Query().Get("page")]
		if !ok {
			http.NotFound(writer, request)
			return
		}
		writeFixture(t, writer, name)
	})
}

func submissionIDs(batch fetch.Batch) []string {
	ids := make([]string, 0, len(batch.Submissions))
	for _, submission := range batch.Submissions {
		ids = append(ids, submission.ExternalSubmitID)
	}
	return ids
}

func shanghaiWallClock(year int, month time.Month, day, hour, minute, second int) time.Time {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Date(year, month, day, hour, minute, second, 0, location).UTC()
}

func TestFetchFullHistoryParsesSubmissionsAndSolved(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "full_page1.html",
		"2": "full_page2.html",
		"3": "full_page3.html",
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: " 123456 ", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if batch.Platform != "NowCoder" || !batch.FullHistory {
		t.Fatalf("batch meta = %+v", batch)
	}
	if batch.Aggregate != nil {
		t.Fatalf("NowCoder must not emit aggregate/daily: %+v", batch)
	}
	wantIDs := []string{"105", "104", "103", "102"}
	if got := submissionIDs(batch); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("submission ids = %v, want %v", got, wantIDs)
	}
	wantKeys := []string{"213457", "213458", "213459", "213460"}
	wantVerdicts := []string{"答案正确", "运行超时", "答案错误", "答案正确"}
	for index, submission := range batch.Submissions {
		if submission.ProblemKey != wantKeys[index] {
			t.Errorf("submissions[%d].ProblemKey = %q, want %q", index, submission.ProblemKey, wantKeys[index])
		}
		if submission.Verdict != wantVerdicts[index] {
			t.Errorf("submissions[%d].Verdict = %q, want raw %q", index, submission.Verdict, wantVerdicts[index])
		}
	}
	if batch.Submissions[0].ProblemName != "A+B Problem" || batch.Submissions[0].Language != "C++" {
		t.Errorf("submission[0] = %+v", batch.Submissions[0])
	}
	if got, want := batch.Submissions[0].SubmittedAt, shanghaiWallClock(2024, 1, 2, 10, 0, 5); !got.Equal(want) {
		t.Errorf("SubmittedAt = %v, want %v", got, want)
	}
	if len(batch.Solved) != 2 {
		t.Fatalf("solved = %+v, want 2 entries", batch.Solved)
	}
	if batch.Solved[0].ProblemKey != "213460" || !batch.Solved[0].FirstACAt.Equal(shanghaiWallClock(2024, 1, 2, 9, 0, 0)) {
		t.Errorf("solved[0] = %+v", batch.Solved[0])
	}
	if batch.Solved[1].ProblemKey != "213457" || !batch.Solved[1].FirstACAt.Equal(shanghaiWallClock(2024, 1, 2, 10, 0, 5)) {
		t.Errorf("solved[1] = %+v", batch.Solved[1])
	}

	pages, sizes := rec.snapshot()
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v, want %v", pages, want)
	}
	if want := []string{"2", "2", "2"}; !reflect.DeepEqual(sizes, want) {
		t.Fatalf("pageSize = %v, want %v", sizes, want)
	}
}

func TestFetchIncrementalStopsAtCheckpoint(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "incremental_page1.html",
		"2": "incremental_page2.html",
	}), WithPageSize(3))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", SinceSubmitID: "102"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if want := []string{"105", "104", "103"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v", submissionIDs(batch), want)
	}
	pages, _ := rec.snapshot()
	if want := []string{"1", "2"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v, want %v (page 3 must not be fetched)", pages, want)
	}
}

// TestFetchIncrementalWalksPastPageWithoutCheckpoint is the regression the pipeline
// needs from this side (t39): once domain.CheckpointAfter actually advances a NowCoder
// run id, an incremental fetch whose first page is entirely newer than the checkpoint
// must keep walking until it reaches the checkpoint page, then stop and drop old rows.
// (Before that fix the pipeline always passed "", so this branch only ever read page 1.)
func TestFetchIncrementalWalksPastPageWithoutCheckpoint(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "incremental_page1.html",
		"2": "incremental_page2.html",
		"3": "full_page3.html",
	}), WithPageSize(3))

	// 断点 100 只在第 2 页出现；第 1 页（105/104/103）整页都比它新。
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", SinceSubmitID: "100"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if want := []string{"105", "104", "103", "102", "101"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v（断点及更旧的 100 必须被滤掉）", submissionIDs(batch), want)
	}
	pages, _ := rec.snapshot()
	if want := []string{"1", "2"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v, want %v（命中第 2 页的断点后必须停）", pages, want)
	}
}

// TestFetchIncrementalWithoutCheckpointReadsNewestPageOnly 保持首发语义：没有断点时
// 只读最新一页（完整历史靠 BIND/REBUILD 的全量作业补）。
func TestFetchIncrementalWithoutCheckpointReadsNewestPageOnly(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, paginatedHandler(t, &rec, map[string]string{
		"1": "full_page1.html",
		"2": "full_page2.html",
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if want := []string{"105", "104"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v", submissionIDs(batch), want)
	}
	pages, _ := rec.snapshot()
	if want := []string{"1"}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("requested pages = %v, want %v", pages, want)
	}
}

func TestFetchNeedAllIgnoresCheckpoint(t *testing.T) {
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{
		"1": "full_page1.html",
		"2": "full_page2.html",
		"3": "full_page3.html",
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true, SinceSubmitID: "103"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if want := []string{"105", "104", "103", "102"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v", submissionIDs(batch), want)
	}
}

func TestFetchEmptyProfilePage(t *testing.T) {
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{"1": "empty_page.html"}))
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 {
		t.Fatalf("empty page produced rows: %+v", batch)
	}
	if !batch.FullHistory || batch.Aggregate != nil {
		t.Fatalf("batch meta = %+v", batch)
	}
}

func TestFetchRejectsUnexpectedPage(t *testing.T) {
	// 登录/权限页 = 不可用（需重绑或先在平台登录），不是「解析失败」也不是「抓取失败」。
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{"1": "blocked_page.html"}))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	kind, ok := fetch.FailureKindOf(err)
	if !ok || kind != fetch.FailureForbidden {
		t.Fatalf("kind = %v (classified=%v), want %s（错误 = %v）", kind, ok, fetch.FailureForbidden, err)
	}
}

func TestFetchRejectsMalformedRows(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
		wantErr string
	}{
		{name: "bad time", fixture: "bad_time_page.html", wantErr: "invalid submit time"},
		{name: "missing cells", fixture: "bad_cells_page.html", wantErr: "expected 9 cells"},
		{name: "missing problem link", fixture: "bad_link_page.html", wantErr: "no link"},
		{name: "bad run id", fixture: "bad_runid_page.html", wantErr: "invalid run id"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{"1": test.fixture}))
			_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			if kind, ok := fetch.FailureKindOf(err); !ok || kind != fetch.FailureParse {
				t.Fatalf("kind = %v (classified=%v), want %s（页面改版 = 解析失败）", kind, ok, fetch.FailureParse)
			}
		})
	}
}

func TestFetchRejectsInvalidInputWithoutSendingRequest(t *testing.T) {
	fetcher := New(WithHTTPDoer(fetch.HTTPDoerFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("no request must be sent for invalid input")
		return nil, nil
	})))
	cases := []struct {
		name      string
		request   fetch.Request
		wantErr   string
		wantTyped bool
	}{
		{name: "empty username", request: fetch.Request{}, wantErr: "username is empty"},
		// 存量脏绑定（t19 之前写入的牛客昵称）必须在发请求前被类型化拒绝。
		{name: "legacy nickname", request: fetch.Request{Username: "tester"}, wantErr: "牛客绑定需要数字 ID", wantTyped: true},
		{name: "nickname with digits", request: fetch.Request{Username: "user123"}, wantErr: "牛客绑定需要数字 ID", wantTyped: true},
		{name: "too long id", request: fetch.Request{Username: strings.Repeat("9", 21)}, wantErr: "牛客绑定需要数字 ID", wantTyped: true},
		{name: "full-width digits", request: fetch.Request{Username: "１２３４５６"}, wantErr: "牛客绑定需要数字 ID", wantTyped: true},
		{name: "invalid checkpoint", request: fetch.Request{Username: "123", SinceSubmitID: "later"}, wantErr: "invalid since checkpoint"},
		{name: "negative checkpoint", request: fetch.Request{Username: "123", SinceSubmitID: "-1"}, wantErr: "invalid since checkpoint"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := fetcher.Fetch(t.Context(), test.request)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			var invalidHandle *fetch.InvalidHandleError
			if got := errors.As(err, &invalidHandle); got != test.wantTyped {
				t.Fatalf("errors.As(*fetch.InvalidHandleError) = %v，want %v（错误必须类型化）", got, test.wantTyped)
			}
			if test.wantTyped {
				if invalidHandle.Platform != string(ojkit.NowCoder) {
					t.Fatalf("Platform = %q，want NowCoder", invalidHandle.Platform)
				}
				if !strings.Contains(invalidHandle.Hint, "请解绑后重新绑定") {
					t.Fatalf("Hint = %q，必须给出处置指引", invalidHandle.Hint)
				}
			}
		})
	}
}

func TestFetchIsIdempotentForSameFixture(t *testing.T) {
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{
		"1": "full_page1.html",
		"2": "full_page2.html",
		"3": "full_page3.html",
	}), WithPageSize(2))
	request := fetch.Request{Username: "123456", NeedAll: true}

	first, err := fetcher.Fetch(t.Context(), request)
	if err != nil {
		t.Fatalf("first Fetch returned error: %v", err)
	}
	second, err := fetcher.Fetch(t.Context(), request)
	if err != nil {
		t.Fatalf("second Fetch returned error: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("same fixture produced different batches: first=%+v second=%+v", first, second)
	}
}

func TestFetchSurfacesHTTPStatus(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "blocked by waf", http.StatusForbidden)
	}))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	kind, ok := fetch.FailureKindOf(err)
	if !ok || kind != fetch.FailureForbidden {
		t.Fatalf("kind = %v (classified=%v), want %s（错误 = %v）", kind, ok, fetch.FailureForbidden, err)
	}
}

// TestFetchClassifiesTransportError covers 网络层失败单独一类（临时故障，可退避重试）。
func TestFetchClassifiesTransportError(t *testing.T) {
	fetcher := New(WithHTTPDoer(fetch.HTTPDoerFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	})))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456"})
	kind, ok := fetch.FailureKindOf(err)
	if !ok || kind != fetch.FailureTransport {
		t.Fatalf("kind = %v (classified=%v), want %s（错误 = %v）", kind, ok, fetch.FailureTransport, err)
	}
}

func TestImplementsFetchContract(t *testing.T) {
	var _ fetch.Fetcher = New()
	if got := New().Platform(); got != "NowCoder" {
		t.Fatalf("Platform() = %q, want NowCoder", got)
	}
}
