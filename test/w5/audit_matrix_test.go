package w5_test

// W5-07 审计覆盖（CUL/CNT）：每个管理写恰好落一条 ops.operation_logs，且
// actor_id/actor_name/actor_role/request_id 是真实值、detail 只含 id/计数/枚举。
//
// 断言口径（W5-AUDIT-MATRIX §7.1 + 负责人裁决）：
//  1. 按 action + target_id 精确取行，行数必须恰好 1（重放/双写都会红）；
//  2. actor_id/actor_name/actor_role 用真实用户精确匹配，request_id 与本次请求
//     附带的 X-Request-ID 精确匹配（harness 模拟真实 RequestID 中间件）；
//  3. detail 用严格允许键集合校验（多一个键就失败），并额外拒绝 '@'。
//
// 自助写（学生投稿/编辑、点赞、私信、已读）有意不审计，不在本文件断言范围。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// operationLogRow is one fully decoded audit row.
type operationLogRow struct {
	ActorID   *string
	ActorName string
	ActorRole *string
	RequestID *string
	Detail    string
}

// operationLogs reads every row of one (action, target_id) in insertion order.
func (s *w5Stack) operationLogs(t *testing.T, action, targetID string) []operationLogRow {
	t.Helper()
	rows, err := s.Pool.Query(context.Background(), `
		SELECT actor_id::text, actor_name, actor_role, request_id, detail::text
		FROM ops.operation_logs
		WHERE action = $1 AND target_id = $2
		ORDER BY created_at, id`, action, targetID)
	if err != nil {
		t.Fatalf("query audit %s/%s: %v", action, targetID, err)
	}
	defer rows.Close()
	var out []operationLogRow
	for rows.Next() {
		var row operationLogRow
		if err := rows.Scan(&row.ActorID, &row.ActorName, &row.ActorRole, &row.RequestID, &row.Detail); err != nil {
			t.Fatalf("scan audit %s/%s: %v", action, targetID, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit %s/%s: %v", action, targetID, err)
	}
	return out
}

// singleOperationLog asserts exactly one row exists for (action, target_id).
func (s *w5Stack) singleOperationLog(t *testing.T, action, targetID string) operationLogRow {
	t.Helper()
	rows := s.operationLogs(t, action, targetID)
	if len(rows) != 1 {
		t.Fatalf("%s target=%s audit rows = %d, want exactly 1", action, targetID, len(rows))
	}
	return rows[0]
}

// requireAuditActor asserts attribution and the exact detail key set; request_id
// only has to be present (used where one action has multiple requests).
func requireAuditActor(t *testing.T, row operationLogRow, action, actorID, actorName, actorRole string, wantDetailKeys ...string) {
	t.Helper()
	if row.ActorID == nil || *row.ActorID != actorID {
		t.Fatalf("%s actor_id = %v, want %q", action, row.ActorID, actorID)
	}
	if row.ActorName != actorName {
		t.Fatalf("%s actor_name = %q, want %q", action, row.ActorName, actorName)
	}
	if row.ActorRole == nil || *row.ActorRole != actorRole {
		t.Fatalf("%s actor_role = %v, want %s", action, row.ActorRole, actorRole)
	}
	if row.RequestID == nil || *row.RequestID == "" {
		t.Fatalf("%s request_id = %v, want a request trace id", action, row.RequestID)
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("%s detail is not a JSON object: %v (%s)", action, err, row.Detail)
	}
	if len(detail) != len(wantDetailKeys) {
		t.Fatalf("%s detail keys = %s, want exactly %v", action, row.Detail, wantDetailKeys)
	}
	for _, key := range wantDetailKeys {
		if _, present := detail[key]; !present {
			t.Fatalf("%s detail missing key %q: %s", action, key, row.Detail)
		}
	}
	if strings.Contains(row.Detail, "@") {
		t.Fatalf("%s detail contains '@' (email/name leak): %s", action, row.Detail)
	}
	// Exact display-name values must not appear either: strict keys alone do not
	// stop a regression from putting a name under an allowed enum key.
	for _, pii := range []string{"教师甲", "学生乙", "公告教师"} {
		if strings.Contains(row.Detail, pii) {
			t.Fatalf("%s detail contains the exact user name %q: %s", action, pii, row.Detail)
		}
	}
}

// requireManagementAudit is requireAuditActor plus an exact request-trace match.
func requireManagementAudit(t *testing.T, row operationLogRow, action, actorID, actorName, actorRole, requestID string, wantDetailKeys ...string) {
	t.Helper()
	requireAuditActor(t, row, action, actorID, actorName, actorRole, wantDetailKeys...)
	if row.RequestID == nil || *row.RequestID != requestID {
		t.Fatalf("%s request_id = %v, want the request trace %q", action, row.RequestID, requestID)
	}
}

// TestW5AuditCulture covers matrix B1~B8 with real PostgreSQL rows.
func TestW5AuditCulture(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "教师甲", "cul_audit_teacher", nil).String()
	student := s.seedUser(t, "STUDENT", "学生乙", "cul_audit_student", nil).String()

	// B1 · POST /api/culture/articles（staff 直发）→ culture.article.publish_direct
	publishResp, article := createCultureArticle(t, s, teacher, "NEWS", "审计新闻", "# 正文")
	articleID := article["id"].(string)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.article.publish_direct", articleID),
		"culture.article.publish_direct", teacher, "教师甲", "TEACHER", publishResp.RequestID,
		"status", "category")

	// B2 · PATCH …/{id}（staff 审核）→ culture.article.review
	_, pending := createCultureArticle(t, s, student, "NOTE", "待审稿件", "# 待审")
	pendingID := pending["id"].(string)
	reviewResp := patchCulture(t, s, teacher, pendingID, map[string]any{"status": "PUBLISHED"})
	requireStatus(t, reviewResp, http.StatusOK)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.article.review", pendingID),
		"culture.article.review", teacher, "教师甲", "TEACHER", reviewResp.RequestID, "status")

	// B3 · PATCH …/{id}（staff 置顶/取消置顶）→ culture.article.pin / unpin
	pinResp := patchCulture(t, s, teacher, pendingID, map[string]any{"pinned": true})
	requireStatus(t, pinResp, http.StatusOK)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.article.pin", pendingID),
		"culture.article.pin", teacher, "教师甲", "TEACHER", pinResp.RequestID)
	unpinResp := patchCulture(t, s, teacher, pendingID, map[string]any{"pinned": false})
	requireStatus(t, unpinResp, http.StatusOK)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.article.unpin", pendingID),
		"culture.article.unpin", teacher, "教师甲", "TEACHER", unpinResp.RequestID)

	// B4 · DELETE …/{id}（staff 删除他人文章，硬删除）→ culture.article.delete
	deleteResp := deleteCultureArticle(t, s, teacher, pendingID, "待审稿件")
	requireStatus(t, deleteResp, http.StatusNoContent)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.article.delete", pendingID),
		"culture.article.delete", teacher, "教师甲", "TEACHER", deleteResp.RequestID,
		"status", "asset_ids", "had_honor_ref")

	// B5 · POST /api/culture/assets → culture.asset.upload
	assetResp := s.uploadFile(t, teacher, "audit.png", "image/png", pngBytes(t, 3, 2))
	requireStatus(t, assetResp, http.StatusCreated)
	assetID := decodeMap(t, assetResp)["id"].(string)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.asset.upload", assetID),
		"culture.asset.upload", teacher, "教师甲", "TEACHER", assetResp.RequestID, "mime", "size_bytes")

	// B6~B8 · 荣誉墙 create/update/delete
	honorResp := s.doJSON(t, http.MethodPost, "/api/culture/honors", teacher, map[string]any{
		"contest_name": "ICPC 省赛", "award_level": "金奖",
	})
	requireStatus(t, honorResp, http.StatusCreated)
	honorID := decodeMap(t, honorResp)["id"].(string)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.honor.create", honorID),
		"culture.honor.create", teacher, "教师甲", "TEACHER", honorResp.RequestID, "member_count")
	honorUpdate := s.doJSON(t, http.MethodPatch, "/api/culture/honors/"+honorID, teacher,
		map[string]any{"award_level": "银奖"})
	requireStatus(t, honorUpdate, http.StatusOK)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.honor.update", honorID),
		"culture.honor.update", teacher, "教师甲", "TEACHER", honorUpdate.RequestID)
	honorDelete := s.doJSON(t, http.MethodDelete, "/api/culture/honors/"+honorID, teacher, nil)
	requireStatus(t, honorDelete, http.StatusNoContent)
	requireManagementAudit(t, s.singleOperationLog(t, "culture.honor.delete", honorID),
		"culture.honor.delete", teacher, "教师甲", "TEACHER", honorDelete.RequestID)
}

