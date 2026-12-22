package api_test

// 管理端用户列表（GET /api/users）的 HTTP 游标分页回归：此前 links.Next 被丢弃，
// 前端永远翻不到第二页。这里验证 next 是保留筛选的完整 URL、第二页不重不漏、
// 满页恰好到末条时 next=null。

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

func TestUsersListPaginationHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "管理端用户列表游标分页")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)
	var seeded []string
	for _, suffix := range []string{"e", "c", "a", "d", "b"} {
		seeded = append(seeded, seedLoginUser(t, dsn, "pgusers_"+suffix, "分页用户"+suffix,
			"STUDENT", "ACTIVE", nil))
	}

	// 1) keyword + role + limit=2：沿 next URL 翻完 5 个用户。
	path := "/api/users?role=STUDENT&keyword=pgusers_&limit=2"
	var got []string
	seen := map[string]bool{}
	pages := 0
	for path != "" && pages < 10 {
		resp, payload := st.do(t, http.MethodGet, path, nil, adminCSRF)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200; body=%s", path, resp.StatusCode, payload)
		}
		body := decodeBodyMap(t, payload)
		items, _ := body["items"].([]any)
		pages++
		if pages == 1 && len(items) != 2 {
			t.Fatalf("first page items = %d, want 2", len(items))
		}
		for _, raw := range items {
			item := raw.(map[string]any)
			id := item["id"].(string)
			if seen[id] {
				t.Fatalf("user %s repeated across pages", id)
			}
			seen[id] = true
			got = append(got, id)
			if item["role"] != "STUDENT" || !strings.HasPrefix(item["username"].(string), "pgusers_") {
				t.Fatalf("filtered page leaked user: %v", item)
			}
		}
		if rawNext, present := body["next"]; present && rawNext != nil {
			next, ok := rawNext.(string)
			if !ok || next == "" {
				t.Fatalf("next = %v, want URL string or null", rawNext)
			}
			parsed, err := url.Parse(next)
			if err != nil || parsed.Path != "/api/users" {
				t.Fatalf("next = %q (%v), want /api/users URL", next, err)
			}
			q := parsed.Query()
			if q.Get("role") != "STUDENT" || q.Get("keyword") != "pgusers_" ||
				q.Get("limit") != "2" || q.Get("cursor") == "" {
				t.Fatalf("next query = %v, want role/keyword/limit/cursor preserved", q)
			}
			path = next
		} else {
			path = ""
		}
	}
	if pages != 3 || len(got) != 5 {
		t.Fatalf("pages=%d ids=%v, want 3 pages and 5 users without gaps/duplicates", pages, got)
	}
	for _, id := range seeded {
		if !seen[id] {
			t.Fatalf("seeded user %s missing from paged results", id)
		}
	}

	// 2) 恰好 limit 条（5 条、limit=5）：末页 next 必须为 null，不多发空页。
	resp, payload := st.do(t, http.MethodGet, "/api/users?role=STUDENT&keyword=pgusers_&limit=5", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET exact page = %d; body=%s", resp.StatusCode, payload)
	}
	exact := decodeBodyMap(t, payload)
	if items, _ := exact["items"].([]any); len(items) != 5 {
		t.Fatalf("exact page items = %d, want 5", len(items))
	}
	if exact["next"] != nil {
		t.Fatalf("exact last page next = %v, want null", exact["next"])
	}
	if rawFirst, _ := exact["first"].(string); !strings.Contains(rawFirst, "keyword=pgusers_") ||
		strings.Contains(rawFirst, "cursor=") {
		t.Fatalf("first = %q, want filters without cursor", rawFirst)
	}
	if exact["prev"] != nil {
		t.Fatalf("prev = %v, want null on first page", exact["prev"])
	}
}
