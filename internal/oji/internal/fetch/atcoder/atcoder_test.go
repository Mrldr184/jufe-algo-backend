package atcoder

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	out := make([]url.Values, len(r.queries))
	copy(out, r.queries)
	return out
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

func writeBody(w io.Writer, body string) { _, _ = io.WriteString(w, body) }

const parseFixture = `[
  {"id":9001,"epoch_second":1700000100,"problem_id":"abc372_c","contest_id":"abc372","user_id":"tester","language":"C++ (GCC 12.2.0)","result":"AC","execution_time":10},
  {"id":9002,"epoch_second":1700000000,"problem_id":"ABC001_A","contest_id":"abc001","user_id":"tester","language":"PyPy3","result":"WA","execution_time":20},
  {"id":9003,"epoch_second":1699999900,"problem_id":"abc372_c","contest_id":"abc372","user_id":"tester","language":"C++ (GCC 12.2.0)","result":"AC","execution_time":30},
  {"id":9004,"epoch_second":1699999800,"problem_id":"ARC123_B","contest_id":"arc123","user_id":"tester","language":"Rust","result":"AC","execution_time":40}
]`

func TestFetchParsesSubmissionsAndSolved(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeBody(w, parseFixture)
	}))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: " tester ", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if batch.Platform != "AtCoder" || !batch.FullHistory {
		t.Fatalf("batch meta = %+v", batch)
	}
	if batch.Aggregate != nil {
		t.Fatalf("AtCoder must not emit aggregate/daily: %+v", batch)
	}
	if len(batch.Submissions) != 4 {
		t.Fatalf("submissions = %d, want 4", len(batch.Submissions))
	}
	wantKeys := []string{"abc372_c", "abc001_a", "abc372_c", "arc123_b"}
	wantNames := []string{"abc372_c", "ABC001_A", "abc372_c", "ARC123_B"}
	wantVerdicts := []string{"AC", "WA", "AC", "AC"}
	for i, sub := range batch.Submissions {
		if sub.ProblemKey != wantKeys[i] {
			t.Errorf("submissions[%d].ProblemKey = %q, want %q", i, sub.ProblemKey, wantKeys[i])
		}
		if sub.ProblemName != wantNames[i] {
			t.Errorf("submissions[%d].ProblemName = %q, want %q", i, sub.ProblemName, wantNames[i])
		}
		if sub.Verdict != wantVerdicts[i] {
			t.Errorf("submissions[%d].Verdict = %q, want raw %q", i, sub.Verdict, wantVerdicts[i])
		}
	}
	if batch.Submissions[0].ExternalSubmitID != "9001" || batch.Submissions[0].ContestID != "abc372" {
		t.Errorf("submission[0] = %+v", batch.Submissions[0])
	}
	if got, want := batch.Submissions[0].SubmittedAt, time.Unix(1700000100, 0).UTC(); !got.Equal(want) {
		t.Errorf("SubmittedAt = %v, want %v", got, want)
	}

	if len(batch.Solved) != 2 {
		t.Fatalf("solved = %+v, want 2 entries", batch.Solved)
	}
	if batch.Solved[0].ProblemKey != "arc123_b" || !batch.Solved[0].FirstACAt.Equal(time.Unix(1699999800, 0).UTC()) {
		t.Errorf("solved[0] = %+v", batch.Solved[0])
	}
	if batch.Solved[1].ProblemKey != "abc372_c" || !batch.Solved[1].FirstACAt.Equal(time.Unix(1699999900, 0).UTC()) {
		t.Errorf("solved[1] = %+v", batch.Solved[1])
	}

	queries := rec.all()
	if len(queries) != 1 {
		t.Fatalf("requests = %d, want 1", len(queries))
	}
	if queries[0].Get("user") != "tester" || queries[0].Get("from_second") != "0" {
		t.Errorf("query = %v", queries[0])
	}
}

