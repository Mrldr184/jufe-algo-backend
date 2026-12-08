package leetcode

import (
	"encoding/json"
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
)

// fakeBackend serves the three LeetCode endpoints from fixtures and records the
// request paths/attempt counts.
type fakeBackend struct {
	t              *testing.T
	calendar       string
	calendarStatus int
	fixtures       map[string]string
	statuses       map[string]int
	failFirst      map[string]int

	mu       sync.Mutex
	paths    []string
	attempts map[string]int
}

func newFakeBackend(t *testing.T, calendar string) *fakeBackend {
	t.Helper()
	return &fakeBackend{
		t:         t,
		calendar:  calendar,
		fixtures:  make(map[string]string),
		statuses:  make(map[string]int),
		failFirst: make(map[string]int),
		attempts:  make(map[string]int),
	}
}

func (b *fakeBackend) handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		b.mu.Lock()
		b.paths = append(b.paths, request.URL.Path)
		b.mu.Unlock()
		if strings.HasPrefix(request.URL.Path, "/api/user_submission_calendar/") {
			b.serve(writer, b.calendar, b.calendarStatus)
			return
		}
		operation := graphQLOperation(request)
		b.mu.Lock()
		b.attempts[operation]++
		attempt := b.attempts[operation]
		failures := b.failFirst[operation]
		fixture, ok := b.fixtures[operation]
		status := b.statuses[operation]
		b.mu.Unlock()
		if attempt <= failures {
			http.Error(writer, "slow down", http.StatusTooManyRequests)
			return
		}
		if !ok {
			http.NotFound(writer, request)
			return
		}
		b.serve(writer, fixture, status)
	})
}

func (b *fakeBackend) serve(writer http.ResponseWriter, fixture string, status int) {
	if fixture == "" {
		http.Error(writer, "no fixture configured", http.StatusInternalServerError)
		return
	}
	body, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		b.t.Errorf("read fixture %s: %v", fixture, err)
		http.Error(writer, "fixture unavailable", http.StatusInternalServerError)
		return
	}
	if status != 0 {
		writer.WriteHeader(status)
	}
	_, _ = writer.Write(body)
}

func (b *fakeBackend) requestPaths() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.paths...)
}

func (b *fakeBackend) attemptCount(operation string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.attempts[operation]
}

func graphQLOperation(request *http.Request) string {
	var payload struct {
		OperationName string `json:"operationName"`
	}
	_ = json.NewDecoder(request.Body).Decode(&payload)
	return payload.OperationName
}

func newTestFetcher(t *testing.T, backend *fakeBackend, opts ...Option) *Fetcher {
	t.Helper()
	server := httptest.NewServer(backend.handler())
	t.Cleanup(server.Close)
	base := []Option{
		WithBaseURL(server.URL),
		WithHTTPDoer(server.Client()),
		WithRateLimit(0),
		WithRetry(1, 0),
	}
	return New(append(base, opts...)...)
}

func shanghaiMidnight(year int, month time.Month, day int) time.Time {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Date(year, month, day, 0, 0, 0, 0, location)
}

func submissionIDs(batch fetch.Batch) []string {
	ids := make([]string, 0, len(batch.Submissions))
	for _, submission := range batch.Submissions {
		ids = append(ids, submission.ExternalSubmitID)
	}
	return ids
}

