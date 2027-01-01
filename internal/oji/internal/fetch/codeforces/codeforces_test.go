package codeforces

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
)

type recorder struct {
	mu      sync.Mutex
	queries []url.Values
}

func (r *recorder) record(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, req.URL.Query())
}

func (r *recorder) all() []url.Values {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]url.Values(nil), r.queries...)
}

func newTestFetcher(t *testing.T, handler http.Handler, opts ...Option) *Fetcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base := []Option{WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithRateLimit(0), WithRetry(1, 0)}
	return New(append(base, opts...)...)
}

func writeBody(w io.Writer, body string) { _, _ = io.WriteString(w, body) }

func readFixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(body)
}

func TestFetchParsesSubmissionsAndSolved(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeBody(w, readFixture(t, "parse_fixture.json"))
	}))
	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: " jiangly "})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if batch.Platform != "CodeForces" || !batch.FullHistory || batch.Aggregate != nil {
		t.Fatalf("batch meta = %+v", batch)
	}
	if len(batch.Submissions) != 4 {
		t.Fatalf("submissions = %d, want 4", len(batch.Submissions))
	}
	wantKeys := []string{"1679-B", "1679-B", "1-A1", "acmsguru-108"}
	wantVerdicts := []string{"OK", "WRONG_ANSWER", "COMPILATION_ERROR", "OK"}
	wantContests := []string{"1679", "1679", "1", ""}
	for i, sub := range batch.Submissions {
		if sub.ProblemKey != wantKeys[i] || sub.Verdict != wantVerdicts[i] || sub.ContestID != wantContests[i] {
			t.Errorf("submission[%d] = %+v, want key/verdict/contest %s/%s/%s",
				i, sub, wantKeys[i], wantVerdicts[i], wantContests[i])
		}
	}
	if batch.Submissions[0].ExternalSubmitID != "105" || batch.Submissions[0].Language != "GNU C++20" ||
		batch.Submissions[0].ProblemName != "Stone Age Problem" {
		t.Errorf("submission[0] = %+v", batch.Submissions[0])
	}
	if got, want := batch.Submissions[0].SubmittedAt, time.Unix(1700000100, 0).UTC(); !got.Equal(want) {
		t.Errorf("SubmittedAt = %v, want %v", got, want)
	}
	if len(batch.Solved) != 2 {
		t.Fatalf("solved = %+v, want 2 entries", batch.Solved)
	}
	if batch.Solved[0].ProblemKey != "acmsguru-108" || !batch.Solved[0].FirstACAt.Equal(time.Unix(1699999800, 0).UTC()) {
		t.Errorf("solved[0] = %+v", batch.Solved[0])
	}
	if batch.Solved[1].ProblemKey != "1679-B" || !batch.Solved[1].FirstACAt.Equal(time.Unix(1700000100, 0).UTC()) {
		t.Errorf("solved[1] = %+v", batch.Solved[1])
	}
	queries := rec.all()
	if len(queries) != 1 || queries[0].Get("handle") != "jiangly" ||
		queries[0].Get("from") != "1" || queries[0].Get("count") != "1000" {
		t.Fatalf("queries = %v, want one handle=jiangly from=1 count=1000", queries)
	}
}

func TestFetchIncrementalStopsAtCheckpoint(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch r.URL.Query().Get("from") {
		case "1":
			writeBody(w, readFixture(t, "incremental_page1.json"))
		case "3":
			writeBody(w, readFixture(t, "incremental_page2.json"))
		default:
			http.Error(w, "unexpected from", http.StatusBadRequest)
		}
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist", SinceSubmitID: "102"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	var got, froms []string
	for _, sub := range batch.Submissions {
		got = append(got, sub.ExternalSubmitID)
	}
	for _, query := range rec.all() {
		froms = append(froms, query.Get("from"))
	}
	if want := []string{"105", "104", "103"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("submission ids = %v, want %v", got, want)
	}
	if want := []string{"1", "3"}; !reflect.DeepEqual(froms, want) {
		t.Fatalf("requested pages = %v, want %v", froms, want)
	}
}

