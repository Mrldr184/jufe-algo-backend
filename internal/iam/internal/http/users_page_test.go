package http

// L4: 用户列表页必须把计算出的 next 链接放进响应（此前 links.Next 被丢弃，
// 前端下一页点不动）；next 是保留筛选的完整 URL。

import (
	"net/url"
	"testing"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

type pageTestClock struct{ now time.Time }

func (c pageTestClock) Now() time.Time                  { return c.now }
func (c pageTestClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func TestUsersPageExposesNextLink(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	h := &PrivateHandler{clock: pageTestClock{now: now}}
	items := []privateapi.User{{Username: "s1", Name: "张三"}}
	next := &app.ListCursor{CreatedAt: now.Add(-time.Minute), ID: "01920000-0000-7000-8000-000000000012"}
	params := privateapi.GetUsersParams{Cursor: strPtrIam("current-cursor")}
	filter := app.ListFilter{Role: "STUDENT", Status: "ACTIVE", Keyword: "张"}
	page := h.usersPage(params, 20, filter, items, next)
	if page.Next == nil {
		t.Fatal("next = nil, want a continuation URL")
	}
	parsed, err := url.Parse(*page.Next)
	if err != nil {
		t.Fatalf("next %q is not a URL: %v", *page.Next, err)
	}
	if parsed.Path != "/api/users" {
		t.Fatalf("next path = %q, want /api/users", parsed.Path)
	}
	query := parsed.Query()
	for key, want := range map[string]string{
		"role": "STUDENT", "status": "ACTIVE", "keyword": "张", "limit": "20",
	} {
		if got := query.Get(key); got != want {
			t.Errorf("next %s = %q, want %q", key, got, want)
		}
	}
	if query.Get("cursor") == "" {
		t.Fatalf("next has no cursor: %s", *page.Next)
	}
	if page.First == "" || page.Self == "" {
		t.Fatalf("page links incomplete: %+v", page)
	}
	// Forward-only keyset: last is unknown and stays the empty string (never first/self).
	if page.Last != "" {
		t.Fatalf("last = %q, want empty string for a forward-only keyset page", page.Last)
	}
	if page.Prev != nil {
		t.Fatalf("prev = %q, want nil on the first page", *page.Prev)
	}

	last := h.usersPage(params, 20, filter, items, nil)
	if last.Next != nil {
		t.Fatalf("next = %q, want nil when the use case reports no continuation", *last.Next)
	}
}

func strPtrIam(value string) *string { return &value }

func TestListFilterRejectsOutOfRangeLimit(t *testing.T) {
	h := &PrivateHandler{clock: pageTestClock{now: time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)}}
	for _, raw := range []int{0, -1, 101} {
		limit := raw
		_, _, err := h.listFilter(privateapi.GetUsersParams{Limit: &limit})
		payload := problem.FromError(err)
		if payload.Status != 400 || payload.Code != problem.InvalidArgument ||
			payload.Detail != "每页数量需在 1 到 100 之间。" {
			t.Fatalf("limit=%d error = %d/%s/%q, want 400/INVALID_ARGUMENT with default detail",
				raw, payload.Status, payload.Code, payload.Detail)
		}
	}
}
