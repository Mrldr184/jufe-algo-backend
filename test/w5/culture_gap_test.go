package w5_test

// CUL 补测（W7-02，矩阵 G-08/G-09/G-22/G-37）：荣誉墙 PATCH/DELETE 与审计、
// 荣誉墙/图片资产列表、公开文章排序、PATCH 清空语义。
// 全部从 08 §2.13/§3、07 §3.8 与 private.yaml 推导；不复用实现者自测结论。

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// createCultureHonor posts one honor and returns the decoded detail.
func createCultureHonor(t *testing.T, s *w5Stack, userID string, payload map[string]any) (httpResponse, map[string]any) {
	t.Helper()
	resp := s.doJSON(t, http.MethodPost, "/api/culture/honors", userID, payload)
	requireStatus(t, resp, http.StatusCreated)
	return resp, decodeMap(t, resp)
}

// patchCultureHonor is PATCH /api/culture/honors/{id}.
func patchCultureHonor(t *testing.T, s *w5Stack, userID, honorID string, payload map[string]any) httpResponse {
	t.Helper()
	return s.doJSON(t, http.MethodPatch, "/api/culture/honors/"+honorID, userID, payload)
}

// deleteCultureHonor is DELETE /api/culture/honors/{id}.
func deleteCultureHonor(t *testing.T, s *w5Stack, userID, honorID string) httpResponse {
	t.Helper()
	return s.doJSON(t, http.MethodDelete, "/api/culture/honors/"+honorID, userID, nil)
}

