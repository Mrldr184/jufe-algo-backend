package api_test

// 提交列表（GET /api/submissions）的 HTTP 游标分页回归：next/first/self 必须保留
// user_id/platform/verdict/contest_id/from/to/limit 和 cursor；带全部筛选沿 next
// 原样翻页不重不漏，末页 next=null。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

func TestG04SubmissionsPaginationKeepsFilters(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-04 submissions 筛选分页")
	f := newW4PermFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	from, to := now.Add(-4*time.Hour), now
	insert := func(platform, verdict, contestID string, submittedAt time.Time) string {
		t.Helper()
		id := uuid.NewString()
		f.exec(t, `INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at, contest_id)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, 'cpp', $8, $9)`,
			id, f.users.leader, platform, "ext-"+id, "P-"+id[:8], "题目", verdict, submittedAt, contestID)
		return id
	}
	newest := insert("CODEFORCES", "AC", "c-42", now.Add(-time.Hour))
	middle := insert("CODEFORCES", "AC", "c-42", now.Add(-2*time.Hour))
	oldest := insert("CODEFORCES", "AC", "c-42", now.Add(-3*time.Hour))
	// Non-matching rows must never leak into any page of the filtered scroll.
	_ = insert("ATCODER", "AC", "c-42", now.Add(-90*time.Minute))
	_ = insert("CODEFORCES", "WRONG_ANSWER", "c-42", now.Add(-90*time.Minute))
	_ = insert("CODEFORCES", "AC", "c-other", now.Add(-90*time.Minute))

	query := url.Values{}
	query.Set("platform", "CODEFORCES")
	query.Set("verdict", "AC")
	query.Set("contest_id", "c-42")
	query.Set("from", from.Format(time.RFC3339))
	query.Set("to", to.Format(time.RFC3339))
	query.Set("limit", "1")
	path := "/api/submissions?" + query.Encode()
	var got []string
	seen := map[string]bool{}
	pages := 0
	for path != "" && pages < 10 {
		resp, payload := f.doAs(t, "leader", http.MethodGet, path, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		var page submissionsPage
		if err := json.Unmarshal(payload, &page); err != nil {
			t.Fatalf("decode submissions page: %v (%s)", err, payload)
		}
		pages++
		if len(page.Items) != 1 {
			t.Fatalf("page %d items = %d, want 1; body=%s", pages, len(page.Items), payload)
		}
		item := page.Items[0]
		if item["platform"] != "CODEFORCES" || item["verdict"] != "AC" || item["contest_id"] != "c-42" {
			t.Fatalf("filtered page leaked row: %v", item)
		}
		id := item["id"].(string)
		if seen[id] {
			t.Fatalf("submission %s repeated across pages", id)
		}
		seen[id] = true
		got = append(got, id)
		if !strings.Contains(page.Self, "platform=CODEFORCES") || !strings.Contains(page.Self, "contest_id=c-42") {
			t.Fatalf("self = %q, want all filters echoed", page.Self)
		}
		if !strings.Contains(page.First, "platform=CODEFORCES") || !strings.Contains(page.First, "verdict=AC") ||
			strings.Contains(page.First, "cursor=") {
			t.Fatalf("first = %q, want all filters without cursor", page.First)
		}
		if page.Next != nil {
			parsed, err := url.Parse(*page.Next)
			if err != nil || parsed.Path != "/api/submissions" {
				t.Fatalf("next = %q (%v), want /api/submissions URL", *page.Next, err)
			}
			q := parsed.Query()
			if q.Get("platform") != "CODEFORCES" || q.Get("verdict") != "AC" ||
				q.Get("contest_id") != "c-42" || q.Get("limit") != "1" ||
				q.Get("cursor") == "" || q.Get("from") == "" || q.Get("to") == "" {
				t.Fatalf("next query = %v, want all filters + cursor preserved", q)
			}
			path = *page.Next
		} else {
			path = ""
		}
	}
	if pages != 3 || strings.Join(got, ",") != strings.Join([]string{newest, middle, oldest}, ",") {
		t.Fatalf("pages=%d ids=%v, want 3 pages newest→oldest %v", pages, got, []string{newest, middle, oldest})
	}
}
