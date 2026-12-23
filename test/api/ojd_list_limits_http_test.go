package api_test

// OJD 列表（submissions / contests / contest-calendar / rankings）的 HTTP 分页回归：
// limit 0 / 负数 / 超上限 / 非数字一律 400 INVALID_ARGUMENT，正常边界 1 与上限可用；
// 赛历沿响应 next URL 原样翻页，末页恰好满页时 next=null（limit+1 lookahead）。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

func TestOJDListLimitBoundariesHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJD 列表 limit 边界")
	f := newW4PermFixture(t)
	endpoints := []struct {
		name string
		path string
		max  int
	}{
		{"submissions", "/api/submissions", 100},
		{"contests", "/api/contests", 100},
		{"contest-calendar", "/api/contest-calendar", 200},
		{"rankings", "/api/rankings", 100},
	}
	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			for _, raw := range []string{"0", "-1", strconv.Itoa(ep.max + 1), "abc"} {
				resp, payload := f.doAs(t, "leader", http.MethodGet, ep.path+"?limit="+raw, nil)
				requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
			}
			for _, raw := range []string{"1", strconv.Itoa(ep.max)} {
				resp, payload := f.doAs(t, "leader", http.MethodGet, ep.path+"?limit="+raw, nil)
				requireW4Status(t, resp, payload, http.StatusOK)
			}
		})
	}
}

func TestOJDPaginationHTTPNextURLs(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJD 列表沿 next URL 翻页")
	f := newW4PermFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	ids := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		id := uuid.NewString()
		ids = append(ids, id)
		start := now.Add(-3*time.Hour + time.Duration(i)*10*time.Minute)
		end := start.Add(30 * time.Minute)
		f.exec(t, `INSERT INTO ojdata.contest_calendar
			(id, platform, external_contest_id, title, start_at, end_at)
			VALUES ($1::uuid, 'CODEFORCES', $2, $2, $3, $4)`,
			id, "pagination-cal-"+id[:8], start, end)
	}
	from := now.Add(-4 * time.Hour).Format(time.RFC3339)
	to := now.Add(-time.Hour).Format(time.RFC3339)
	query := url.Values{"from": {from}, "to": {to}, "limit": {"1"}}
	firstResp, firstBody := f.doAs(t, "leader", http.MethodGet, "/api/contest-calendar?"+query.Encode(), nil)
	requireW4Status(t, firstResp, firstBody, http.StatusOK)
	var first struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Self  string  `json:"self"`
		First string  `json:"first"`
		Prev  *string `json:"prev"`
		Next  *string `json:"next"`
		Last  string  `json:"last"`
	}
	if err := json.Unmarshal(firstBody, &first); err != nil {
		t.Fatalf("decode first calendar page: %v (%s)", err, firstBody)
	}
	if len(first.Items) != 1 || first.Next == nil {
		t.Fatalf("first page = %d items next=%v, want 1 + next", len(first.Items), first.Next)
	}
	if first.Prev != nil || first.Last != "" {
		t.Fatalf("forward-only calendar prev/last = %v/%q, want nil/empty string", first.Prev, first.Last)
	}
	nextURL, err := url.Parse(*first.Next)
	if err != nil || nextURL.Path != "/api/contest-calendar" {
		t.Fatalf("next = %q (%v), want /api/contest-calendar URL", *first.Next, err)
	}
	for key, want := range map[string]string{"from": from, "to": to, "limit": "1"} {
		if got := nextURL.Query().Get(key); got != want {
			t.Fatalf("next %s = %q, want %q (%s)", key, got, want, *first.Next)
		}
	}
	if nextURL.Query().Get("cursor") == "" {
		t.Fatalf("next has no cursor: %s", *first.Next)
	}
	secondResp, secondBody := f.doAs(t, "leader", http.MethodGet, *first.Next, nil)
	requireW4Status(t, secondResp, secondBody, http.StatusOK)
	var second struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Next *string `json:"next"`
		Last string  `json:"last"`
	}
	if err := json.Unmarshal(secondBody, &second); err != nil {
		t.Fatalf("decode second calendar page: %v (%s)", err, secondBody)
	}
	if len(second.Items) != 1 {
		t.Fatalf("second page items = %d, want 1 (last page is exactly full at limit=1)", len(second.Items))
	}
	if second.Items[0].ID == first.Items[0].ID {
		t.Fatalf("second page repeated %s (cursor not exclusive)", first.Items[0].ID)
	}
	if second.Next != nil {
		t.Fatalf("full last page next = %q, want null (limit+1 lookahead)", *second.Next)
	}
	if second.Last != "" {
		t.Fatalf("last = %q, want empty string for forward-only calendar (never a fake URL)", second.Last)
	}
}