func TestFetchIncrementalUsesCheckpoint(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		writeBody(w, `[
          {"id":9101,"epoch_second":1700000200,"problem_id":"abc372_d","contest_id":"abc372","result":"AC"},
          {"id":9102,"epoch_second":1700000300,"problem_id":"abc372_e","contest_id":"abc372","result":"WA"}
        ]`)
	}))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{
		Username: "tester", SinceSubmitID: "1700000000",
	})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if len(batch.Submissions) != 2 {
		t.Fatalf("submissions = %d, want 2", len(batch.Submissions))
	}
	queries := rec.all()
	if len(queries) != 1 {
		t.Fatalf("requests = %d, want 1", len(queries))
	}
	if got := queries[0].Get("from_second"); got != "1700000000" {
		t.Fatalf("from_second = %q, want checkpoint 1700000000", got)
	}
}

func TestFetchPaginatesAndDeduplicatesBoundary(t *testing.T) {
	var rec recorder
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		switch r.URL.Query().Get("from_second") {
		case "0":
			writeBody(w, `[
              {"id":1,"epoch_second":100,"problem_id":"abc_a","contest_id":"abc","result":"AC"},
              {"id":2,"epoch_second":101,"problem_id":"abc_b","contest_id":"abc","result":"WA"}
            ]`)
		case "101":
			writeBody(w, `[
              {"id":2,"epoch_second":101,"problem_id":"abc_b","contest_id":"abc","result":"WA"},
              {"id":3,"epoch_second":102,"problem_id":"abc_c","contest_id":"abc","result":"AC"}
            ]`)
		case "102":
			writeBody(w, "[]")
		default:
			http.Error(w, "unexpected from_second", http.StatusBadRequest)
		}
	}), WithPageSize(2))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester", NeedAll: true})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	var ids []string
	for _, sub := range batch.Submissions {
		ids = append(ids, sub.ExternalSubmitID)
	}
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("submission ids = %v, want %v", ids, want)
	}
	var froms []string
	for _, query := range rec.all() {
		froms = append(froms, query.Get("from_second"))
	}
	if want := []string{"0", "101", "102"}; !reflect.DeepEqual(froms, want) {
		t.Fatalf("requested from_second = %v, want %v", froms, want)
	}
}

func TestFetchIsIdempotentForSameFixture(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeBody(w, parseFixture)
	}))
	request := fetch.Request{Username: "tester"}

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

func TestFetchRejectsRowsWithoutProblemKey(t *testing.T) {
	fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeBody(w, `[
          {"id":1,"epoch_second":100,"problem_id":"","contest_id":"abc","result":"AC"}
        ]`)
	}))
	if _, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester", NeedAll: true}); err == nil {
		t.Fatal("expected an error for a row without a problem id")
	}
}

// TestFetchClassifiesFailures covers the mirror's failure surface: 5xx/403 are
// platform-side refusals, a non-JSON body is a parse failure, and transport errors are
// network failures — three different answers for the user, never "账号不存在".
func TestFetchClassifiesFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   fetch.FailureKind
	}{
		{name: "server error", status: http.StatusInternalServerError, body: "mirror down", want: fetch.FailureDataUnavailable},
		{name: "not found", status: http.StatusNotFound, body: "no such window", want: fetch.FailureDataUnavailable},
		{name: "forbidden", status: http.StatusForbidden, body: "blocked", want: fetch.FailureForbidden},
		{name: "rate limited", status: http.StatusTooManyRequests, body: "slow down", want: fetch.FailureRateLimited},
		{name: "html instead of json", status: 0, body: "<html>maintenance</html>", want: fetch.FailureParse},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fetcher := newTestFetcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.status != 0 {
					w.WriteHeader(test.status)
				}
				writeBody(w, test.body)
			}))
			_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester", NeedAll: true})
			kind, ok := fetch.FailureKindOf(err)
			if !ok || kind != test.want {
				t.Fatalf("kind = %v (classified=%v), want %s（错误 = %v）", kind, ok, test.want, err)
			}
		})
	}
}

func TestImplementsFetchContract(t *testing.T) {
	var _ fetch.Fetcher = New()
	if got := New().Platform(); got != "AtCoder" {
		t.Fatalf("Platform() = %q, want AtCoder", got)
	}
}
