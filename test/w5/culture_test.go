package w5_test

// 文化域（CUL）独立测试：从 08 §2.13/§0.1/§3、07 §3.8 与 private.yaml 的
// culture 段推导。覆盖审核状态机、置顶上限（含并发）、可见性、互动幂等、
// 图片安全与荣誉墙展示名/逻辑引用语义。

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// cultureCreatePayload is one POST /api/culture/articles body (contract fields).
func cultureCreatePayload(category, title, body string) map[string]any {
	return map[string]any{"category": category, "title": title, "content_md": body}
}

// createCultureArticle posts one article and returns its detail map.
func createCultureArticle(t *testing.T, s *w5Stack, userID, category, title, body string) (httpResponse, map[string]any) {
	t.Helper()
	resp := s.doJSON(t, http.MethodPost, "/api/culture/articles", userID, cultureCreatePayload(category, title, body))
	requireStatus(t, resp, http.StatusCreated)
	detail := decodeMap(t, resp)
	return resp, detail
}

// deleteCultureArticle DELETEs one article with the required confirm_title query
// parameter (hard delete, private.yaml#deleteCultureArticle).
func deleteCultureArticle(t *testing.T, s *w5Stack, userID, articleID, title string) httpResponse {
	t.Helper()
	return s.doJSON(t, http.MethodDelete,
		"/api/culture/articles/"+articleID+"?confirm_title="+url.QueryEscape(title), userID, nil)
}

// patchCulture patches one article and returns the response.
func patchCulture(t *testing.T, s *w5Stack, userID, articleID string, payload map[string]any) httpResponse {
	t.Helper()
	return s.doJSON(t, http.MethodPatch, "/api/culture/articles/"+articleID, userID, payload)
}

