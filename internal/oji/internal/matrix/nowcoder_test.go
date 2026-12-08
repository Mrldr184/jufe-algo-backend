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

func TestParseNowCoderProblems(t *testing.T) {
	body := fixture(t, "nowcoder_contest_ok.html")
	problems, err := parseNowCoderContest(body, "900001")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(problems) != 3 {
		t.Fatalf("problems = %d, want 3 (duplicates and other contests filtered)", len(problems))
	}
	wantKeys := []string{"A", "B", "C"}
	for i, want := range wantKeys {
		if problems[i].Key != want {
			t.Errorf("problem[%d].Key = %q, want %q", i, problems[i].Key, want)
		}
	}
	if problems[0].Name != "A题 求和" {
		t.Errorf("problem[0].Name = %q, want A题 求和", problems[0].Name)
	}
}

func TestParseNowCoderContestRejectsBadPages(t *testing.T) {
	t.Run("permission page", func(t *testing.T) {
		if _, err := parseNowCoderContest(fixture(t, "nowcoder_permission.html"), "900001"); err == nil {
			t.Fatalf("a permission page must fail the fetch")
		}
	})
	t.Run("missing contest window", func(t *testing.T) {
		page := `<html><body><a href="/acm/contest/900001/A">A</a></body></html>`
		if _, err := parseNowCoderContest([]byte(page), "900001"); err == nil {
			t.Fatalf("a page without the embedded contest window must fail")
		}
	})
	t.Run("real ended page without problem links", func(t *testing.T) {
		if _, err := parseNowCoderContest(fixture(t, "nowcoder_contest.html"), "1"); err == nil {
			t.Fatalf("a page without problem links must fail (degrade to site columns)")
		}
	})
}

func TestNowCoderSourceCachesAndNeverProvidesRanks(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		atomic.AddInt32(&hits, 1)
		if request.URL.Path != "/acm/contest/900001" {
			t.Errorf("path = %q, want /acm/contest/900001", request.URL.Path)
		}
		_, _ = writer.Write(fixture(t, "nowcoder_contest_ok.html"))
	}))
	defer server.Close()
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	source := NewNowCoderSource(WithBaseURL(server.URL), WithHTTPDoer(server.Client()), WithClock(clock))
	contest := app.MatrixContest{Platform: app.PlatformNowCoder, ExternalContestID: "900001"}
	snapshot, err := source.Fetch(context.Background(), contest)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if snapshot.OfficialAvailable || len(snapshot.OfficialRanks) != 0 {
		t.Fatalf("NowCoder must never report official ranks: %+v", snapshot)
	}
	if _, err := source.Fetch(context.Background(), contest); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("http hits = %d, want 1", got)
	}
}
