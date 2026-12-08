package matrix

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return body
}

func TestParseCodeforcesStandings(t *testing.T) {
	body := fixture(t, "codeforces_standings.json")
	snapshot, err := parseCodeforcesStandings(body, "1")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	wantKeys := []string{"1-A", "1-B", "1-C"}
	if len(snapshot.Problems) != len(wantKeys) {
		t.Fatalf("problems = %d, want %d", len(snapshot.Problems), len(wantKeys))
	}
	for i, want := range wantKeys {
		if snapshot.Problems[i].Key != want {
			t.Errorf("problem[%d].Key = %q, want %q", i, snapshot.Problems[i].Key, want)
		}
	}
	if snapshot.Problems[0].Name != "Theatre Square" {
		t.Errorf("problem[0].Name = %q, want Theatre Square", snapshot.Problems[0].Name)
	}
	if !snapshot.OfficialAvailable {
		t.Errorf("OfficialAvailable = false, want true for a successful standings response")
	}
	if rank := snapshot.OfficialRanks["vepifanov"]; rank != 1 {
		t.Errorf("rank[vepifanov] = %d, want 1", rank)
	}
	if len(snapshot.OfficialRanks) < 60 {
		t.Errorf("rank map = %d entries, want the complete public standings", len(snapshot.OfficialRanks))
	}
}

func TestParseCodeforcesStandingsRejectsBadResponses(t *testing.T) {
	cases := map[string]string{
		"not json":      "{",
		"status failed": `{"status":"FAILED","comment":"Call limit exceeded"}`,
		"no problems":   `{"status":"OK","result":{"problems":[],"rows":[]}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCodeforcesStandings([]byte(body), "1"); err == nil {
				t.Fatalf("expected an error, got nil")
			}
		})
	}
}

func TestCodeforcesTTLLiveVsFinished(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	source := NewCodeforcesSource(WithClock(newFakeClock(now)))
	end := now.Add(2 * time.Hour)
	live := app.MatrixContest{StartAt: now.Add(-time.Hour), EndAt: &end}
	if got := source.TTL(now, live); got != time.Minute {
		t.Errorf("live TTL = %v, want 1m", got)
	}
	if got := source.TTL(now.Add(-2*time.Hour), live); got != 6*time.Hour {
		t.Errorf("before-start TTL = %v, want 6h", got)
	}
	if got := source.TTL(end.Add(11*time.Minute), live); got != 6*time.Hour {
		t.Errorf("after-cooling TTL = %v, want 6h", got)
	}
}

func TestCodeforcesSourceFetchesAnonymousAndCaches(t *testing.T) {
	body := fixture(t, "codeforces_standings.json")
	var hits int32
	var lastQuery string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		atomic.AddInt32(&hits, 1)
		lastQuery = request.URL.RawQuery
		_, _ = writer.Write(body)
	}))
	defer server.Close()

	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	source := NewCodeforcesSource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithClock(clock))
	contest := app.MatrixContest{ExternalContestID: "1",
		StartAt: clock.Now().Add(-time.Hour), EndAt: timePtr(clock.Now().Add(-30 * time.Minute))}
	for i := 0; i < 2; i++ {
		if _, err := source.Fetch(context.Background(), contest); err != nil {
			t.Fatalf("fetch %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("http hits = %d, want 1 (cache miss only)", got)
	}
	if lastQuery != "contestId=1" {
		t.Fatalf("query = %q, want exactly contestId=1 (anonymous standings call)", lastQuery)
	}
	// Finished contests cache for 6h; advancing past it must refetch.
	clock.Advance(6*time.Hour + time.Second)
	if _, err := source.Fetch(context.Background(), contest); err != nil {
		t.Fatalf("fetch after expiry: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("http hits after TTL = %d, want 2", got)
	}
}

func TestCodeforcesSourceFailureIsNotCached(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		writer.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	source := NewCodeforcesSource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()))
	contest := app.MatrixContest{ExternalContestID: "1"}
	for i := 0; i < 2; i++ {
		if _, err := source.Fetch(context.Background(), contest); err == nil {
			t.Fatalf("fetch %d: expected an error", i)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("http hits = %d, want 2 (a failed fetch is never cached)", got)
	}
}

func TestCodeforcesSourceRejectsNonNumericContestID(t *testing.T) {
	source := NewCodeforcesSource()
	if _, err := source.Fetch(context.Background(), app.MatrixContest{ExternalContestID: "gym-1"}); err == nil {
		t.Fatalf("non-numeric contest id must fail before any HTTP request")
	}
}

func timePtr(value time.Time) *time.Time { return &value }
