package w5_test

// 内容域（CNT）独立测试：从 08 §2.14/§0.1、07 §3.9 与 private.yaml 的
// bulletins/conversations/broadcasts 段推导。覆盖公告必填与物理删除、私信
// pair 唯一与并发 get-or-create、非参与者 404、已读幂等、群发异步 fan-out。

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// TestContentBulletinValidation covers 08 §2.14-1 and private.yaml bulletins:
// content_md is mandatory (400), title is bounded (400), list hides the body,
// delete is physical and a repeat delete is 404, students cannot write.
func TestContentBulletinValidation(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "公告教师", "cnt_bul_teacher", nil).String()
	student := s.seedUser(t, "STUDENT", "公告学生", "cnt_bul_student", nil).String()

	// content_md 空白 → 400（07 §3.9 NOT NULL；08 §2.14-1 必填）。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": "标题", "content_md": "",
	}), http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": "标题", "content_md": "   \n\t ",
	}), http.StatusBadRequest, "INVALID_ARGUMENT")

	// title > 200 → 400。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": strings.Repeat("长", 201), "content_md": "正文",
	}), http.StatusBadRequest, "INVALID_ARGUMENT")

	// 学生无 bulletin.write → 403。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/bulletins", student, map[string]any{
		"title": "越权公告", "content_md": "正文",
	}), http.StatusForbidden, "PERMISSION_DENIED")

	// 合法创建 → 201 + Location，正文原样保存。
	created := s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": "2026 秋季赛通知", "content_md": "# 通知\n请准时参加", "is_pinned": true,
	})
	requireStatus(t, created, http.StatusCreated)
	bulletin := decodeMap(t, created)
	bulletinID := bulletin["id"].(string)
	if location := created.Header.Get("Location"); location != "/api/bulletins/"+bulletinID {
		t.Fatalf("Location = %q", location)
	}
	if bulletin["content_md"] != "# 通知\n请准时参加" {
		t.Fatalf("content_md = %v", bulletin["content_md"])
	}

	// 列表项不含 content_md；详情返回正文。
	list := s.get(t, "/api/bulletins", student)
	requireStatus(t, list, http.StatusOK)
	if strings.Contains(string(list.Body), "content_md") {
		t.Fatalf("bulletin list must not include content_md: %s", list.Body)
	}
	detail := decodeMap(t, s.get(t, "/api/bulletins/"+bulletinID, student))
	if detail["content_md"] == nil {
		t.Fatal("bulletin detail must include content_md")
	}

	// 空对象 PATCH → 400；空正文 PATCH → 400。
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/bulletins/"+bulletinID, teacher, map[string]any{}),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/bulletins/"+bulletinID, teacher, map[string]any{"content_md": ""}),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	// 物理删除 → 204；再次 DELETE → 404（private.yaml deleteBulletin）。
	requireStatus(t, s.doJSON(t, http.MethodDelete, "/api/bulletins/"+bulletinID, teacher, nil), http.StatusNoContent)
	if count := s.countRows(t, "SELECT count(*) FROM content.bulletins WHERE id = $1", bulletinID); count != 0 {
		t.Fatalf("bulletin row remains after delete: %d", count)
	}
	requireProblem(t, s.doJSON(t, http.MethodDelete, "/api/bulletins/"+bulletinID, teacher, nil),
		http.StatusNotFound, "NOT_FOUND")
}