// TestCultureReviewStateMachine covers 08 §2.13-1/§3 culture_article:
// student submit -> PENDING; staff direct publish -> PUBLISHED; REJECTED needs a
// reason (422); illegal transitions are 409; an author edit re-enters review and
// clears pinned/published_at/reject_reason.
func TestCultureReviewStateMachine(t *testing.T) {
	s := newW5Stack(t)
	student := s.seedUser(t, "STUDENT", "学生甲", "cul_stu_a", nil).String()
	teacher := s.seedUser(t, "TEACHER", "教师甲", "cul_tea_a", nil).String()

	// 学生投稿 → PENDING（status/published_at 由服务端决定）。
	createResp, article := createCultureArticle(t, s, student, "NOTE", "待审文章", "# 正文")
	if article["status"] != "PENDING" {
		t.Fatalf("student submit status = %v, want PENDING", article["status"])
	}
	if article["published_at"] != nil {
		t.Fatalf("PENDING published_at = %v, want null", article["published_at"])
	}
	if location := createResp.Header.Get("Location"); location != "/api/culture/articles/"+article["id"].(string) {
		t.Fatalf("Location = %q, want /api/culture/articles/%v", location, article["id"])
	}
	pendingID := article["id"].(string)

	// staff（culture.publish_direct）创建 → PUBLISHED 且 published_at 非空。
	_, staffArticle := createCultureArticle(t, s, teacher, "NEWS", "新闻稿", "# 新闻")
	if staffArticle["status"] != "PUBLISHED" {
		t.Fatalf("staff direct publish status = %v, want PUBLISHED", staffArticle["status"])
	}
	if staffArticle["published_at"] == nil {
		t.Fatal("staff direct publish must set published_at")
	}
	publishedID := staffArticle["id"].(string)

	// PENDING→REJECTED 缺理由 → 422 UNPROCESSABLE。
	requireProblem(t, patchCulture(t, s, teacher, pendingID, map[string]any{"status": "REJECTED"}),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")

	// 带理由驳回 → 200 REJECTED，理由落库。
	rejected := patchCulture(t, s, teacher, pendingID, map[string]any{"status": "REJECTED", "reject_reason": "内容不足"})
	requireStatus(t, rejected, http.StatusOK)
	rejectedBody := decodeMap(t, rejected)
	if rejectedBody["status"] != "REJECTED" || rejectedBody["reject_reason"] != "内容不足" {
		t.Fatalf("rejected article = %v", rejectedBody)
	}

	// 被驳回后作者再编辑 → PENDING 并清 reject_reason/published_at。
	edited := patchCulture(t, s, student, pendingID, map[string]any{"title": "补充后的标题"})
	requireStatus(t, edited, http.StatusOK)
	editedBody := decodeMap(t, edited)
	if editedBody["status"] != "PENDING" {
		t.Fatalf("author edit status = %v, want PENDING", editedBody["status"])
	}
	if editedBody["reject_reason"] != nil {
		t.Fatalf("author edit reject_reason = %v, want null", editedBody["reject_reason"])
	}
	if editedBody["published_at"] != nil {
		t.Fatalf("author edit published_at = %v, want null", editedBody["published_at"])
	}

	// 非法迁移（PUBLISHED→PUBLISHED）→ 409 FAILED_PRECONDITION。
	requireProblem(t, patchCulture(t, s, teacher, publishedID, map[string]any{"status": "PUBLISHED"}),
		http.StatusConflict, "FAILED_PRECONDITION")

	// 学生自行改 status → 403 PERMISSION_DENIED（越权字段）。
	requireProblem(t, patchCulture(t, s, student, pendingID, map[string]any{"status": "PUBLISHED"}),
		http.StatusForbidden, "PERMISSION_DENIED")

	// 已发布文章由作者编辑 → 回 PENDING，并清 pinned/published_at/reject_reason。
	_, authored := createCultureArticle(t, s, student, "CLUB", "社团稿", "# 社团")
	authoredID := authored["id"].(string)
	approved := patchCulture(t, s, teacher, authoredID, map[string]any{"status": "PUBLISHED"})
	requireStatus(t, approved, http.StatusOK)
	pinned := patchCulture(t, s, teacher, authoredID, map[string]any{"pinned": true})
	requireStatus(t, pinned, http.StatusOK)
	if pinnedBody := decodeMap(t, pinned); pinnedBody["pinned"] != true {
		t.Fatalf("pinned = %v, want true", pinnedBody["pinned"])
	}
	studentEdit := patchCulture(t, s, student, authoredID, map[string]any{"content_md": "# 改过的正文"})
	requireStatus(t, studentEdit, http.StatusOK)
	studentEditBody := decodeMap(t, studentEdit)
	if studentEditBody["status"] != "PENDING" {
		t.Fatalf("edit published status = %v, want PENDING", studentEditBody["status"])
	}
	if studentEditBody["pinned"] != false {
		t.Fatalf("edit published pinned = %v, want false", studentEditBody["pinned"])
	}
	if studentEditBody["published_at"] != nil || studentEditBody["reject_reason"] != nil {
		t.Fatalf("edit published must clear published_at/reject_reason: %v", studentEditBody)
	}

	// 助教不能置顶（culture.pin 仅教师/管理员）→ 403。
	assistant := s.seedUser(t, "ASSISTANT", "助教甲", "cul_asst_a", nil).String()
	requireProblem(t, patchCulture(t, s, assistant, publishedID, map[string]any{"pinned": true}),
		http.StatusForbidden, "PERMISSION_DENIED")
}

// TestCulturePinnedLimit covers 08 §2.13-2: staff pin <= 3 globally, 4th is 409,
// and unpinning frees a slot.
func TestCulturePinnedLimit(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "管理员", "cul_admin_pin", nil).String()

	ids := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		_, article := createCultureArticle(t, s, admin, "NOTE", "置顶候选 "+strconv.Itoa(i), "# 正文")
		ids = append(ids, article["id"].(string))
	}
	for i := 0; i < 3; i++ {
		requireStatus(t, patchCulture(t, s, admin, ids[i], map[string]any{"pinned": true}), http.StatusOK)
	}
	requireProblem(t, patchCulture(t, s, admin, ids[3], map[string]any{"pinned": true}),
		http.StatusConflict, "FAILED_PRECONDITION")

	// 取消一篇后第 4 篇可置顶（计数在事务内重算）。
	requireStatus(t, patchCulture(t, s, admin, ids[0], map[string]any{"pinned": false}), http.StatusOK)
	requireStatus(t, patchCulture(t, s, admin, ids[3], map[string]any{"pinned": true}), http.StatusOK)

	if count := s.countRows(t, "SELECT count(*) FROM culture.articles WHERE pinned AND status = 'PUBLISHED'"); count != 3 {
		t.Fatalf("pinned published count = %d, want 3", count)
	}
}

