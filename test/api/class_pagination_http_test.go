package api_test

// 班级目录（GET /api/classes）的 HTTP 游标分页：按名称稳定排序、limit+1 判定末页、
// next 保留 type/status/limit 并带 cursor；沿 next 翻页不重不漏；非法参数 400。

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

func TestClassListPaginationHTTP(t *testing.T) {
	testutil.RequirePostgres(t, "班级列表游标分页")
	st, _ := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	var adminIDs []string
	for _, suffix := range []string{"E", "C", "A", "D", "B"} {
		id, _ := createClass(t, st, adminCSRF, "ADMIN", "PGHTTP-"+suffix+"班")
		adminIDs = append(adminIDs, id)
	}
	// 选课班不参与 type=ADMIN 的翻页断言。
	_, _ = createClass(t, st, adminCSRF, "ELECTIVE", "PGHTTP-选课班")
	archivedID, _ := createClass(t, st, adminCSRF, "ADMIN", "PGHTTP-Z归档班")
	if resp, payload := st.do(t, http.MethodDelete, "/api/classes/"+archivedID, nil, adminCSRF); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("archive class = %d, want 204; body=%s", resp.StatusCode, payload)
	}

	// 1) type=ADMIN + limit=2：沿 next 翻完 5 个在用行政班。
	path := "/api/classes?type=ADMIN&limit=2"
	var got []string
	seen := map[string]bool{}
	pages := 0
	for path != "" && pages < 10 {
		resp, payload := st.do(t, http.MethodGet, path, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d; body=%s", path, resp.StatusCode, payload)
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
				t.Fatalf("class %s repeated across pages", id)
			}
			seen[id] = true
			got = append(got, item["name"].(string))
			if item["status"] != "ACTIVE" {
				t.Fatalf("default list leaked non-ACTIVE class: %v", item)
			}
		}
		if rawNext, present := body["next"]; present && rawNext != nil {
			next, ok := rawNext.(string)
			if !ok || next == "" {
				t.Fatalf("next = %v, want URL string or null", rawNext)
			}
			parsed, err := url.Parse(next)
			if err != nil || parsed.Path != "/api/classes" {
				t.Fatalf("next = %q (%v), want /api/classes URL", next, err)
			}
			q := parsed.Query()
			if q.Get("type") != "ADMIN" || q.Get("limit") != "2" || q.Get("cursor") == "" {
				t.Fatalf("next query = %v, want type/limit/cursor preserved", q)
			}
			path = next
		} else {
			path = ""
		}
	}
	want := []string{"PGHTTP-A班", "PGHTTP-B班", "PGHTTP-C班", "PGHTTP-D班", "PGHTTP-E班"}
	if pages != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pages=%d names=%v, want 3 pages %v", pages, got, want)
	}
	if len(seen) != len(adminIDs) {
		t.Fatalf("paged ids = %d, want %d", len(seen), len(adminIDs))
	}

	// 2) status=ARCHIVED 过滤保留在 next 中，且默认列表不含归档班。
	resp, payload := st.do(t, http.MethodGet, "/api/classes?type=ADMIN&status=ARCHIVED&limit=1", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET archived = %d; body=%s", resp.StatusCode, payload)
	}
	archivedBody := decodeBodyMap(t, payload)
	archivedItems, _ := archivedBody["items"].([]any)
	if len(archivedItems) != 1 || archivedItems[0].(map[string]any)["id"] != archivedID {
		t.Fatalf("archived items = %v, want only %s", archivedItems, archivedID)
	}
	if archivedBody["next"] != nil {
		t.Fatalf("archived last page next = %v, want null", archivedBody["next"])
	}
	if rawFirst, _ := archivedBody["first"].(string); !strings.Contains(rawFirst, "status=ARCHIVED") ||
		!strings.Contains(rawFirst, "type=ADMIN") || strings.Contains(rawFirst, "cursor=") {
		t.Fatalf("archived first = %q, want type/status without cursor", rawFirst)
	}

	// 3) 非法 limit / cursor 返回 400 INVALID_ARGUMENT。
	for _, query := range []string{"?limit=0", "?limit=101", "?cursor=not-base64"} {
		resp, payload := st.do(t, http.MethodGet, "/api/classes"+query, nil, "")
		requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("GET /api/classes%s", query))
	}
}