// TestContentConversationPair covers 08 §2.14-2, 07 §3.9 and private.yaml
// conversations: normalized pair uniqueness (A→B and B→A are one conversation),
// concurrent get-or-create yields exactly one row, non-participants get 404,
// peer=self is 422, blank/oversized bodies are 422.
func TestContentConversationPair(t *testing.T) {
	s := newW5Stack(t)
	userA := s.seedUser(t, "STUDENT", "甲同学", "cnt_conv_a", nil)
	userB := s.seedUser(t, "STUDENT", "乙同学", "cnt_conv_b", nil)
	outsider := s.seedUser(t, "STUDENT", "丙同学", "cnt_conv_c", nil).String()

	created := s.doJSON(t, http.MethodPost, "/api/conversations", userA.String(), map[string]any{"peer_user_id": userB.String()})
	requireStatus(t, created, http.StatusCreated)
	conversation := decodeMap(t, created)
	conversationID := conversation["id"].(string)
	if location := created.Header.Get("Location"); location != "/api/conversations/"+conversationID {
		t.Fatalf("Location = %q", location)
	}

	// B→A 命中同一会话：200 且 id 不变（pair 规范化）。
	reverse := s.doJSON(t, http.MethodPost, "/api/conversations", userB.String(), map[string]any{"peer_user_id": userA.String()})
	requireStatus(t, reverse, http.StatusOK)
	if reverseID := decodeMap(t, reverse)["id"]; reverseID != conversationID {
		t.Fatalf("reverse pair conversation = %v, want %s", reverseID, conversationID)
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.conversations"); count != 1 {
		t.Fatalf("conversation rows = %d, want 1", count)
	}

	// 非参与者读消息/发消息/标已读 → 一律 404（不泄露存在性）。
	requireProblem(t, s.get(t, "/api/conversations/"+conversationID+"/messages", outsider),
		http.StatusNotFound, "NOT_FOUND")
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/conversations/"+conversationID+"/messages", outsider,
		map[string]any{"body": "窥探"}), http.StatusNotFound, "NOT_FOUND")
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/conversations/"+conversationID, outsider, nil),
		http.StatusNotFound, "NOT_FOUND")

	// peer=self → 422；peer 不存在 → 404。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/conversations", userA.String(),
		map[string]any{"peer_user_id": userA.String()}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/conversations", userA.String(),
		map[string]any{"peer_user_id": "01930000-0000-7000-8000-00000000dead"}),
		http.StatusNotFound, "NOT_FOUND")

	// 并发 get-or-create（A→B 与 B→A 同时）只产生一行会话。
	userD := s.seedUser(t, "STUDENT", "丁同学", "cnt_conv_d", nil)
	userE := s.seedUser(t, "STUDENT", "戊同学", "cnt_conv_e", nil)
	var wg sync.WaitGroup
	type result struct {
		status int
		id     string
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, pair := range [][2]string{{userD.String(), userE.String()}, {userE.String(), userD.String()}} {
		wg.Add(1)
		go func(caller, peer string) {
			defer wg.Done()
			<-start
			resp := s.doJSON(t, http.MethodPost, "/api/conversations", caller, map[string]any{"peer_user_id": peer})
			id, _ := decodeMap(t, resp)["id"].(string)
			results <- result{status: resp.Status, id: id}
		}(pair[0], pair[1])
	}
	close(start)
	wg.Wait()
	close(results)

	var firstID string
	for outcome := range results {
		if outcome.status != http.StatusOK && outcome.status != http.StatusCreated {
			t.Fatalf("concurrent get-or-create status = %d, want 200/201", outcome.status)
		}
		if firstID == "" {
			firstID = outcome.id
		} else if outcome.id != firstID {
			t.Fatalf("concurrent get-or-create returned different ids: %s vs %s", firstID, outcome.id)
		}
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.conversations WHERE (user_a_id = $1 AND user_b_id = $2) OR (user_a_id = $2 AND user_b_id = $1)",
		userD, userE); count != 1 {
		t.Fatalf("concurrent pair rows = %d, want 1", count)
	}

	// body 空白 → 422；>2000 字符 → 422。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/conversations/"+conversationID+"/messages", userA.String(),
		map[string]any{"body": "   "}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/conversations/"+conversationID+"/messages", userA.String(),
		map[string]any{"body": strings.Repeat("长", 2001)}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
}

