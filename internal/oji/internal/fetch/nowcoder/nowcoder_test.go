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
	base := []Option{WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithPageDelay(0)}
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
		"1": "full_page1.html", "2": "full_page2.html", "3": "full_page3.html",
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: " 123456 ", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if batch.Platform != "NowCoder" || !batch.FullHistory || batch.Aggregate != nil {
		t.Fatalf("batch meta = %+v", batch)
	}
	if want := []string{"105", "104", "103", "102"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v", submissionIDs(batch), want)
	}
	wantKeys := []string{"213457", "213458", "213459", "213460"}
	wantVerdicts := []string{"答案正确", "运行超时", "答案错误", "答案正确"}
	for index, submission := range batch.Submissions {
		if submission.ProblemKey != wantKeys[index] || submission.Verdict != wantVerdicts[index] {
			t.Errorf("submissions[%d] = %+v, want key/verdict %s/%s",
				index, submission, wantKeys[index], wantVerdicts[index])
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

func TestFetchIncrementalWindowRules(t *testing.T) {
	allFull := map[string]string{"1": "full_page1.html", "2": "full_page2.html", "3": "full_page3.html"}
	cases := []struct {
		name      string
		request   fetch.Request
		pages     map[string]string
		pageSize  int
		wantIDs   []string
		wantPages []string
	}{
		{
			name:     "incremental stops at checkpoint",
			request:  fetch.Request{Username: "123456", SinceSubmitID: "102"},
			pages:    map[string]string{"1": "incremental_page1.html", "2": "incremental_page2.html"},
			pageSize: 3, wantIDs: []string{"105", "104", "103"}, wantPages: []string{"1", "2"},
		},
		{
			name:     "incremental walks past page without checkpoint",
			request:  fetch.Request{Username: "123456", SinceSubmitID: "100"},
			pages:    map[string]string{"1": "incremental_page1.html", "2": "incremental_page2.html", "3": "full_page3.html"},
			pageSize: 3, wantIDs: []string{"105", "104", "103", "102", "101"}, wantPages: []string{"1", "2"},
		},
		{
			name:     "incremental without checkpoint reads newest page only",
			request:  fetch.Request{Username: "123456"},
			pages:    map[string]string{"1": "full_page1.html", "2": "full_page2.html"},
			pageSize: 2, wantIDs: []string{"105", "104"}, wantPages: []string{"1"},
		},
		{
			name:    "need all ignores checkpoint",
			request: fetch.Request{Username: "123456", NeedAll: true, SinceSubmitID: "103"},
			pages:   allFull, pageSize: 2, wantIDs: []string{"105", "104", "103", "102"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var rec recorder
			var handler http.Handler
			if test.wantPages != nil {
				handler = paginatedHandler(t, &rec, test.pages)
			} else {
				handler = paginatedHandler(t, nil, test.pages)
			}
			batch, err := newTestFetcher(t, handler, WithPageSize(test.pageSize)).
				Fetch(t.Context(), test.request)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if got := submissionIDs(batch); !reflect.DeepEqual(got, test.wantIDs) {
				t.Fatalf("submission ids = %v, want %v", got, test.wantIDs)
			}
			if test.wantPages != nil {
				pages, _ := rec.snapshot()
				if !reflect.DeepEqual(pages, test.wantPages) {
					t.Fatalf("requested pages = %v, want %v", pages, test.wantPages)
				}
			}
		})
	}
}

func TestFetchEmptyProfilePage(t *testing.T) {
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{"1": "empty_page.html"}))
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 || !batch.FullHistory || batch.Aggregate != nil {
		t.Fatalf("empty page batch = %+v", batch)
	}
}

func TestFetchRejectsUnexpectedPage(t *testing.T) {
	// 登录/权限页 = 不可用（需重绑或先在平台登录），不是「解析失败」也不是「抓取失败」。
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{"1": "blocked_page.html"}))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if kind, ok := fetch.FailureKindOf(err); !ok || kind != fetch.FailureForbidden {
		t.Fatalf("kind = %v (classified=%v), want %s (err=%v)", kind, ok, fetch.FailureForbidden, err)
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
				t.Fatalf("kind = %v (classified=%v), want %s", kind, ok, fetch.FailureParse)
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
		// 存量脏绑定（数字 ID 规则之前写入的牛客昵称）必须在发请求前被类型化拒绝。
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
				t.Fatalf("errors.As(*fetch.InvalidHandleError) = %v, want %v", got, test.wantTyped)
			}
			if test.wantTyped && (invalidHandle.Platform != string(ojkit.NowCoder) ||
				!strings.Contains(invalidHandle.Hint, "请解绑后重新绑定")) {
				t.Fatalf("invalid handle = %+v, want platform NowCoder + rebind hint", invalidHandle)
			}
		})
	}
}

func TestFetchIsIdempotentForSameFixture(t *testing.T) {
	fetcher := newTestFetcher(t, paginatedHandler(t, nil, map[string]string{
		"1": "full_page1.html", "2": "full_page2.html", "3": "full_page3.html",
	}), WithPageSize(2))
	request := fetch.Request{Username: "123456", NeedAll: true}
	first, err := fetcher.Fetch(t.Context(), request)
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	second, err := fetcher.Fetch(t.Context(), request)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("same fixture produced different batches: %+v vs %+v", first, second)
	}
}

func TestFetchSurfacesHTTPStatus(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "blocked by waf", http.StatusForbidden)
	}))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456", NeedAll: true})
	if kind, ok := fetch.FailureKindOf(err); !ok || kind != fetch.FailureForbidden {
		t.Fatalf("kind = %v (classified=%v), want %s", kind, ok, fetch.FailureForbidden)
	}
}

// TestFetchClassifiesTransportError covers 网络层失败单独一类（临时故障，可退避重试）。
func TestFetchClassifiesTransportError(t *testing.T) {
	fetcher := New(WithHTTPDoer(fetch.HTTPDoerFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	})))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "123456"})
	if kind, ok := fetch.FailureKindOf(err); !ok || kind != fetch.FailureTransport {
		t.Fatalf("kind = %v (classified=%v), want %s", kind, ok, fetch.FailureTransport)
	}
}

func TestImplementsFetchContract(t *testing.T) {
	var _ fetch.Fetcher = New()
	if got := New().Platform(); got != "NowCoder" {
		t.Fatalf("Platform() = %q, want NowCoder", got)
	}
}
