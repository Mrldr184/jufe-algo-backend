package api_test

// G-23（P2，矩阵 E62）：GET /api/teams 的分页/搜索/状态过滤/空页/非法参数边界。
//
// 规范来源：private.yaml#getTeams（limit 1..100、cursor、keyword、status）与
// components/page.yaml（next=null 表示末页）。真实二进制 + 真 PG + 真会话。

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

// w7TeamPage is the TeamsPage envelope (only the asserted fields).
type w7TeamPage struct {
	Items []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"items"`
	Self string  `json:"self"`
	Next *string `json:"next"`
}

func (f *w4PermFixture) w7Teams(t *testing.T, key, query string) w7TeamPage {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/teams"+query, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page w7TeamPage
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode teams page: %v (%s)", err, payload)
	}
	if page.Items == nil {
		t.Fatalf("items must be [] (not null); body=%s", payload)
	}
	return page
}

// TestW7TeamListPaginationG23 covers the list API boundaries.
func TestW7TeamListPaginationG23(t *testing.T) {
	f := newW4PermFixture(t)

	// 5 个可搜索的同前缀团队（fixture 已有一个 W4 Alpha，不应被 keyword 命中）。
	const prefix = "W7P-分页队"
	names := []string{prefix + "1", prefix + "2", prefix + "3", prefix + "4", prefix + "5"}
	// 08 §2.12：一人只能加入一个团队，因此 5 个团队必须由 5 个不同账号创建。
	creators := []string{"teamCreator", "member", "other", "applicant", "admin"}
	teamIDs := make([]string, 0, len(names))
	for i, name := range names {
		teamIDs = append(teamIDs, f.createTeam(t, creators[i], name))
	}

	t.Run("keyword matches only the prefix and is case-insensitive", func(t *testing.T) {
		page := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape(prefix))
		if len(page.Items) != 5 {
			t.Fatalf("keyword page = %d items, want 5: %+v", len(page.Items), page.Items)
		}
		for _, item := range page.Items {
			if !strings.HasPrefix(item.Name, prefix) || item.Status != "ACTIVE" {
				t.Fatalf("keyword page item = %+v, want ACTIVE %q*", item, prefix)
			}
		}
		// 关键词大小写不敏感（SQL ILIKE）；中文前缀没有大小写，用「W7P」的 ASCII 部分验证。
		lower := f.w7Teams(t, "teamCreator", "?keyword=w7p")
		if len(lower.Items) != 5 {
			t.Fatalf("lowercase keyword page = %d items, want 5", len(lower.Items))
		}
		single := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape("W7P-分页队3"))
		if len(single.Items) != 1 || single.Items[0].ID != teamIDs[2] {
			t.Fatalf("exact keyword page = %+v, want only %s", single.Items, teamIDs[2])
		}
	})

	t.Run("keyset pagination returns disjoint pages and ends with null next", func(t *testing.T) {
		page := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape(prefix)+"&limit=2")
		if len(page.Items) != 2 || page.Next == nil {
			t.Fatalf("limit=2 page = %d items next=%v, want 2 + next", len(page.Items), page.Next)
		}
		seen := map[string]bool{}
		for _, item := range page.Items {
			seen[item.ID] = true
		}
		total := len(page.Items)
		for page.Next != nil {
			resp, payload := f.st.do(t, http.MethodGet, *page.Next, nil, "")
			requireW4Status(t, resp, payload, http.StatusOK)
			var nextPage w7TeamPage
			if err := json.Unmarshal(payload, &nextPage); err != nil {
				t.Fatalf("decode next page: %v (%s)", err, payload)
			}
			for _, item := range nextPage.Items {
				if seen[item.ID] {
					t.Fatalf("keyset page repeated team %s", item.ID)
				}
				seen[item.ID] = true
			}
			total += len(nextPage.Items)
			page = nextPage
		}
		if total != 5 || len(seen) != 5 {
			t.Fatalf("keyset walk = %d items / %d unique, want 5/5", total, len(seen))
		}
		if page.Self == "" {
			t.Fatalf("last page must still expose self")
		}
	})

	t.Run("empty page is an empty array", func(t *testing.T) {
		page := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape("W7P-不存在的队名"))
		if len(page.Items) != 0 || page.Next != nil {
			t.Fatalf("empty page = %+v, want items=[] next=null", page)
		}
	})

	t.Run("status filter excludes disbanded from the default list", func(t *testing.T) {
		resp, payload := f.doAs(t, "admin", http.MethodPost,
			"/api/teams/"+teamIDs[1]+"/disband", map[string]any{"confirm_name": names[1]})
		requireW4Status(t, resp, payload, http.StatusOK)
		active := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape(prefix))
		if len(active.Items) != 4 {
			t.Fatalf("default ACTIVE list = %d items, want 4 (disbanded excluded): %+v", len(active.Items), active.Items)
		}
		for _, item := range active.Items {
			if item.ID == teamIDs[1] {
				t.Fatalf("default list still contains the disbanded team %s", teamIDs[1])
			}
		}
		disbanded := f.w7Teams(t, "teamCreator", "?keyword="+url.QueryEscape(prefix)+"&status=DISBANDED")
		if len(disbanded.Items) != 1 || disbanded.Items[0].ID != teamIDs[1] || disbanded.Items[0].Status != "DISBANDED" {
			t.Fatalf("status=DISBANDED page = %+v, want only %s", disbanded.Items, teamIDs[1])
		}
	})

	t.Run("invalid parameters are 400 INVALID_ARGUMENT", func(t *testing.T) {
		for _, query := range []string{"?limit=0", "?limit=101", "?cursor=not-base64", "?status=LOWER"} {
			resp, payload := f.doAs(t, "teamCreator", http.MethodGet, "/api/teams"+query, nil)
			requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
		}
		// 边界：limit=100 合法。
		if page := f.w7Teams(t, "teamCreator", "?limit=100&keyword="+prefix); len(page.Items) != 4 {
			t.Fatalf("limit=100 page = %d items, want 4", len(page.Items))
		}
	})

	t.Run("permissions", func(t *testing.T) {
		resp, payload := f.doAs(t, "teacher", http.MethodGet, "/api/teams?limit=100", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		anonJar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatalf("cookie jar: %v", err)
		}
		previous := f.st.client.Jar
		f.st.client.Jar = anonJar
		defer func() { f.st.client.Jar = previous }()
		resp, payload = f.st.do(t, http.MethodGet, "/api/teams", nil, "anonymous-request")
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	})
}