func TestFetchRetriesTransientErrors(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		current := calls
		mu.Unlock()
		if current < 3 {
			http.Error(w, "error code: 502", http.StatusBadGateway)
			return
		}
		writeBody(w, readFixture(t, "retry_ok.json"))
	}), WithRetry(3, 0))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	if len(batch.Submissions) != 1 || batch.Submissions[0].ExternalSubmitID != "301" {
		t.Fatalf("submissions = %+v", batch.Submissions)
	}
}

func TestFetchIsIdempotentForSameFixture(t *testing.T) {
	body := readFixture(t, "parse_fixture.json")
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBody(w, body)
	}))
	request := fetch.Request{Username: "jiangly"}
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

func TestFetchRejectsRowsWithoutProblemIdentity(t *testing.T) {
	body := readFixture(t, "missing_identity.json")
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBody(w, body)
	}))
	if _, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist"}); err == nil {
		t.Fatal("expected an error for a row without contest identity")
	}
}

func TestFetchRejectsInvalidCheckpoint(t *testing.T) {
	fetcher := New(WithHTTPDoer(fetch.HTTPDoerFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("no request must be sent for an invalid checkpoint")
		return nil, nil
	})))
	if _, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist", SinceSubmitID: "not-a-number"}); err == nil {
		t.Fatal("expected an error for an invalid checkpoint")
	}
}

// TestFetchClassifiesHandleMissing covers the only signal that means "账号不存在":
// HTTP 400 whose user.status body carries the documented handle-not-found complaint.
func TestFetchClassifiesHandleMissing(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		writeBody(w, `{"status":"FAILED","comment":"handle: User with handle ghost not found"}`)
	}))
	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "ghost"})
	if kind, ok := fetch.FailureKindOf(err); !ok || kind != fetch.FailureHandleMissing {
		t.Fatalf("kind = %v (classified=%v), want %s (err=%v)", kind, ok, fetch.FailureHandleMissing, err)
	}
}

// TestFetchDoesNotTreatBareStatusAsHandleMissing covers 非 400 状态：平台侧问题，
// 不是「账号不存在」。以前按 "not found" 子串匹配，风控/缺省会误判成绑定错了。
func TestFetchDoesNotTreatBareStatusAsHandleMissing(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   fetch.FailureKind
	}{
		{name: "bad request without the handle complaint", status: http.StatusBadRequest, want: fetch.FailureDataUnavailable},
		{name: "not found", status: http.StatusNotFound, want: fetch.FailureDataUnavailable},
		{name: "server error", status: http.StatusInternalServerError, want: fetch.FailureDataUnavailable},
		{name: "too many requests", status: http.StatusTooManyRequests, want: fetch.FailureRateLimited},
		{name: "forbidden", status: http.StatusForbidden, want: fetch.FailureForbidden},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "upstream says no", test.status)
			}))
			_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist"})
			if kind, ok := fetch.FailureKindOf(err); !ok || kind != test.want {
				t.Fatalf("kind = %v (classified=%v), want %s (err=%v)", kind, ok, test.want, err)
			}
		})
	}
}

// TestFetchClassifiesAPIFailureComment covers user.status=FAILED without an HTTP error:
// "Call limit exceeded" is throttling, anything else is a platform-side refusal.
func TestFetchClassifiesAPIFailureComment(t *testing.T) {
	cases := []struct {
		name string
		body string
		want fetch.FailureKind
	}{
		{name: "call limit", body: `{"status":"FAILED","comment":"Call limit exceeded"}`, want: fetch.FailureRateLimited},
		{name: "temporarily unavailable", body: `{"status":"FAILED","comment":"temporarily unavailable"}`, want: fetch.FailureDataUnavailable},
		{name: "unknown comment", body: `{"status":"FAILED","comment":"something else"}`, want: fetch.FailureDataUnavailable},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeBody(w, test.body)
			}))
			_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tourist"})
			if kind, ok := fetch.FailureKindOf(err); !ok || kind != test.want {
				t.Fatalf("kind = %v (classified=%v), want %s (err=%v)", kind, ok, test.want, err)
			}
		})
	}
}

func TestImplementsFetchContract(t *testing.T) {
	var _ fetch.Fetcher = New()
	if got := New().Platform(); got != "CodeForces" {
		t.Fatalf("Platform() = %q, want CodeForces", got)
	}
}