func TestFetchNormalPath(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "recent_ok.json"
	fetcher := newTestFetcher(t, backend)

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: " tester "})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if batch.Platform != "LeetCode" || batch.FullHistory {
		t.Fatalf("batch meta = %+v", batch)
	}
	if batch.Aggregate == nil {
		t.Fatal("Aggregate is nil")
	}
	if batch.Aggregate.TotalAC != 512 || batch.Aggregate.TotalSubmits != 1203 || batch.Aggregate.ACSubmits != 698 {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	if batch.Aggregate.RecentLogsSource != "recent_submissions" {
		t.Fatalf("RecentLogsSource = %q, want recent_submissions", batch.Aggregate.RecentLogsSource)
	}
	wantIDs := []string{"9001", "9002", "9003", "9004"}
	if got := submissionIDs(batch); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("submission ids = %v, want %v", got, wantIDs)
	}
	wantKeys := []string{"two-sum", "two-sum", "wrong-answer", "timeout"}
	wantVerdicts := []string{"A_10", "A_11", "A_16", "A_30"}
	wantNames := []string{"两数之和", "Two Sum", "错误答案", "超时"}
	wantLanguages := []string{"Go", "Python3", "TypeScript", "A_99"}
	for index, submission := range batch.Submissions {
		if submission.ProblemKey != wantKeys[index] {
			t.Errorf("submissions[%d].ProblemKey = %q, want %q", index, submission.ProblemKey, wantKeys[index])
		}
		if submission.Verdict != wantVerdicts[index] {
			t.Errorf("submissions[%d].Verdict = %q, want raw %q", index, submission.Verdict, wantVerdicts[index])
		}
		if submission.ProblemName != wantNames[index] {
			t.Errorf("submissions[%d].ProblemName = %q, want %q", index, submission.ProblemName, wantNames[index])
		}
		if submission.Language != wantLanguages[index] {
			t.Errorf("submissions[%d].Language = %q, want %q", index, submission.Language, wantLanguages[index])
		}
	}
	if got, want := batch.Submissions[0].SubmittedAt, time.Unix(1700000100, 0).UTC(); !got.Equal(want) {
		t.Errorf("SubmittedAt = %v, want %v", got, want)
	}
	if len(batch.Solved) != 1 || batch.Solved[0].ProblemKey != "two-sum" {
		t.Fatalf("solved = %+v, want one two-sum entry", batch.Solved)
	}
	if len(batch.Daily) != 2 {
		t.Fatalf("daily = %+v, want Jan 1 and Jan 3 (Jan 2 has zero submits)", batch.Daily)
	}
	if !batch.Daily[0].Date.Equal(shanghaiMidnight(2024, 1, 1)) || batch.Daily[0].Submits != 3 {
		t.Errorf("daily[0] = %+v", batch.Daily[0])
	}
	if !batch.Daily[1].Date.Equal(shanghaiMidnight(2024, 1, 3)) || batch.Daily[1].Submits != 5 {
		t.Errorf("daily[1] = %+v", batch.Daily[1])
	}

	paths := backend.requestPaths()
	wantPaths := []string{"/api/user_submission_calendar/tester/", "/graphql/"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("request paths = %v, want %v", paths, wantPaths)
	}
}

func TestFetchDegradesToRecentAC(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "recent_partial.json"
	backend.fixtures["recentACSubmissions"] = "recent_ac.json"
	fetcher := newTestFetcher(t, backend)

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if batch.Aggregate == nil || batch.Aggregate.RecentLogsSource != "recent_ac" {
		t.Fatalf("aggregate = %+v, want recent_ac source", batch.Aggregate)
	}
	if batch.Aggregate.TotalAC != 20 || batch.Aggregate.TotalSubmits != 40 || batch.Aggregate.ACSubmits != 25 {
		t.Fatalf("degraded aggregate = %+v", batch.Aggregate)
	}
	if want := []string{"8002", "8001"}; !reflect.DeepEqual(submissionIDs(batch), want) {
		t.Fatalf("submission ids = %v, want %v", submissionIDs(batch), want)
	}
	for index, submission := range batch.Submissions {
		if submission.Verdict != "AC" {
			t.Errorf("degraded row %d verdict = %q, want AC", index, submission.Verdict)
		}
	}
	if batch.Submissions[0].Language != "C++" || batch.Submissions[1].Language != "Python3" {
		t.Errorf("degraded languages = %q,%q", batch.Submissions[0].Language, batch.Submissions[1].Language)
	}
	if len(batch.Solved) != 2 {
		t.Fatalf("solved = %+v, want 2", batch.Solved)
	}
	paths := backend.requestPaths()
	wantPaths := []string{"/api/user_submission_calendar/tester/", "/graphql/", "/graphql/noj-go/"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("request paths = %v, want %v", paths, wantPaths)
	}
}

func TestFetchFallsBackToProfileOnly(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["userPublicProfile"] = "profile_only.json"
	backend.fixtures["recentACSubmissions"] = "recent_ac.json"
	backend.statuses["leetcodeAggregate"] = http.StatusBadRequest
	fetcher := newTestFetcher(t, backend)

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if batch.Aggregate == nil || batch.Aggregate.TotalAC != 30 || batch.Aggregate.RecentLogsSource != "recent_ac" {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	paths := backend.requestPaths()
	wantPaths := []string{
		"/api/user_submission_calendar/tester/",
		"/graphql/",
		"/graphql/",
		"/graphql/noj-go/",
	}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("request paths = %v, want %v", paths, wantPaths)
	}
}