// TestCultureHonorPatchG08 covers private.yaml#patchCultureHonor + 08 §2.13-6/9:
// honor_write 允许教师/管理员，助教与学生 403；空对象 400；不存在 404；
// member_user_ids 出现即整体替换（空数组清空）；逻辑引用非法/非 HONOR 文章 422；
// 引用文章归档后 article_id 由应用置 NULL 且条目保留；写操作落审计。
func TestCultureHonorPatchG08(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "荣誉管理员", "w7t2_honor_admin", nil).String()
	teacher := s.seedUser(t, "TEACHER", "荣誉教师", "w7t2_honor_teacher", nil).String()
	assistant := s.seedUser(t, "ASSISTANT", "荣誉助教", "w7t2_honor_assistant", nil).String()
	student := s.seedUser(t, "STUDENT", "荣誉学生", "w7t2_honor_student", nil).String()
	memberA := s.seedUser(t, "STUDENT", "获奖甲", "w7t2_honor_member_a", nil).String()
	memberB := s.seedUser(t, "STUDENT", "获奖乙", "w7t2_honor_member_b", nil).String()

	createResp, honor := createCultureHonor(t, s, teacher, map[string]any{
		"contest_name": "ICPC 省赛", "award_level": "金奖",
		"member_user_ids": []string{memberA}, "awarded_on": "2026-05-01",
		"link": "https://example.com/icpc",
	})
	honorID := honor["id"].(string)
	if location := createResp.Header.Get("Location"); location != "/api/culture/honors/"+honorID {
		t.Fatalf("Location = %q, want /api/culture/honors/%s", location, honorID)
	}
	if honor["contest_name"] != "ICPC 省赛" || honor["award_level"] != "金奖" || honor["link"] != "https://example.com/icpc" {
		t.Fatalf("created honor = %v", honor)
	}
	if got := s.countOperationLogs(t, "culture.honor.create", honorID); got != 1 {
		t.Fatalf("culture.honor.create audit rows = %d, want 1", got)
	}

	// 教师 PATCH：字段更新落库，并写 culture.honor.update 审计。
	updated := patchCultureHonor(t, s, teacher, honorID, map[string]any{
		"contest_name": "ICPC 区域赛", "award_level": "银奖", "awarded_on": "2026-06-02",
	})
	requireStatus(t, updated, http.StatusOK)
	if body := decodeMap(t, updated); body["contest_name"] != "ICPC 区域赛" || body["award_level"] != "银奖" {
		t.Fatalf("patched honor = %v", body)
	}
	var contestName, awardLevel, awardedOn string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT contest_name, award_level, awarded_on::text FROM culture.honors WHERE id = $1`, honorID).
		Scan(&contestName, &awardLevel, &awardedOn); err != nil {
		t.Fatalf("read honor row: %v", err)
	}
	if contestName != "ICPC 区域赛" || awardLevel != "银奖" || awardedOn != "2026-06-02" {
		t.Fatalf("persisted honor = %q/%q/%q", contestName, awardLevel, awardedOn)
	}
	if got := s.countOperationLogs(t, "culture.honor.update", honorID); got != 1 {
		t.Fatalf("culture.honor.update audit rows = %d, want 1", got)
	}

	// member_user_ids 出现即整体替换（旧集合被替换，不是合并）。
	replaced := patchCultureHonor(t, s, teacher, honorID, map[string]any{"member_user_ids": []string{memberB}})
	requireStatus(t, replaced, http.StatusOK)
	replacedBody := decodeMap(t, replaced)
	if ids := replacedBody["member_user_ids"].([]any); len(ids) != 1 || ids[0] != memberB {
		t.Fatalf("member_user_ids after replace = %v, want [%s]", replacedBody["member_user_ids"], memberB)
	}
	// 空数组清空成员（契约明确：空数组 = 清空成员）。
	cleared := patchCultureHonor(t, s, teacher, honorID, map[string]any{"member_user_ids": []string{}})
	requireStatus(t, cleared, http.StatusOK)
	clearedBody := decodeMap(t, cleared)
	if ids := clearedBody["member_user_ids"].([]any); len(ids) != 0 {
		t.Fatalf("member_user_ids after [] = %v, want empty", clearedBody["member_user_ids"])
	}
	if members := clearedBody["members"].([]any); len(members) != 0 {
		t.Fatalf("members after [] = %v, want empty", clearedBody["members"])
	}
	if count := s.countRows(t, `SELECT cardinality(member_user_ids) FROM culture.honors WHERE id = $1`, honorID); count != 0 {
		t.Fatalf("persisted member_user_ids cardinality = %d, want 0", count)
	}

	// 空对象 400；不存在 404；越权 403（助教/学生都不具 honor_write）。
	requireProblem(t, patchCultureHonor(t, s, teacher, honorID, map[string]any{}),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, patchCultureHonor(t, s, teacher, "01930000-0000-7000-8000-00000000dead", map[string]any{"contest_name": "跨校赛"}),
		http.StatusNotFound, "NOT_FOUND")
	for _, actor := range []struct{ name, id string }{{"assistant", assistant}, {"student", student}} {
		requireProblem(t, patchCultureHonor(t, s, actor.id, honorID, map[string]any{"award_level": "篡改"}),
			http.StatusForbidden, "PERMISSION_DENIED")
	}

	// 逻辑引用：非 HONOR 文章与不存在的文章都不能关联（422），HONOR 文章可以。
	_, noteArticle := createCultureArticle(t, s, admin, "NOTE", "非荣誉长文", "# 正文")
	requireProblem(t, patchCultureHonor(t, s, teacher, honorID, map[string]any{"article_id": noteArticle["id"]}),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")
	requireProblem(t, patchCultureHonor(t, s, teacher, honorID, map[string]any{"article_id": "01930000-0000-7000-8000-00000000beef"}),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")
	_, honorArticle := createCultureArticle(t, s, admin, "HONOR", "关联荣誉长文", "# 长文")
	linked := patchCultureHonor(t, s, teacher, honorID, map[string]any{"article_id": honorArticle["id"]})
	requireStatus(t, linked, http.StatusOK)
	if body := decodeMap(t, linked); body["article_id"] != honorArticle["id"] {
		t.Fatalf("article_id = %v, want %v", body["article_id"], honorArticle["id"])
	}

	// 删除（归档）关联文章：article_id 由应用置 NULL，荣誉条目本身保留（§2.13-6）。
	requireStatus(t, s.doJSON(t, http.MethodDelete, "/api/culture/articles/"+honorArticle["id"].(string), admin, nil),
		http.StatusNoContent)
	afterArchive := decodeMap(t, s.get(t, "/api/culture/honors/"+honorID, student))
	if afterArchive["article_id"] != nil {
		t.Fatalf("article_id after archive = %v, want null", afterArchive["article_id"])
	}
	if afterArchive["contest_name"] != "ICPC 区域赛" {
		t.Fatalf("honor must survive article archive: %v", afterArchive)
	}
}

// TestCultureHonorDeleteG08 covers private.yaml#deleteCultureHonor + 08 §2.13-6:
// 物理删除、204 无响应体、不存在 404、助教 403、每条删除写审计。
func TestCultureHonorDeleteG08(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "删除管理员", "w7t2_hdel_admin", nil).String()
	assistant := s.seedUser(t, "ASSISTANT", "删除助教", "w7t2_hdel_assistant", nil).String()

	_, honor := createCultureHonor(t, s, admin, map[string]any{
		"contest_name": "蓝桥杯", "award_level": "一等奖", "member_user_ids": []string{},
	})
	honorID := honor["id"].(string)

	// 越权删除 → 403，行仍在。
	requireProblem(t, deleteCultureHonor(t, s, assistant, honorID), http.StatusForbidden, "PERMISSION_DENIED")
	if count := s.countRows(t, `SELECT count(*) FROM culture.honors WHERE id = $1`, honorID); count != 1 {
		t.Fatalf("honor rows after denied delete = %d, want 1", count)
	}

	// 管理员删除 → 204 + 空响应体 + 行消失 + 审计。
	deleted := deleteCultureHonor(t, s, admin, honorID)
	requireStatus(t, deleted, http.StatusNoContent)
	if len(deleted.Body) != 0 {
		t.Fatalf("204 body = %q, want empty", deleted.Body)
	}
	if count := s.countRows(t, `SELECT count(*) FROM culture.honors WHERE id = $1`, honorID); count != 0 {
		t.Fatalf("honor rows after delete = %d, want 0", count)
	}
	if got := s.countOperationLogs(t, "culture.honor.delete", honorID); got != 1 {
		t.Fatalf("culture.honor.delete audit rows = %d, want 1", got)
	}

	// 重复删除 → 404 NOT_FOUND（描述明确「不存在 404」）。
	requireProblem(t, deleteCultureHonor(t, s, admin, honorID), http.StatusNotFound, "NOT_FOUND")
	requireProblem(t, deleteCultureHonor(t, s, admin, "01930000-0000-7000-8000-00000000cafe"),
		http.StatusNotFound, "NOT_FOUND")
}

// TestCultureHonorListOrderG09 covers private.yaml#getCultureHonors:
// awarded_on DESC（空值排最后）、并列 created_at DESC；limit/cursor 分页边界；
// 匿名 401；limit 越界 400。
func TestCultureHonorListOrderG09(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "列表管理员", "w7t2_hlist_admin", nil).String()
	reader := s.seedUser(t, "STUDENT", "列表学生", "w7t2_hlist_student", nil).String()

	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		_, honor := createCultureHonor(t, s, admin, map[string]any{
			"contest_name": "排序赛 " + string(rune('A'+i)), "award_level": "奖", "member_user_ids": []string{},
		})
		ids = append(ids, honor["id"].(string))
	}
	// 固定时间轴，排除同毫秒/当天并列造成的抖动。
	type fixture struct {
		id        string
		awardedOn string
		createdAt string
	}
	fixtures := []fixture{
		{ids[0], "2026-01-01", "2026-01-01T00:00:00Z"},
		{ids[1], "2026-03-15", "2026-01-02T00:00:00Z"},
		{ids[2], "", "2025-01-01T00:00:00Z"},
		{ids[3], "", "2026-01-03T00:00:00Z"},
		{ids[4], "", "2026-01-04T00:00:00Z"},
	}
	for _, fx := range fixtures {
		var awardedOn *string
		if fx.awardedOn != "" {
			awardedOn = &fx.awardedOn
		}
		if _, err := s.Pool.Exec(context.Background(),
			`UPDATE culture.honors SET awarded_on = $2::date, created_at = $3::timestamptz WHERE id = $1`,
			fx.id, awardedOn, fx.createdAt); err != nil {
			t.Fatalf("arrange honor %s: %v", fx.id, err)
		}
	}

	// 完整顺序：awarded_on 非空降序 → 空值按 created_at 降序。
	want := []string{ids[1], ids[0], ids[4], ids[3], ids[2]}
	first := s.get(t, "/api/culture/honors?limit=100", reader)
	requireStatus(t, first, http.StatusOK)
	page := decodeMap(t, first)
	items, _ := page["items"].([]any)
	if len(items) != len(want) {
		t.Fatalf("honor items = %d, want %d: %v", len(items), len(want), page["items"])
	}
	for i, item := range items {
		if got := item.(map[string]any)["id"]; got != want[i] {
			t.Fatalf("honor order[%d] = %v, want %s (full=%v)", i, got, want[i], items)
		}
	}

	// limit 边界：0 与 101 → 400 INVALID_ARGUMENT。
	requireProblem(t, s.get(t, "/api/culture/honors?limit=0", reader), http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.get(t, "/api/culture/honors?limit=101", reader), http.StatusBadRequest, "INVALID_ARGUMENT")
	// 匿名 → 401。
	requireProblem(t, s.get(t, "/api/culture/honors", ""), http.StatusUnauthorized, "UNAUTHENTICATED")

	// 游标分页：limit=2 遍历，拼接结果必须等于完整顺序且无重复。
	collected := make([]string, 0, len(want))
	path := "/api/culture/honors?limit=2"
	for pageNo := 0; pageNo < 5; pageNo++ {
		resp := s.get(t, path, reader)
		requireStatus(t, resp, http.StatusOK)
		body := decodeMap(t, resp)
		pageItems, _ := body["items"].([]any)
		for _, item := range pageItems {
			collected = append(collected, item.(map[string]any)["id"].(string))
		}
		next, _ := body["next"].(string)
		if next == "" {
			break
		}
		path = next
	}
	if len(collected) != len(want) {
		t.Fatalf("paged honors = %d rows, want %d: %v", len(collected), len(want), collected)
	}
	for i := range want {
		if collected[i] != want[i] {
			t.Fatalf("paged order[%d] = %s, want %s (%v)", i, collected[i], want[i], collected)
		}
	}
}

// TestCultureAssetListOwnOnlyG09 covers private.yaml#getCultureAssets:
// 只回本人上传、不泄露 stored_name/落盘路径、limit/cursor 分页、匿名 401。
func TestCultureAssetListOwnOnlyG09(t *testing.T) {
	s := newW5Stack(t)
	owner := s.seedUser(t, "STUDENT", "资产主人", "w7t2_asset_owner", nil).String()
	other := s.seedUser(t, "STUDENT", "资产路人", "w7t2_asset_other", nil).String()

	upload := func(user, name string) string {
		t.Helper()
		resp := s.uploadFile(t, user, name, "image/png", pngBytes(t, 2, 2))
		requireStatus(t, resp, http.StatusCreated)
		return decodeMap(t, resp)["id"].(string)
	}
	firstID := upload(owner, "one.png")
	secondID := upload(owner, "two.png")
	foreignID := upload(other, "foreign.png")

	owned := s.get(t, "/api/culture/assets?limit=100", owner)
	requireStatus(t, owned, http.StatusOK)
	ownedBody := decodeMap(t, owned)
	items, _ := ownedBody["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("owner asset items = %d, want 2: %v", len(items), ownedBody["items"])
	}
	seen := map[string]bool{}
	for _, item := range items {
		row := item.(map[string]any)
		if row["uploader_id"] != owner {
			t.Fatalf("asset list leaked another uploader: %v", row)
		}
		seen[row["id"].(string)] = true
	}
	if !seen[firstID] || !seen[secondID] || seen[foreignID] {
		t.Fatalf("owner asset ids = %v, want {%s,%s} only", seen, firstID, secondID)
	}
	raw := string(owned.Body)
	for _, forbidden := range []string{"stored_name", "storedName", "uploads/", "data/"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("asset list exposes %q: %s", forbidden, raw)
		}
	}

	// 他人的资产列表只有 1 条（隔离）。
	otherBody := decodeMap(t, s.get(t, "/api/culture/assets?limit=100", other))
	otherItems, _ := otherBody["items"].([]any)
	if len(otherItems) != 1 || otherItems[0].(map[string]any)["id"] != foreignID {
		t.Fatalf("other asset items = %v, want [%s]", otherBody["items"], foreignID)
	}

	// limit 边界 + 游标分页恰好覆盖两条。
	requireProblem(t, s.get(t, "/api/culture/assets?limit=0", owner), http.StatusBadRequest, "INVALID_ARGUMENT")
	paged := make([]string, 0, 2)
	path := "/api/culture/assets?limit=1"
	for pageNo := 0; pageNo < 4; pageNo++ {
		resp := s.get(t, path, owner)
		requireStatus(t, resp, http.StatusOK)
		body := decodeMap(t, resp)
		pageItems, _ := body["items"].([]any)
		for _, item := range pageItems {
			paged = append(paged, item.(map[string]any)["id"].(string))
		}
		next, _ := body["next"].(string)
		if next == "" {
			break
		}
		path = next
	}
	if len(paged) != 2 {
		t.Fatalf("paged assets = %v, want exactly 2", paged)
	}
	requireProblem(t, s.get(t, "/api/culture/assets", ""), http.StatusUnauthorized, "UNAUTHENTICATED")
}

// TestCultureArticlePatchClearSemanticsG37 covers 08 §2.13-9 and
// private.yaml#patchCultureArticle: 省略=不改、文本空串=清空、
// 资源引用传 null 视为未提供（不支持 PATCH 清空）、title 空串违反 1..200 → 422。
func TestCultureArticlePatchClearSemanticsG37(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "清空教师", "w7t2_clear_teacher", nil).String()

	asset := decodeMap(t, s.uploadFile(t, teacher, "cover.png", "image/png", pngBytes(t, 3, 3)))
	assetID := asset["id"].(string)
	_, article := createCultureArticle(t, s, teacher, "NOTE", "清空语义", "# 正文")
	articleID := article["id"].(string)
	if _, err := s.Pool.Exec(context.Background(),
		`UPDATE culture.articles SET summary = '初始摘要', tags = '{old}' WHERE id = $1`, articleID); err != nil {
		t.Fatalf("arrange article: %v", err)
	}

	// 设置封面（author 内容字段）→ 200。
	setCover := patchCulture(t, s, teacher, articleID, map[string]any{"cover_asset_id": assetID})
	requireStatus(t, setCover, http.StatusOK)
	if body := decodeMap(t, setCover); body["cover_asset_id"] != assetID {
		t.Fatalf("cover_asset_id = %v, want %s", body["cover_asset_id"], assetID)
	}
	// null 视为「未提供」：只有 null 字段的 PATCH 等于空对象 → 400。
	requireProblem(t, patchCulture(t, s, teacher, articleID, map[string]any{"cover_asset_id": nil}),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	// 与真实字段同时给出时 null 不改变已有引用（08 §2.13-9 明确资源引用暂不支持 PATCH 清空）。
	nullCover := patchCulture(t, s, teacher, articleID, map[string]any{"cover_asset_id": nil, "summary": "保留封面"})
	requireStatus(t, nullCover, http.StatusOK)
	if body := decodeMap(t, nullCover); body["cover_asset_id"] != assetID {
		t.Fatalf("cover_asset_id after null = %v, want unchanged %s", body["cover_asset_id"], assetID)
	}
	// 文本空串 = 清空：summary 落库为 NULL（ValidateSummary 把空串归一为「无」）。
	clearSummary := patchCulture(t, s, teacher, articleID, map[string]any{"summary": ""})
	requireStatus(t, clearSummary, http.StatusOK)
	var summary *string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT summary FROM culture.articles WHERE id = $1`, articleID).Scan(&summary); err != nil {
		t.Fatalf("read summary: %v", err)
	}
	if summary != nil && *summary != "" {
		t.Fatalf("summary after empty-string patch = %q, want cleared (NULL)", *summary)
	}
	if body := decodeMap(t, clearSummary); body["summary"] != nil {
		t.Fatalf("summary in response = %v, want null after clearing", body["summary"])
	}
	// content_md 空串原样落库为空串（不是 NULL，也不是「未修改」）——空串即清空。
	requireStatus(t, patchCulture(t, s, teacher, articleID, map[string]any{"content_md": ""}), http.StatusOK)
	var contentMD *string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT content_md FROM culture.articles WHERE id = $1`, articleID).Scan(&contentMD); err != nil {
		t.Fatalf("read content_md: %v", err)
	}
	if contentMD == nil || *contentMD != "" {
		t.Fatalf("content_md after empty-string patch = %v, want empty string", contentMD)
	}
	// tags 出现即整体替换。
	requireStatus(t, patchCulture(t, s, teacher, articleID, map[string]any{"tags": []string{"新标签"}}), http.StatusOK)
	var tags []string
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT tags FROM culture.articles WHERE id = $1`, articleID).Scan(&tags); err != nil {
		t.Fatalf("read tags: %v", err)
	}
	if len(tags) != 1 || tags[0] != "新标签" {
		t.Fatalf("tags after replacement = %v, want [新标签]", tags)
	}
	// title 空串违反 1..200 → 422 UNPROCESSABLE。
	requireProblem(t, patchCulture(t, s, teacher, articleID, map[string]any{"title": ""}),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")
	// 空对象 400。
	requireProblem(t, patchCulture(t, s, teacher, articleID, map[string]any{}),
		http.StatusBadRequest, "INVALID_ARGUMENT")
}

