package w5_test

// R35 / 附录 J P12：GET /api/culture/articles?favorited=me 的收藏列表。
//
// 受测形状（private.yaml#getCultureArticles + 08 §2.13）：
//   · favorited=me 只回**当前用户**已收藏的**已发布**文章；
//   · 排序键仍是 pinned / published_at（**不是收藏时间**），游标语义不变；
//   · self/first/next 链接必须带着 favorited=me（否则第二页会退化成全量列表）；
//   · 只有 me 合法，其他取值 400 INVALID_ARGUMENT（生成类型不做枚举校验）。

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// favoriteListIDs projects one list page onto its article ids.
func favoriteListIDs(page map[string]any) []string {
	items, _ := page["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		row, _ := item.(map[string]any)
		id, _ := row["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

// sameIDOrder compares two id slices in order.
func sameIDOrder(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// hasID reports whether ids contains one id.
func hasID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// TestCultureFavoriteListR35 covers the favorites list introduced for 附录 J P12.
func TestCultureFavoriteListR35(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "收藏教师", "r35_cul_teacher", nil).String()
	alice := s.seedUser(t, "STUDENT", "收藏甲", "r35_cul_alice", nil).String()
	bob := s.seedUser(t, "STUDENT", "收藏乙", "r35_cul_bob", nil).String()
	carol := s.seedUser(t, "STUDENT", "无收藏", "r35_cul_carol", nil).String()

	// 三篇已发布（staff 直发）；id 与 published_at 都随时间递增。
	_, first := createCultureArticle(t, s, teacher, "NOTE", "收藏一", "# 一")
	_, second := createCultureArticle(t, s, teacher, "NOTE", "收藏二", "# 二")
	_, third := createCultureArticle(t, s, teacher, "NOTE", "收藏三", "# 三")
	id1 := first["id"].(string)
	id2 := second["id"].(string)
	id3 := third["id"].(string)

	favorite := func(user, articleID string) {
		t.Helper()
		requireStatus(t, s.doJSON(t, http.MethodPut,
			"/api/culture/articles/"+articleID+"/favorites", user, nil), http.StatusOK)
	}
	// alice 的收藏时间顺序 = id2, id3, id1（id1 最后收藏）；若按收藏时间排序应得到
	// [id1 id3 id2]，按发布时间排序则是 [id3 id2 id1] —— 两者可区分。
	favorite(alice, id2)
	favorite(alice, id3)
	favorite(alice, id1)
	favorite(bob, id1)

	// 1) 只回本人收藏，且排序仍是 pinned/published_at 倒序。
	alicePage := decodeMap(t, s.get(t, "/api/culture/articles?favorited=me", alice))
	if got := favoriteListIDs(alicePage); !sameIDOrder(got, []string{id3, id2, id1}) {
		t.Fatalf("alice favorites = %v, want [%s %s %s] (published desc, not favorite time: %v)",
			got, id3, id2, id1, alicePage)
	}
	// 他人收藏不出现：bob 只收藏了 id1。
	if got := favoriteListIDs(decodeMap(t, s.get(t, "/api/culture/articles?favorited=me", bob))); !sameIDOrder(got, []string{id1}) {
		t.Fatalf("bob favorites = %v, want [%s] only", got, id1)
	}
	// 没有收藏 → 空列表（不是 404，也不退化成全量）。
	if got := favoriteListIDs(decodeMap(t, s.get(t, "/api/culture/articles?favorited=me", carol))); len(got) != 0 {
		t.Fatalf("carol favorites = %v, want none", got)
	}
	// 同一批用户在无过滤列表里看到全量三篇（说明差异只来自 favorited）。
	if got := favoriteListIDs(decodeMap(t, s.get(t, "/api/culture/articles?limit=100", carol))); !sameIDOrder(got, []string{id3, id2, id1}) {
		t.Fatalf("unfiltered list = %v, want [%s %s %s]", got, id3, id2, id1)
	}

	// 2) 翻页：limit=2 走 next，第二页仍需 favorited=me，且无重复/遗漏。
	collected := make([]string, 0, 3)
	path := "/api/culture/articles?favorited=me&limit=2"
	nextLink := ""
	for page := 0; page < 5; page++ {
		resp := s.get(t, path, alice)
		requireStatus(t, resp, http.StatusOK)
		body := decodeMap(t, resp)
		collected = append(collected, favoriteListIDs(body)...)
		next, _ := body["next"].(string)
		if next == "" {
			break
		}
		nextLink = next
		path = next
	}
	if !sameIDOrder(collected, []string{id3, id2, id1}) {
		t.Fatalf("paged favorites = %v, want [%s %s %s] with no duplicates", collected, id3, id2, id1)
	}
	if !strings.Contains(nextLink, "favorited=me") {
		t.Fatalf("next link = %q, want it to carry favorited=me", nextLink)
	}
	page1 := decodeMap(t, s.get(t, "/api/culture/articles?favorited=me&limit=2", alice))
	for _, linkName := range []string{"self", "first"} {
		link, _ := page1[linkName].(string)
		if !strings.Contains(link, "favorited=me") {
			t.Fatalf("%s link = %q, want it to carry favorited=me", linkName, link)
		}
	}
	if next, _ := page1["next"].(string); next == "" {
		t.Fatal("two-row first page of a three-row favorite set must advertise next")
	}

	// 3) 非 PUBLISHED 不出现（收藏行存在也不返回）：归档后文章从列表消失，但收藏行保留。
	requireStatus(t, s.doJSON(t, http.MethodDelete, "/api/culture/articles/"+id2, teacher, nil),
		http.StatusNoContent)
	afterArchive := favoriteListIDs(decodeMap(t, s.get(t, "/api/culture/articles?favorited=me&limit=100", alice)))
	if hasID(afterArchive, id2) {
		t.Fatalf("favorites list leaked ARCHIVED article %s: %v", id2, afterArchive)
	}
	if !sameIDOrder(afterArchive, []string{id3, id1}) {
		t.Fatalf("favorites after archive = %v, want [%s %s]", afterArchive, id3, id1)
	}
	if rows := s.countRows(t, `SELECT count(*) FROM culture.favorites WHERE article_id = $1 AND user_id = $2`, id2, alice); rows != 1 {
		t.Fatalf("favorite row for archived article = %d, want 1 (archive keeps interactions)", rows)
	}

	// 待审文章即便有收藏行也不会出现（防御历史脏数据/并发归档）。
	_, pending := createCultureArticle(t, s, alice, "NOTE", "待审收藏", "# 待审")
	pendingID := pending["id"].(string)
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO culture.favorites (article_id, user_id) VALUES ($1::uuid, $2::uuid)`,
		pendingID, alice); err != nil {
		t.Fatalf("insert pending favorite: %v", err)
	}
	if ids := favoriteListIDs(decodeMap(t, s.get(t, "/api/culture/articles?favorited=me&limit=100", alice))); hasID(ids, pendingID) {
		t.Fatalf("favorites list leaked PENDING article %s: %v", pendingID, ids)
	}

	// 4) 枚举：只接受 me；其余取值 400 INVALID_ARGUMENT。
	for _, bad := range []string{"you", "ME", "true"} {
		requireProblem(t, s.get(t, "/api/culture/articles?favorited="+bad, alice),
			http.StatusBadRequest, "INVALID_ARGUMENT")
	}
	// 收藏只定义在已发布文章上：与 staff 专属 status 组合是矛盾请求 → 400（不静默忽略）。
	requireProblem(t, s.get(t, "/api/culture/articles?favorited=me&status=PENDING", teacher),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	// 匿名 → 401（收藏是"当前用户"语义）。
	requireProblem(t, s.get(t, "/api/culture/articles?favorited=me", ""),
		http.StatusUnauthorized, "UNAUTHENTICATED")
}