// TestCulturePinConcurrency proves the advisory-lock/count invariant under
// concurrent pins: two goroutines racing for the last slot must yield exactly
// 3 pinned rows (one 200, one 409), never 4.
func TestCulturePinConcurrency(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "并发管理员", "cul_admin_conc", nil).String()

	ids := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		_, article := createCultureArticle(t, s, admin, "GALLERY", "并发置顶 "+strconv.Itoa(i), "# 图集")
		ids = append(ids, article["id"].(string))
	}
	// 先占两席，剩下两篇并发抢最后一席。
	for i := 0; i < 2; i++ {
		requireStatus(t, patchCulture(t, s, admin, ids[i], map[string]any{"pinned": true}), http.StatusOK)
	}

	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for _, id := range ids[2:] {
		wg.Add(1)
		go func(articleID string) {
			defer wg.Done()
			resp := patchCulture(t, s, admin, articleID, map[string]any{"pinned": true})
			statuses <- resp.Status
		}(id)
	}
	wg.Wait()
	close(statuses)

	okCount, conflictCount := 0, 0
	for status := range statuses {
		switch status {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			conflictCount++
		default:
			t.Fatalf("concurrent pin status = %d, want 200 or 409", status)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent pin outcomes = %d ok / %d conflict, want 1/1", okCount, conflictCount)
	}
	if count := s.countRows(t, "SELECT count(*) FROM culture.articles WHERE pinned AND status = 'PUBLISHED'"); count != 3 {
		t.Fatalf("pinned published count after race = %d, want exactly 3", count)
	}
}