// TestCultureArticleListOrderG22 covers 08 §2.13-10: 公开列表 pinned DESC,
// published_at DESC（并列 id DESC），HONOR 不出现；limit 边界 400。
func TestCultureArticleListOrderG22(t *testing.T) {
	s := newW5Stack(t)
	author := s.seedUser(t, "TEACHER", "排序作者", "w7t2_sort_author", nil).String()
	reader := s.seedUser(t, "STUDENT", "排序读者", "w7t2_sort_reader", nil).String()

	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		_, article := createCultureArticle(t, s, author, "NOTE", "排序文章 "+string(rune('A'+i)), "# 正文")
		ids = append(ids, article["id"].(string))
	}
	type fixture struct {
		id          string
		pinned      bool
		publishedAt string
	}
	fixtures := []fixture{
		{ids[0], true, "2026-01-01T00:00:00Z"},
		{ids[1], true, "2026-02-01T00:00:00Z"},
		{ids[2], false, "2026-03-01T00:00:00Z"},
		{ids[3], false, "2026-02-01T00:00:00Z"},
		{ids[4], false, "2026-02-01T00:00:00Z"},
	}
	for _, fx := range fixtures {
		if _, err := s.Pool.Exec(context.Background(),
			`UPDATE culture.articles SET pinned = $2, published_at = $3::timestamptz WHERE id = $1`,
			fx.id, fx.pinned, fx.publishedAt); err != nil {
			t.Fatalf("arrange article %s: %v", fx.id, err)
		}
	}
	// 并列 published_at 的两篇按 id DESC；UUIDv7 与创建顺序同向，故后建的 ids[4] 排在 ids[3] 前。
	want := []string{ids[1], ids[0], ids[2], ids[4], ids[3]}

	resp := s.get(t, "/api/culture/articles?limit=100", reader)
	requireStatus(t, resp, http.StatusOK)
	body := decodeMap(t, resp)
	items, _ := body["items"].([]any)
	if len(items) != len(want) {
		t.Fatalf("article items = %d, want %d: %v", len(items), len(want), body["items"])
	}
	for i, item := range items {
		if got := item.(map[string]any)["id"]; got != want[i] {
			t.Fatalf("article order[%d] = %v, want %s (full=%v)", i, got, want[i], items)
		}
	}
	// HONOR 不进普通列表（§2.13-7）。
	_, honorArticle := createCultureArticle(t, s, author, "HONOR", "荣誉长文", "# 长文")
	if strings.Contains(string(s.get(t, "/api/culture/articles?limit=100", reader).Body), honorArticle["id"].(string)) {
		t.Fatal("HONOR article must not appear in the public article list")
	}
	requireProblem(t, s.get(t, "/api/culture/articles?limit=101", reader),
		http.StatusBadRequest, "INVALID_ARGUMENT")
}