func TestFetchRejectsMissingProfile(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "not_found.json"
	backend.fixtures["userPublicProfile"] = "not_found.json"
	fetcher := newTestFetcher(t, backend)

	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "missing"})
	if err == nil || !strings.Contains(err.Error(), "GraphQL error") {
		t.Fatalf("error = %v, want GraphQL profile error", err)
	}
	if got := backend.attemptCount("recentACSubmissions"); got != 0 {
		t.Fatalf("recentAC attempts = %d, want 0", got)
	}
}

func TestFetchRetriesRateLimit(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "recent_ok.json"
	backend.failFirst["leetcodeAggregate"] = 2
	fetcher := newTestFetcher(t, backend, WithRetry(3, 0))

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if len(batch.Submissions) != 4 {
		t.Fatalf("submissions = %d, want 4", len(batch.Submissions))
	}
	if got := backend.attemptCount("leetcodeAggregate"); got != 3 {
		t.Fatalf("aggregate attempts = %d, want 3", got)
	}
}

func TestFetchEmptyRecentWindowIsNotPadded(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "empty_recent.json"
	fetcher := newTestFetcher(t, backend)

	batch, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "new-user"})
	if err != nil {
		t.Fatalf("Fetch returned error: %v", err)
	}
	if len(batch.Submissions) != 0 || len(batch.Solved) != 0 {
		t.Fatalf("empty window produced rows: %+v", batch)
	}
	if batch.Aggregate == nil || batch.Aggregate.RecentLogsSource != "recent_submissions" {
		t.Fatalf("aggregate = %+v", batch.Aggregate)
	}
	if got := backend.attemptCount("recentACSubmissions"); got != 0 {
		t.Fatalf("empty window triggered the AC fallback (%d requests)", got)
	}
}

func TestFetchRejectsUnusableRecentRows(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "invalid_recent.json"
	fetcher := newTestFetcher(t, backend)

	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err == nil || !strings.Contains(err.Error(), "no usable row") {
		t.Fatalf("error = %v, want no-usable-row error", err)
	}
}

func TestFetchIsIdempotentAndIgnoresCheckpoint(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "recent_ok.json"
	fetcher := newTestFetcher(t, backend)

	first, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err != nil {
		t.Fatalf("first Fetch returned error: %v", err)
	}
	second, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester", NeedAll: true, SinceSubmitID: "42"})
	if err != nil {
		t.Fatalf("second Fetch returned error: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("checkpoint/NeedAll changed the batch: first=%+v second=%+v", first, second)
	}
}

func TestFetchRejectsInvalidUsernameWithoutRequest(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	fetcher := newTestFetcher(t, backend)
	cases := []struct {
		name     string
		username string
		wantErr  string
	}{
		{name: "empty", username: " ", wantErr: "username is empty"},
		{name: "international site", username: "https://leetcode.com/u/tester/", wantErr: "only the China site"},
		{name: "path injection", username: "tester/problems", wantErr: "invalid username"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: test.username})
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
		})
	}
	if paths := backend.requestPaths(); len(paths) != 0 {
		t.Fatalf("invalid usernames sent requests: %v", paths)
	}
}

func TestFetchSurfacesCalendarError(t *testing.T) {
	backend := newFakeBackend(t, "calendar.json")
	backend.fixtures["leetcodeAggregate"] = "recent_ok.json"
	backend.calendarStatus = http.StatusInternalServerError
	fetcher := newTestFetcher(t, backend)

	_, err := fetcher.Fetch(t.Context(), fetch.Request{Username: "tester"})
	if err == nil || !strings.Contains(err.Error(), "http 500") {
		t.Fatalf("error = %v, want http 500", err)
	}
	if got := backend.attemptCount("leetcodeAggregate"); got != 0 {
		t.Fatalf("GraphQL was called after a calendar failure (%d)", got)
	}
}

func TestImplementsFetchContract(t *testing.T) {
	var _ fetch.Fetcher = New()
	if got := New().Platform(); got != "LeetCode" {
		t.Fatalf("Platform() = %q, want LeetCode", got)
	}
}