// TestContentConversationRead covers 08 §2.14-2 read semantics: unread counts are
// receiver-scoped, marking read is idempotent, and the preview/summary are
// computed server-side.
func TestContentConversationRead(t *testing.T) {
	s := newW5Stack(t)
	userA := s.seedUser(t, "STUDENT", "发送者", "cnt_read_a", nil).String()
	userB := s.seedUser(t, "STUDENT", "接收者", "cnt_read_b", nil).String()

	conversation := decodeMap(t, s.doJSON(t, http.MethodPost, "/api/conversations", userA,
		map[string]any{"peer_user_id": userB}))
	conversationID := conversation["id"].(string)

	sent := s.doJSON(t, http.MethodPost, "/api/conversations/"+conversationID+"/messages", userA,
		map[string]any{"body": "  你好，同学  "})
	requireStatus(t, sent, http.StatusCreated)
	message := decodeMap(t, sent)
	if message["body"] != "你好，同学" {
		t.Fatalf("message body = %v, want trimmed", message["body"])
	}
	if message["sender_id"] != userA || message["receiver_id"] != userB {
		t.Fatalf("server-owned message parties = %v", message)
	}
	if location := sent.Header.Get("Location"); !strings.HasPrefix(location, "/api/conversations/"+conversationID+"/messages/") {
		t.Fatalf("message Location = %q", location)
	}

	// 未读数只统计 receiver=me：接收者 1，发送者 0。
	receiverCounts := decodeMap(t, s.get(t, "/api/content/unread-counts", userB))
	if receiverCounts["messages"] != float64(1) || receiverCounts["total"] != float64(1) {
		t.Fatalf("receiver unread counts = %v, want messages=1 total=1", receiverCounts)
	}
	senderCounts := decodeMap(t, s.get(t, "/api/content/unread-counts", userA))
	if senderCounts["messages"] != float64(0) {
		t.Fatalf("sender unread counts = %v, want messages=0", senderCounts)
	}

	// 会话列表：对端投影 + 预览 + 未读数。
	list := s.get(t, "/api/conversations", userB)
	requireStatus(t, list, http.StatusOK)
	listBody := decodeMap(t, list)
	items, _ := listBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("conversation list items = %v", listBody["items"])
	}
	row := items[0].(map[string]any)
	if row["peer_user_id"] != userA || row["unread_count"] != float64(1) || row["last_message_preview"] != "你好，同学" {
		t.Fatalf("conversation row = %v", row)
	}

	// 标已读：read=1 / unread_count=0；重复调用幂等（read=0）。
	read := s.doJSON(t, http.MethodPatch, "/api/conversations/"+conversationID, userB, nil)
	requireStatus(t, read, http.StatusOK)
	receipt := decodeMap(t, read)
	if receipt["read"] != float64(1) || receipt["unread_count"] != float64(0) {
		t.Fatalf("read receipt = %v, want read=1 unread=0", receipt)
	}
	repeat := s.doJSON(t, http.MethodPatch, "/api/conversations/"+conversationID, userB, nil)
	requireStatus(t, repeat, http.StatusOK)
	repeatReceipt := decodeMap(t, repeat)
	if repeatReceipt["read"] != float64(0) || repeatReceipt["unread_count"] != float64(0) {
		t.Fatalf("repeat read receipt = %v, want read=0 unread=0", repeatReceipt)
	}
	if counts := decodeMap(t, s.get(t, "/api/content/unread-counts", userB)); counts["messages"] != float64(0) {
		t.Fatalf("unread after read = %v, want 0", counts)
	}

	// 消息列表可见且 read_at 已更新。
	messages := s.get(t, "/api/conversations/"+conversationID+"/messages", userB)
	requireStatus(t, messages, http.StatusOK)
	if !strings.Contains(string(messages.Body), "你好，同学") {
		t.Fatalf("messages page missing body: %s", messages.Body)
	}
}

