package w5_test

// CNT/EXP 补测（W7-02，矩阵 G-16/G-21/G-40/G-41 + 未读红点零值边界）：
// 公告成功 PATCH 与详情 404、私信消息分页、群发消息中心分页/排序、导出下载 Range。
// 全部从 08 §2.14/§2.15 与 private.yaml 推导。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestContentBulletinPatchG16 covers private.yaml#patchBulletin/#getBulletin:
// 成功改名/置顶落库、详情正文回读、越权 403、详情 404。
func TestContentBulletinPatchG16(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "公告补测教师", "w7t2_bul_teacher", nil).String()
	student := s.seedUser(t, "STUDENT", "公告补测学生", "w7t2_bul_student", nil).String()

	created := s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": "原始标题", "content_md": "# 正文", "is_pinned": false,
	})
	requireStatus(t, created, http.StatusCreated)
	bulletinID := decodeMap(t, created)["id"].(string)

	// 成功 PATCH：改标题 + 置顶 → 200，响应与 DB 都更新。
	patched := s.doJSON(t, http.MethodPatch, "/api/bulletins/"+bulletinID, teacher, map[string]any{
		"title": "更新后的标题", "is_pinned": true,
	})
	requireStatus(t, patched, http.StatusOK)
	patchedBody := decodeMap(t, patched)
	if patchedBody["title"] != "更新后的标题" || patchedBody["is_pinned"] != true {
		t.Fatalf("patched bulletin = %v", patchedBody)
	}
	var title string
	var pinned bool
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT title, is_pinned FROM content.bulletins WHERE id = $1`, bulletinID).Scan(&title, &pinned); err != nil {
		t.Fatalf("read bulletin row: %v", err)
	}
	if title != "更新后的标题" || !pinned {
		t.Fatalf("persisted bulletin = %q/%v", title, pinned)
	}

	// 详情回读正文；不存在 → 404。
	detail := decodeMap(t, s.get(t, "/api/bulletins/"+bulletinID, student))
	if detail["content_md"] != "# 正文" {
		t.Fatalf("bulletin detail content_md = %v", detail["content_md"])
	}
	requireProblem(t, s.get(t, "/api/bulletins/01930000-0000-7000-8000-00000000f00d", student),
		http.StatusNotFound, "NOT_FOUND")

	// 学生 PATCH → 403（bulletin.write 仅 staff）。
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/bulletins/"+bulletinID, student,
		map[string]any{"title": "越权"}), http.StatusForbidden, "PERMISSION_DENIED")
}

// TestContentMessagePaginationG40 covers private.yaml#getConversationMessages:
// created_at DESC, id DESC、limit/cursor 分页、空会话、limit/非法 cursor 400。
func TestContentMessagePaginationG40(t *testing.T) {
	s := newW5Stack(t)
	userA := s.seedUser(t, "STUDENT", "分页甲", "w7t2_msg_a", nil).String()
	userB := s.seedUser(t, "STUDENT", "分页乙", "w7t2_msg_b", nil).String()

	conversation := decodeMap(t, s.doJSON(t, http.MethodPost, "/api/conversations", userA,
		map[string]any{"peer_user_id": userB}))
	conversationID := conversation["id"].(string)
	messagesPath := "/api/conversations/" + conversationID + "/messages"

	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		sent := s.doJSON(t, http.MethodPost, messagesPath, userA, map[string]any{"body": "消息 " + strconv.Itoa(i)})
		requireStatus(t, sent, http.StatusCreated)
		ids = append(ids, decodeMap(t, sent)["id"].(string))
	}
	// 固定 created_at 时间轴（倒序分页的稳定性）。
	for i, id := range ids {
		if _, err := s.Pool.Exec(context.Background(),
			`UPDATE content.messages SET created_at = $2::timestamptz WHERE id = $1`,
			id, fmt.Sprintf("2026-01-0%dT00:00:00Z", i+1)); err != nil {
			t.Fatalf("arrange message %s: %v", id, err)
		}
	}

	// limit=2 遍历：顺序必须是 created_at DESC（ids[4] → ids[0]）。
	want := []string{ids[4], ids[3], ids[2], ids[1], ids[0]}
	collected := make([]string, 0, len(want))
	path := messagesPath + "?limit=2"
	for pageNo := 0; pageNo < 5; pageNo++ {
		resp := s.get(t, path, userB)
		requireStatus(t, resp, http.StatusOK)
		body := decodeMap(t, resp)
		items, _ := body["items"].([]any)
		if len(items) > 2 {
			t.Fatalf("message page size = %d, want <= 2", len(items))
		}
		for _, item := range items {
			collected = append(collected, item.(map[string]any)["id"].(string))
		}
		next, _ := body["next"].(string)
		if next == "" {
			break
		}
		path = next
	}
	if len(collected) != len(want) {
		t.Fatalf("paged messages = %v, want %v", collected, want)
	}
	for i := range want {
		if collected[i] != want[i] {
			t.Fatalf("message order[%d] = %s, want %s (%v)", i, collected[i], want[i], collected)
		}
	}

	// 边界：limit 越界 → 400；非法 cursor → 400。
	requireProblem(t, s.get(t, messagesPath+"?limit=101", userB), http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.get(t, messagesPath+"?cursor=not-a-cursor", userB), http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.get(t, messagesPath+"?cursor="+strings.Repeat("z", 513), userB), http.StatusBadRequest, "INVALID_ARGUMENT")

	// 空会话 → 200 + 空 items + 无 next。
	userC := s.seedUser(t, "STUDENT", "分页丙", "w7t2_msg_c", nil).String()
	userD := s.seedUser(t, "STUDENT", "分页丁", "w7t2_msg_d", nil).String()
	emptyConversation := decodeMap(t, s.doJSON(t, http.MethodPost, "/api/conversations", userC,
		map[string]any{"peer_user_id": userD}))
	empty := decodeMap(t, s.get(t, "/api/conversations/"+emptyConversation["id"].(string)+"/messages", userD))
	if items := empty["items"].([]any); len(items) != 0 {
		t.Fatalf("empty conversation items = %v, want []", empty["items"])
	}
	if next, _ := empty["next"].(string); next != "" {
		t.Fatalf("empty conversation next = %q, want absent", next)
	}
}

// TestContentBroadcastPaginationG41 covers private.yaml#getBroadcasts:
// received 未读优先 + created_at DESC、limit/cursor 分页、空收件箱、非法 scope 400，
// 以及 /api/content/unread-counts 的零值边界。
func TestContentBroadcastPaginationG41(t *testing.T) {
	s := newW5Stack(t)
	author := s.seedUser(t, "TEACHER", "群发分页教师", "w7t2_bc_author", nil).String()
	recipient := s.seedUser(t, "STUDENT", "群发接收者", "w7t2_bc_recipient", nil).String()

	createBroadcast := func(title string) string {
		t.Helper()
		resp := s.doJSON(t, http.MethodPost, "/api/broadcasts", author, map[string]any{"title": title, "body": "正文"})
		requireStatus(t, resp, http.StatusAccepted)
		return decodeMap(t, resp)["id"].(string)
	}
	firstID := createBroadcast("第一封")
	secondID := createBroadcast("第二封")
	for _, id := range []string{firstID, secondID} {
		if err := s.Content.FanOut.Run(context.Background(), id); err != nil {
			t.Fatalf("fan out %s: %v", id, err)
		}
	}
	// 空收件箱用户必须在 fan-out 之后创建（作业给「执行时 ACTIVE」的用户投递）。
	emptyUser := s.seedUser(t, "STUDENT", "空收件箱", "w7t2_bc_empty", nil).String()

	// 首次读取：两封都未读 → created_at DESC（第二封在前）。
	page := decodeMap(t, s.get(t, "/api/broadcasts?limit=100", recipient))
	items, _ := page["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("received broadcasts = %v, want 2", page["items"])
	}
	if items[0].(map[string]any)["id"] != secondID || items[1].(map[string]any)["id"] != firstID {
		t.Fatalf("received order = %v, want [%s %s]", items, secondID, firstID)
	}

	// 标记第二封已读 → 未读优先：第一封排前，第二封 read_at 非 null。
	read := s.doJSON(t, http.MethodPatch, "/api/broadcasts/"+secondID+"/read", recipient, nil)
	requireStatus(t, read, http.StatusOK)
	reordered := decodeMap(t, s.get(t, "/api/broadcasts?limit=100", recipient))
	reorderedItems, _ := reordered["items"].([]any)
	if reorderedItems[0].(map[string]any)["id"] != firstID {
		t.Fatalf("unread-first order = %v, want first=%s", reorderedItems, firstID)
	}
	if reorderedItems[1].(map[string]any)["read_at"] == nil {
		t.Fatalf("read broadcast read_at = nil: %v", reorderedItems[1])
	}

	// limit=1 游标分页：两页拼起来恰好两封、无重复。
	collected := make([]string, 0, 2)
	path := "/api/broadcasts?limit=1"
	for pageNo := 0; pageNo < 4; pageNo++ {
		resp := s.get(t, path, recipient)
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
	if len(collected) != 2 || collected[0] != firstID || collected[1] != secondID {
		t.Fatalf("paged broadcasts = %v, want [%s %s]", collected, firstID, secondID)
	}

	// 空收件箱 + 未读红点零值 + 非法 scope。
	empty := decodeMap(t, s.get(t, "/api/broadcasts", emptyUser))
	if items := empty["items"].([]any); len(items) != 0 {
		t.Fatalf("empty inbox = %v, want []", empty["items"])
	}
	counts := decodeMap(t, s.get(t, "/api/content/unread-counts", emptyUser))
	if counts["messages"] != float64(0) || counts["broadcasts"] != float64(0) || counts["total"] != float64(0) {
		t.Fatalf("empty unread counts = %v, want all zero", counts)
	}
	requireProblem(t, s.get(t, "/api/broadcasts?scope=unknown", recipient), http.StatusBadRequest, "INVALID_ARGUMENT")
}

// TestExportDownloadRangeG21 covers private.yaml#getExportJobFile + 08 §2.15-3:
// 单区间 Range 206 + Content-Range、语法非法/多区间/越界一律 400 INVALID_ARGUMENT；
// ETag/Accept-Ranges 固定头。条件请求（If-None-Match → 304）见
// conditional_download_test.go。
func TestExportDownloadRangeG21(t *testing.T) {
	s := newW5Stack(t)
	studentID := "2202507021"
	student := s.seedUser(t, "STUDENT", "Range 学生", "w7t2_range_student", &studentID)
	userID := student.String()
	s.seedSubmission(t, student, "CODEFORCES", "1A", "Theatre Square", "AC", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))

	_, job := createExportJob(t, s, userID, map[string]any{"target_type": "USER", "format": "CSV"}, "w7t2-range-key-01")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	full := s.get(t, filePath(jobID), userID)
	requireStatus(t, full, http.StatusOK)
	etag := full.Header.Get("ETag")
	if !strings.HasPrefix(etag, "\"") || !strings.HasSuffix(etag, "\"") {
		t.Fatalf("ETag = %q, want quoted validator", etag)
	}
	requireHeader(t, full, "Accept-Ranges", "bytes")
	size := len(full.Body)
	if size < 20 {
		t.Fatalf("export file size = %d, want >= 20", size)
	}

	// 命中：bytes=0-9 → 206 + Content-Range + 前 10 字节。
	req := newRangeRequest(t, s, jobID, userID, "bytes=0-9")
	requireStatus(t, req, http.StatusPartialContent)
	requireHeader(t, req, "Content-Range", fmt.Sprintf("bytes 0-9/%d", size))
	if len(req.Body) != 10 || string(req.Body) != string(full.Body[:10]) {
		t.Fatalf("range body = %d bytes, want the first 10 bytes", len(req.Body))
	}
	// 开放区间 bytes=<start>- → 到文件末尾。
	req = newRangeRequest(t, s, jobID, userID, fmt.Sprintf("bytes=%d-", size-3))
	requireStatus(t, req, http.StatusPartialContent)
	requireHeader(t, req, "Content-Range", fmt.Sprintf("bytes %d-%d/%d", size-3, size-1, size))
	if string(req.Body) != string(full.Body[size-3:]) {
		t.Fatal("open-ended range body mismatch")
	}
	// 非法：语法、后缀区间、多区间、起点越界 → 400 INVALID_ARGUMENT。
	for _, raw := range []string{"bytes=abc", "bytes=-5", "bytes=0-1,3-4", fmt.Sprintf("bytes=%d-", size)} {
		resp := newRangeRequest(t, s, jobID, userID, raw)
		requireProblem(t, resp, http.StatusBadRequest, "INVALID_ARGUMENT")
	}
}

// newRangeRequest performs a GET with a single Range header.
func newRangeRequest(t *testing.T, s *w5Stack, jobID, userID, rawRange string) httpResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, filePath(jobID), nil)
	req.Header.Set("Range", rawRange)
	req.Header.Set("X-Test-User", userID)
	return s.serve(t, req)
}