// TestCultureVisibility covers private.yaml culture list/detail and 08 §2.13-7:
// non-PUBLISHED is 404 for outsiders (not 403), students cannot query other
// statuses (403), and category=HONOR is 400.
func TestCultureVisibility(t *testing.T) {
	s := newW5Stack(t)
	author := s.seedUser(t, "STUDENT", "作者", "cul_vis_author", nil).String()
	other := s.seedUser(t, "STUDENT", "路人", "cul_vis_other", nil).String()
	staff := s.seedUser(t, "ASSISTANT", "助教", "cul_vis_staff", nil).String()

	_, article := createCultureArticle(t, s, author, "NOTE", "仅作者可见", "# 正文")
	articleID := article["id"].(string)

	// 非 PUBLISHED 非作者非 staff → 404（不泄露存在性）。
	requireProblem(t, s.get(t, "/api/culture/articles/"+articleID, other), http.StatusNotFound, "NOT_FOUND")
	// 作者与 staff 可读。
	requireStatus(t, s.get(t, "/api/culture/articles/"+articleID, author), http.StatusOK)
	requireStatus(t, s.get(t, "/api/culture/articles/"+articleID, staff), http.StatusOK)

	// 学生传 status=PENDING → 403 PERMISSION_DENIED。
	requireProblem(t, s.get(t, "/api/culture/articles?status=PENDING", other),
		http.StatusForbidden, "PERMISSION_DENIED")
	// staff 可查 PENDING 列表，且包含该文章。
	staffList := s.get(t, "/api/culture/articles?status=PENDING", staff)
	requireStatus(t, staffList, http.StatusOK)
	if !strings.Contains(string(staffList.Body), articleID) {
		t.Fatalf("staff PENDING list must contain %s: %s", articleID, staffList.Body)
	}

	// category=HONOR 一律 400 INVALID_ARGUMENT（HONOR 不进普通列表）。
	requireProblem(t, s.get(t, "/api/culture/articles?category=HONOR", staff),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	// HONOR 长文不会出现在普通（PUBLISHED）列表。
	_, honor := createCultureArticle(t, s, staff, "HONOR", "荣誉长文", "# 荣誉")
	publishedList := s.get(t, "/api/culture/articles", other)
	requireStatus(t, publishedList, http.StatusOK)
	if strings.Contains(string(publishedList.Body), honor["id"].(string)) {
		t.Fatalf("HONOR article must not appear in the normal list: %s", publishedList.Body)
	}
}

// TestCultureInteractionIdempotent covers 08 §2.13-3: PUT/DELETE are idempotent,
// counters only change once, never go negative, and only PUBLISHED is interactive.
func TestCultureInteractionIdempotent(t *testing.T) {
	s := newW5Stack(t)
	staff := s.seedUser(t, "TEACHER", "互动教师", "cul_int_teacher", nil).String()
	student := s.seedUser(t, "STUDENT", "互动学生", "cul_int_student", nil).String()

	_, article := createCultureArticle(t, s, staff, "NOTE", "可互动文章", "# 正文")
	articleID := article["id"].(string)
	likePath := "/api/culture/articles/" + articleID + "/likes"
	favoritePath := "/api/culture/articles/" + articleID + "/favorites"

	firstLike := s.doJSON(t, http.MethodPut, likePath, student, nil)
	requireStatus(t, firstLike, http.StatusOK)
	if body := decodeMap(t, firstLike); body["liked"] != true || body["like_count"] != float64(1) {
		t.Fatalf("first like = %v, want liked=true count=1", body)
	}
	secondLike := s.doJSON(t, http.MethodPut, likePath, student, nil)
	requireStatus(t, secondLike, http.StatusOK)
	if body := decodeMap(t, secondLike); body["like_count"] != float64(1) {
		t.Fatalf("repeat PUT like_count = %v, want 1 (idempotent)", body["like_count"])
	}
	firstUnlike := s.doJSON(t, http.MethodDelete, likePath, student, nil)
	requireStatus(t, firstUnlike, http.StatusOK)
	if body := decodeMap(t, firstUnlike); body["liked"] != false || body["like_count"] != float64(0) {
		t.Fatalf("first unlike = %v, want liked=false count=0", body)
	}
	// 未点赞再 DELETE 仍 200 且计数不为负。
	secondUnlike := s.doJSON(t, http.MethodDelete, likePath, student, nil)
	requireStatus(t, secondUnlike, http.StatusOK)
	if body := decodeMap(t, secondUnlike); body["like_count"] != float64(0) {
		t.Fatalf("repeat DELETE like_count = %v, want 0 (never negative)", body["like_count"])
	}

	requireStatus(t, s.doJSON(t, http.MethodPut, favoritePath, student, nil), http.StatusOK)
	requireStatus(t, s.doJSON(t, http.MethodPut, favoritePath, student, nil), http.StatusOK)
	favoriteState := decodeMap(t, s.doJSON(t, http.MethodPut, favoritePath, student, nil))
	if favoriteState["favorited"] != true || favoriteState["favorite_count"] != float64(1) {
		t.Fatalf("repeated favorite = %v, want favorited=true count=1", favoriteState)
	}
	requireStatus(t, s.doJSON(t, http.MethodDelete, favoritePath, student, nil), http.StatusOK)
	requireStatus(t, s.doJSON(t, http.MethodDelete, favoritePath, student, nil), http.StatusOK)

	// 未发布文章不可互动 → 409 FAILED_PRECONDITION。
	_, pending := createCultureArticle(t, s, student, "NOTE", "未发布", "# 正文")
	requireProblem(t, s.doJSON(t, http.MethodPut, "/api/culture/articles/"+pending["id"].(string)+"/likes", student, nil),
		http.StatusConflict, "FAILED_PRECONDITION")

	// 计数与互动表一致（恒 >= 0）。
	if count := s.countRows(t, "SELECT count(*) FROM culture.likes"); count != 0 {
		t.Fatalf("likes rows = %d, want 0", count)
	}
}

// TestCultureAssetSecurity covers 08 §2.13-4/8 and private.yaml culture/assets:
// 413 size, 415 declared type, 422 spoofed bytes, and the download cache headers
// with no stored_name leak.
func TestCultureAssetSecurity(t *testing.T) {
	s := newW5Stack(t)
	student := s.seedUser(t, "STUDENT", "图片学生", "cul_asset_student", nil).String()

	// > 2MB → 413 PAYLOAD_TOO_LARGE（先于嗅探）。
	tooLarge := make([]byte, 2*1024*1024+1)
	requireProblem(t, s.uploadFile(t, student, "big.png", "image/png", tooLarge),
		http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")

	// 声明 text/plain → 415 UNSUPPORTED_MEDIA_TYPE。
	requireProblem(t, s.uploadFile(t, student, "note.txt", "text/plain", []byte("hello")),
		http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE")

	// 文本字节伪装成 image/png → 422 UNPROCESSABLE（服务端按字节嗅探）。
	requireProblem(t, s.uploadFile(t, student, "fake.png", "image/png", []byte("not an image")),
		http.StatusUnprocessableEntity, "UNPROCESSABLE")

	// 合法 PNG → 201 + Location，响应不含 stored_name/服务器路径。
	imageBytes := pngBytes(t, 2, 2)
	uploadResp := s.uploadFile(t, student, "avatar.png", "image/png", imageBytes)
	requireStatus(t, uploadResp, http.StatusCreated)
	asset := decodeMap(t, uploadResp)
	assetID, _ := asset["id"].(string)
	if assetID == "" {
		t.Fatalf("asset id missing: %v", asset)
	}
	if asset["mime"] != "image/png" || asset["size_bytes"] != float64(len(imageBytes)) {
		t.Fatalf("asset = %v, want mime=image/png size=%d", asset, len(imageBytes))
	}
	if location := uploadResp.Header.Get("Location"); location != "/api/culture/assets/"+assetID {
		t.Fatalf("Location = %q", location)
	}
	rawBody := string(uploadResp.Body)
	if strings.Contains(rawBody, "stored_name") || strings.Contains(rawBody, "storedName") {
		t.Fatalf("upload response must not expose stored_name: %s", rawBody)
	}

	// 下载：私有缓存一天 + nosniff + 真实 MIME + 原始字节。
	download := s.get(t, "/api/culture/assets/"+assetID, student)
	requireStatus(t, download, http.StatusOK)
	requireHeader(t, download, "Cache-Control", "private, max-age=86400")
	requireHeader(t, download, "X-Content-Type-Options", "nosniff")
	if got := download.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("download content-type = %q, want image/png", got)
	}
	if string(download.Body) != string(imageBytes) {
		t.Fatal("download body differs from the uploaded bytes")
	}
	if etag := download.Header.Get("ETag"); !strings.HasPrefix(etag, "\"") || !strings.HasSuffix(etag, "\"") {
		t.Fatalf("ETag = %q, want a quoted validator", etag)
	}

	// 不存在的资产 → 404。
	requireProblem(t, s.get(t, "/api/culture/assets/01930000-0000-7000-8000-000000000000", student),
		http.StatusNotFound, "NOT_FOUND")
}

// TestCultureHonorMemberAndReferences covers 08 §2.13-5/6 and 07 §3.8:
// members resolve through IAM (deleted user -> name null) and archiving a linked
// HONOR article clears honors.article_id (logical reference, no FK).
func TestCultureHonorMemberAndReferences(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "荣誉管理员", "cul_honor_admin", nil).String()
	member := s.seedUser(t, "STUDENT", "获奖学生", "cul_honor_member", nil)

	createHonor := s.doJSON(t, http.MethodPost, "/api/culture/honors", admin, map[string]any{
		"contest_name":    "ICPC 省赛",
		"award_level":     "金奖",
		"member_user_ids": []string{member.String()},
	})
	requireStatus(t, createHonor, http.StatusCreated)
	honor := decodeMap(t, createHonor)
	honorID := honor["id"].(string)
	members, _ := honor["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("honor members = %v, want one row", honor["members"])
	}
	if name, _ := members[0].(map[string]any)["name"].(string); name != "获奖学生" {
		t.Fatalf("member name = %v, want 获奖学生", members[0])
	}

	// 删号（软删）后展示名应为 null（成员 id 仍是权威集合）。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE iam.users SET deleted_at = now() WHERE id = $1", member); err != nil {
		t.Fatalf("soft delete member: %v", err)
	}
	afterDelete := decodeMap(t, s.get(t, "/api/culture/honors/"+honorID, admin))
	afterMembers, _ := afterDelete["members"].([]any)
	if len(afterMembers) != 1 {
		t.Fatalf("members after deletion = %v", afterDelete["members"])
	}
	memberRow := afterMembers[0].(map[string]any)
	if value, present := memberRow["name"]; !present || value != nil {
		t.Fatalf("deleted member name = %v (present=%v), want null", value, present)
	}
	rawMemberIDs, _ := afterDelete["member_user_ids"].([]any)
	if len(rawMemberIDs) != 1 || rawMemberIDs[0] != member.String() {
		t.Fatalf("member_user_ids = %v, want the authoritative id to survive", afterDelete["member_user_ids"])
	}

	// 关联 HONOR 长文：删除文章后 honors.article_id 置 NULL（不删荣誉）。
	_, honorArticle := createCultureArticle(t, s, admin, "HONOR", "关联荣誉长文", "# 长文")
	honorArticleID := honorArticle["id"].(string)
	linked := s.doJSON(t, http.MethodPost, "/api/culture/honors", admin, map[string]any{
		"contest_name": "蓝桥杯",
		"award_level":  "一等奖",
		"article_id":   honorArticleID,
	})
	requireStatus(t, linked, http.StatusCreated)
	linkedBody := decodeMap(t, linked)
	linkedID := linkedBody["id"].(string)
	if linkedBody["article_id"] != honorArticleID {
		t.Fatalf("honor article_id = %v, want %s", linkedBody["article_id"], honorArticleID)
	}

	requireStatus(t, deleteCultureArticle(t, s, admin, honorArticleID, honorArticle["title"].(string)),
		http.StatusNoContent)
	afterArticleDelete := decodeMap(t, s.get(t, "/api/culture/honors/"+linkedID, admin))
	if afterArticleDelete["article_id"] != nil {
		t.Fatalf("article_id after delete = %v, want null", afterArticleDelete["article_id"])
	}
	if count := s.countRows(t, `SELECT count(*) FROM culture.articles WHERE id = $1`, honorArticleID); count != 0 {
		t.Fatalf("article rows after delete = %d, want 0 (hard delete)", count)
	}
}