// TestContentBroadcastFanOut covers 08 §2.14-3 and private.yaml broadcasts:
// 202 + Location + Retry-After, asynchronous fan-out writes exactly one delivery
// per ACTIVE user (including the author), retries are idempotent, read is
// idempotent, and non-recipients / non-staff are rejected.
func TestContentBroadcastFanOut(t *testing.T) {
	s := newW5Stack(t)
	author := s.seedUser(t, "TEACHER", "群发教师", "cnt_bc_author", nil).String()
	activeA := s.seedUser(t, "STUDENT", "活跃甲", "cnt_bc_active_a", nil).String()
	activeB := s.seedUser(t, "STUDENT", "活跃乙", "cnt_bc_active_b", nil).String()
	inactive := uuidForTest(t)
	if err := s.insertUser(t, inactive, "STUDENT", "停用丙", "cnt_bc_inactive", nil, "DISABLED"); err != nil {
		t.Fatalf("seed inactive user: %v", err)
	}
	deleted := uuidForTest(t)
	if err := s.insertUser(t, deleted, "STUDENT", "注销丁", "cnt_bc_deleted", nil, "ACTIVE"); err != nil {
		t.Fatalf("seed deleted user: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(), "UPDATE iam.users SET deleted_at = now() WHERE id = $1", deleted); err != nil {
		t.Fatalf("soft delete: %v", err)
	}

	// 学生无 broadcast.send → 403。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/broadcasts", activeA,
		map[string]any{"title": "越权", "body": "正文"}), http.StatusForbidden, "PERMISSION_DENIED")

	created := s.doJSON(t, http.MethodPost, "/api/broadcasts", author,
		map[string]any{"title": "期末安排", "body": "# 请查看"})
	requireStatus(t, created, http.StatusAccepted)
	broadcast := decodeMap(t, created)
	broadcastID := broadcast["id"].(string)
	if location := created.Header.Get("Location"); location != "/api/broadcasts/"+broadcastID {
		t.Fatalf("Location = %q", location)
	}
	retryAfter := created.Header.Get("Retry-After")
	if seconds, err := strconv.Atoi(retryAfter); err != nil || seconds < 0 {
		t.Fatalf("Retry-After = %q, want non-negative integer seconds", retryAfter)
	}
	if enqueued := s.BroadcastEnqueuer.IDs(); len(enqueued) != 1 || enqueued[0].String() != broadcastID {
		t.Fatalf("enqueued fan-out = %v, want the new broadcast id", enqueued)
	}

	// 异步作业尚未执行时没有 delivery。
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries"); count != 0 {
		t.Fatalf("deliveries before fan-out = %d, want 0", count)
	}
	if err := s.Content.FanOut.Run(context.Background(), broadcastID); err != nil {
		t.Fatalf("fan-out: %v", err)
	}
	// 每位 ACTIVE（且未删除）用户恰好 1 条 delivery，含作者自己。
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1", broadcastID); count != 3 {
		t.Fatalf("deliveries after fan-out = %d, want 3 (author + 2 active students)", count)
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1 AND user_id = $2", broadcastID, author); count != 1 {
		t.Fatalf("author delivery = %d, want 1（08 §2.14-3 每位 ACTIVE 用户，含作者）", count)
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1 AND user_id = $2", broadcastID, inactive); count != 0 {
		t.Fatalf("DISABLED user delivery = %d, want 0", count)
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1 AND user_id = $2", broadcastID, deleted); count != 0 {
		t.Fatalf("deleted user delivery = %d, want 0", count)
	}

	// 重跑 fan-out 幂等（ON CONFLICT DO NOTHING）。
	if err := s.Content.FanOut.Run(context.Background(), broadcastID); err != nil {
		t.Fatalf("fan-out retry: %v", err)
	}
	if count := s.countRows(t, "SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1", broadcastID); count != 3 {
		t.Fatalf("deliveries after retry = %d, want 3 (idempotent)", count)
	}

	// 消息中心：received 行带 read_at=null，标已读幂等。
	inbox := s.get(t, "/api/broadcasts", activeA)
	requireStatus(t, inbox, http.StatusOK)
	inboxBody := decodeMap(t, inbox)
	items, _ := inboxBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("inbox items = %v, want 1", inboxBody["items"])
	}
	if row := items[0].(map[string]any); row["id"] != broadcastID || row["read_at"] != nil {
		t.Fatalf("inbox row = %v", row)
	}
	if counts := decodeMap(t, s.get(t, "/api/content/unread-counts", activeA)); counts["broadcasts"] != float64(1) {
		t.Fatalf("broadcast unread = %v, want 1", counts)
	}
	read := s.doJSON(t, http.MethodPatch, "/api/broadcasts/"+broadcastID+"/read", activeA, nil)
	requireStatus(t, read, http.StatusOK)
	firstReadAt := decodeMap(t, read)["read_at"]
	if firstReadAt == nil {
		t.Fatal("read_at = null after marking read")
	}
	repeat := s.doJSON(t, http.MethodPatch, "/api/broadcasts/"+broadcastID+"/read", activeA, nil)
	requireStatus(t, repeat, http.StatusOK)
	if repeatReadAt := decodeMap(t, repeat)["read_at"]; repeatReadAt != firstReadAt {
		t.Fatalf("repeat read_at = %v, want unchanged %v", repeatReadAt, firstReadAt)
	}
	if counts := decodeMap(t, s.get(t, "/api/content/unread-counts", activeA)); counts["broadcasts"] != float64(0) {
		t.Fatalf("broadcast unread after read = %v, want 0", counts)
	}

	// 没有投递行的用户标已读 → 404；学生 scope=sent → 403；staff scope=sent 可见。
	requireProblem(t, s.doJSON(t, http.MethodPatch, "/api/broadcasts/"+broadcastID+"/read", inactive.String(), nil),
		http.StatusNotFound, "NOT_FOUND")
	requireProblem(t, s.get(t, "/api/broadcasts?scope=sent", activeB),
		http.StatusForbidden, "PERMISSION_DENIED")
	sent := s.get(t, "/api/broadcasts?scope=sent", author)
	requireStatus(t, sent, http.StatusOK)
	if !strings.Contains(string(sent.Body), broadcastID) {
		t.Fatalf("staff sent scope missing broadcast: %s", sent.Body)
	}
}