// TestW5AuditContent covers matrix B9~B12 with real PostgreSQL rows.
func TestW5AuditContent(t *testing.T) {
	s := newW5Stack(t)
	teacher := s.seedUser(t, "TEACHER", "公告教师", "cnt_audit_teacher", nil).String()

	// B9 · POST /api/bulletins → content.bulletin.create
	createResp := s.doJSON(t, http.MethodPost, "/api/bulletins", teacher, map[string]any{
		"title": "审计公告", "content_md": "# 正文", "is_pinned": true,
	})
	requireStatus(t, createResp, http.StatusCreated)
	bulletinID := decodeMap(t, createResp)["id"].(string)
	requireManagementAudit(t, s.singleOperationLog(t, "content.bulletin.create", bulletinID),
		"content.bulletin.create", teacher, "公告教师", "TEACHER", createResp.RequestID, "title_length")

	// B10 · PATCH /api/bulletins/{id} → content.bulletin.update
	updateResp := s.doJSON(t, http.MethodPatch, "/api/bulletins/"+bulletinID, teacher,
		map[string]any{"title": "审计公告（改）"})
	requireStatus(t, updateResp, http.StatusOK)
	requireManagementAudit(t, s.singleOperationLog(t, "content.bulletin.update", bulletinID),
		"content.bulletin.update", teacher, "公告教师", "TEACHER", updateResp.RequestID, "title_length")

	// B11 · DELETE /api/bulletins/{id}（物理删除）→ content.bulletin.delete
	deleteResp := s.doJSON(t, http.MethodDelete, "/api/bulletins/"+bulletinID, teacher, nil)
	requireStatus(t, deleteResp, http.StatusNoContent)
	requireManagementAudit(t, s.singleOperationLog(t, "content.bulletin.delete", bulletinID),
		"content.bulletin.delete", teacher, "公告教师", "TEACHER", deleteResp.RequestID, "title_length")

	// B12 · POST /api/broadcasts → content.broadcast.send（消息中心产品下线，接口以
	// deprecated 过渡保留，审计口径不回收）。
	broadcastResp := s.doJSON(t, http.MethodPost, "/api/broadcasts", teacher, map[string]any{
		"title": "审计群发", "body": "# 正文",
	})
	requireStatus(t, broadcastResp, http.StatusAccepted)
	broadcastID := decodeMap(t, broadcastResp)["id"].(string)
	requireManagementAudit(t, s.singleOperationLog(t, "content.broadcast.send", broadcastID),
		"content.broadcast.send", teacher, "公告教师", "TEACHER", broadcastResp.RequestID, "title_length")
}
