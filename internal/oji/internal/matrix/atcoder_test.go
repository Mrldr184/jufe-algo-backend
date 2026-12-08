package matrix

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
)

func TestParseAtCoderTasksUsesOfficialOrderAndTitles(t *testing.T) {
	body := fixture(t, "atcoder_tasks.html")
	problems, err := parseAtCoderTasks(body, "abc380")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	wantKeys := []string{"abc380_a", "abc380_b", "abc380_c", "abc380_d", "abc380_e", "abc380_f", "abc380_g"}
	if len(problems) != len(wantKeys) {
		t.Fatalf("problems = %d, want %d", len(problems), len(wantKeys))
	}
	for i, want := range wantKeys {
		if problems[i].Key != want {
			t.Errorf("problem[%d].Key = %q, want %q", i, problems[i].Key, want)
		}
	}
	if problems[0].Name != "123233" {
		t.Errorf("problem[0].Name = %q, want the task title 123233", problems[0].Name)
	}
	if problems[1].Name != "Hurdle Parsing" {
		t.Errorf("problem[1].Name = %q, want Hurdle Parsing", problems[1].Name)
	}
}

func TestParseAtCoderTasksFailsOnUnexpectedPage(t *testing.T) {
	if _, err := parseAtCoderTasks([]byte("<html><body>login</body></html>"), "abc380"); err == nil {
		t.Fatalf("a page with no task links must fail instead of looking like an empty contest")
	}
}

func TestAtCoderTaskSourceCachesSixHours(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		atomic.AddInt32(&hits, 1)
		if request.URL.Path != "/contests/abc380/tasks" {
			t.Errorf("path = %q, want /contests/abc380/tasks", request.URL.Path)
		}
		_, _ = writer.Write(fixture(t, "atcoder_tasks.html"))
	}))
	defer server.Close()
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	source := NewAtCoderTaskSource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithClock(clock))
	contest := app.MatrixContest{Platform: app.PlatformAtCoder, ExternalContestID: "abc380"}
	for i := 0; i < 2; i++ {
		if _, err := source.Fetch(context.Background(), contest); err != nil {
			t.Fatalf("fetch %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("http hits = %d, want 1", got)
	}
	clock.Advance(6*time.Hour + time.Second)
	if _, err := source.Fetch(context.Background(), contest); err != nil {
		t.Fatalf("fetch after expiry: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("http hits after 6h = %d, want 2", got)
	}
}

func TestAtCoderHistoryMatchesContest(t *testing.T) {
	cases := []struct {
		contestID string
		item      atCoderHistoryItem
		want      bool
	}{
		{"abc380", atCoderHistoryItem{ContestScreenName: "abc380.contest.atcoder.jp"}, true},
		{"abc380", atCoderHistoryItem{ContestScreenName: "abc380.parallel.contest.atcoder.jp"}, true},
		{"abc380", atCoderHistoryItem{ContestScreenName: "abc3800.contest.atcoder.jp"}, false},
		{"", atCoderHistoryItem{ContestScreenName: "abc380.contest.atcoder.jp"}, false},
	}
	for _, tc := range cases {
		if got := atCoderHistoryMatches(tc.contestID, tc.item); got != tc.want {
			t.Errorf("match(%q, %q) = %v, want %v", tc.contestID, tc.item.ContestScreenName, got, tc.want)
		}
	}
}

func TestAtCoderHistorySourceCachesAcrossContests(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		atomic.AddInt32(&hits, 1)
		if request.URL.Path != "/users/tourist/history/json" {
			t.Errorf("path = %q, want /users/tourist/history/json", request.URL.Path)
		}
		_, _ = writer.Write(fixture(t, "atcoder_history.json"))
	}))
	defer server.Close()
	source := NewAtCoderHistorySource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()))
	rank, found, err := source.FetchRank(context.Background(),
		app.MatrixContest{ExternalContestID: "abc380"}, "tourist")
	if err != nil || !found || rank != 9948 {
		t.Fatalf("FetchRank(abc380) = %d/%v/%v, want 9948/true/nil", rank, found, err)
	}
	// A second contest reuses the cached history (no extra HTTP request).
	rank, found, err = source.FetchRank(context.Background(),
		app.MatrixContest{ExternalContestID: "abc999"}, "tourist")
	if err != nil || found || rank != 0 {
		t.Fatalf("FetchRank(abc999) = %d/%v/%v, want 0/false/nil", rank, found, err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("http hits = %d, want 1 (history cache is cross-contest)", got)
	}
}

func TestAtCoderHistorySourceFailureIsNotCached(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		writer.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	source := NewAtCoderHistorySource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()))
	for i := 0; i < 2; i++ {
		if _, _, err := source.FetchRank(context.Background(),
			app.MatrixContest{ExternalContestID: "abc380"}, "tourist"); err == nil {
			t.Fatalf("call %d: expected an error", i)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("http hits = %d, want 2 (a failed history is never cached)", got)
	}
}
