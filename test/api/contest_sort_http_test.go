package api_test

// HTTP-level (real binary + real PostgreSQL) C0 order + scroll checks: a limit=1
// walk must see every contest/calendar row once in C0 order; next links keep all
// filters; an old-format cursor is 400 INVALID_ARGUMENT, not silently reinterpreted.
// Needs JUFE_TEST_POSTGRES_DSN (the PR tier skips L3).

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/test/testutil"
)

// followContestSortPages follows next links from a contests/calendar path and
// returns the ordered key field plus every next link it followed.
func followContestSortPages(t *testing.T, st *stack, path, key string) ([]string, []*url.URL) {
	t.Helper()
	var keys []string
	var links []*url.URL
	for i := 0; i < 20; i++ {
		resp, payload := st.do(t, http.MethodGet, path, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d; body=%s", path, resp.StatusCode, payload)
		}
		body := decodeBodyMap(t, payload)
		items, _ := body["items"].([]any)
		if i > 0 && len(items) == 0 {
			t.Fatalf("next link led to an empty trailing page after %d pages: a full last page must already return next=null", i)
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("item is not an object: %v", raw)
			}
			keys = append(keys, item[key].(string))
		}
		next, _ := body["next"].(string)
		if next == "" {
			return keys, links
		}
		parsed, err := url.Parse(next)
		if err != nil {
			t.Fatalf("parse next link %q: %v", next, err)
		}
		links = append(links, parsed)
		path = next
	}
	t.Fatalf("next-link walk did not terminate: %v", keys)
	return nil, nil
}

func requireContestSortLinkFilters(t *testing.T, links []*url.URL, want map[string]string) {
	t.Helper()
	if len(links) == 0 {
		t.Fatal("expected at least one next link")
	}
	for _, link := range links {
		q := link.Query()
		for key, value := range want {
			if got := q.Get(key); got != value {
				t.Fatalf("next link %q kept %s=%q, want %q", link.String(), key, got, value)
			}
		}
		if q.Get("cursor") == "" {
			t.Fatalf("next link %q has no cursor", link.String())
		}
	}
}

func TestContestSortAndCursorHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "比赛列表 C0 排序与快照游标 HTTP")
	st, dsn := startServer(t)
	st.unlockAdmin(t)
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	now := time.Now().UTC()

	type contestSeed struct {
		name    string
		startAt time.Time
		endAt   *time.Time
	}
	endAt := func(t time.Time) *time.Time { return &t }
	contests := []contestSeed{
		{"run", now.Add(-1 * time.Hour), endAt(now.Add(time.Hour))},
		{"upcoming-early", now.Add(time.Hour), endAt(now.Add(2 * time.Hour))},
		{"upcoming-late", now.Add(3 * time.Hour), endAt(now.Add(4 * time.Hour))},
		{"finished-new", now.Add(-3 * time.Hour), endAt(now.Add(-2 * time.Hour))},
		{"finished-old", now.Add(-10 * time.Hour), endAt(now.Add(-9 * time.Hour))},
	}
	for _, seed := range contests {
		if _, err := conn.Exec(ctx, `INSERT INTO ojdata.contests
			(id, platform, external_contest_id, name, url, start_at, end_at)
			VALUES ($1::uuid, 'CODEFORCES', $2, $2, '', $3, $4)`,
			uuid.NewString(), seed.name, seed.startAt, seed.endAt); err != nil {
			t.Fatalf("seed contest %s: %v", seed.name, err)
		}
	}
	got, _ := followContestSortPages(t, st, "/api/contests?limit=1", "name")
	want := []string{"run", "upcoming-early", "upcoming-late", "finished-new", "finished-old"}
	if !slices.Equal(got, want) {
		t.Fatalf("contests limit=1 walk = %v, want C0 %v", got, want)
	}

	filtered, links := followContestSortPages(t, st,
		"/api/contests?limit=1&platform=CODEFORCES&phase=UPCOMING", "name")
	if wantFiltered := []string{"upcoming-early", "upcoming-late"}; !slices.Equal(filtered, wantFiltered) {
		t.Fatalf("contests phase/platform filter walk = %v, want %v", filtered, wantFiltered)
	}
	requireContestSortLinkFilters(t, links, map[string]string{
		"limit": "1", "platform": "CODEFORCES", "phase": "UPCOMING",
	})
	for _, link := range links {
		if link.Query().Get("user_id") == "" {
			t.Fatalf("contests next link lost user_id: %s", link.String())
		}
	}

	type calendarSeed struct {
		platform, ext string
		startAt       time.Time
		endAt         time.Time
	}
	calendars := []calendarSeed{
		{"CODEFORCES", "cal-run", now.Add(-1 * time.Hour), now.Add(time.Hour)},
		{"CODEFORCES", "cal-up-early", now.Add(time.Hour), now.Add(2 * time.Hour)},
		{"CODEFORCES", "cal-up-late", now.Add(3 * time.Hour), now.Add(4 * time.Hour)},
		{"CODEFORCES", "cal-fin-new", now.Add(-3 * time.Hour), now.Add(-2 * time.Hour)},
		{"ATCODER", "cal-fin-old", now.Add(-10 * time.Hour), now.Add(-9 * time.Hour)},
	}
	for _, seed := range calendars {
		if _, err := conn.Exec(ctx, `INSERT INTO ojdata.contest_calendar
			(id, platform, external_contest_id, title, start_at, end_at)
			VALUES ($1::uuid, $2, $3, $3, $4, $5)`,
			uuid.NewString(), seed.platform, seed.ext, seed.startAt, seed.endAt); err != nil {
			t.Fatalf("seed calendar %s: %v", seed.ext, err)
		}
	}
	from := now.Add(-24 * time.Hour).Format(time.RFC3339)
	to := now.Add(24 * time.Hour).Format(time.RFC3339)
	base := url.Values{"from": {from}, "to": {to}, "limit": {"1"}}
	got, _ = followContestSortPages(t, st, "/api/contest-calendar?"+base.Encode(), "external_contest_id")
	want = []string{"cal-run", "cal-up-early", "cal-up-late", "cal-fin-new", "cal-fin-old"}
	if !slices.Equal(got, want) {
		t.Fatalf("calendar limit=1 walk = %v, want C0 %v", got, want)
	}

	base.Set("platform", "CODEFORCES")
	base.Set("phase", "UPCOMING")
	filtered, links = followContestSortPages(t, st, "/api/contest-calendar?"+base.Encode(), "external_contest_id")
	if wantFiltered := []string{"cal-up-early", "cal-up-late"}; !slices.Equal(filtered, wantFiltered) {
		t.Fatalf("calendar phase/platform filter walk = %v, want %v", filtered, wantFiltered)
	}
	base.Set("limit", "1")
	requireContestSortLinkFilters(t, links, map[string]string{
		"limit": "1", "platform": "CODEFORCES", "phase": "UPCOMING", "from": from, "to": to,
	})

	// Legacy v1 cursors (start|id / start|platform|external) are no longer valid.
	legacyContest, err := httpkit.EncodeCursor(now.Format(time.RFC3339Nano)+"|"+uuid.NewString(), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode legacy contest cursor: %v", err)
	}
	resp, payload := st.do(t, http.MethodGet, "/api/contests?limit=1&cursor="+url.QueryEscape(legacyContest), nil, "")
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "legacy contest cursor")

	legacyCalendar, err := httpkit.EncodeCursor(now.Format(time.RFC3339Nano)+"|CODEFORCES|cal-run", now.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode legacy calendar cursor: %v", err)
	}
	calURL := "/api/contest-calendar?limit=1&from=" + url.QueryEscape(from) + "&to=" + url.QueryEscape(to) +
		"&cursor=" + url.QueryEscape(legacyCalendar)
	resp, payload = st.do(t, http.MethodGet, calURL, nil, "")
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "legacy calendar cursor")
}
