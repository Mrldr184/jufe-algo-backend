//go:build integration

package e2e_test

// W5-14 后端真栈 e2e：三条业务链路跑在真实组合根上（真 migrate + 真 PG + 真
// serve 子进程 + 真 River worker + 真 scs 会话/CSRF/problem+json）。
//
// 注意：CultureArticleDetail 在 private.yaml 用 allOf 组合列表项（additionalProperties:
// false）+ 详情字段；严格的 OpenAPI 校验器会按 base 的 additionalProperties 拒绝
// content_md/liked/favorited。这是既有契约表达问题（W5-08 范围），本文件对文化
// 响应做字段级断言，契约 schema 校验保留给广播与导出（其结构可严格校验）。
//
// 链路①（08 §2.13）：学生投稿 PENDING → 教师审核发布 PUBLISHED → 学生点赞（幂等）
//   → 另一篇驳回 REJECTED → 作者编辑重投回 PENDING → 再审核发布
//   → 置顶 3 篇成功、第 4 篇 409 FAILED_PRECONDITION（全局限额）。
// 链路②（08 §2.14）：教师群发 202 → River 异步 fan-out 到全体 ACTIVE 用户
//   → 学生消息中心可见未读 → PATCH 已读 → 未读计数归零（重复已读幂等）。
// 链路③（08 §2.15）：学生创建 USER 导出 202 + Location/Retry-After → 幂等键重放同 job
//   → 轮询到 SUCCEEDED → 下载 200（BOM/表头/真实行/隐私红线）→ Range 206
//   → 非本人 404、未完成 409、过期 410。
//
// 前端渲染（Markdown/图片/列表视觉效果）不在本文件覆盖范围；本文件是 API 级
// 验收，UI 渲染与 Playwright 归 CI 前端任务。

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// JSON shapes used by this file (only the fields the assertions need)
// ---------------------------------------------------------------------------

type w5CultureArticle struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	Title        string  `json:"title"`
	ContentMD    string  `json:"content_md"`
	AuthorName   string  `json:"author_name"`
	Pinned       bool    `json:"pinned"`
	PublishedAt  *string `json:"published_at"`
	RejectReason *string `json:"reject_reason"`
	LikeCount    int     `json:"like_count"`
	Liked        bool    `json:"liked"`
}

type w5Broadcast struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	AuthorName string `json:"author_name"`
}

type w5BroadcastInbox struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	ReadAt *string `json:"read_at"`
}

type w5BroadcastsPage struct {
	Items []w5BroadcastInbox `json:"items"`
}

type w5UnreadCounts struct {
	Messages   int `json:"messages"`
	Broadcasts int `json:"broadcasts"`
	Total      int `json:"total"`
}

type w5BroadcastRead struct {
	BroadcastID string `json:"broadcast_id"`
	ReadAt      string `json:"read_at"`
}

type w5LikeState struct {
	Liked     bool `json:"liked"`
	LikeCount int  `json:"like_count"`
}

type w5ExportJob struct {
	ID            string  `json:"id"`
	TargetType    string  `json:"target_type"`
	TargetID      *string `json:"target_id"`
	Format        string  `json:"format"`
	PackageFormat string  `json:"package_format"`
	Status        string  `json:"status"`
	Rows          int64   `json:"rows"`
	Students      int     `json:"students"`
	Bytes         int64   `json:"bytes"`
	ErrorCode     *string `json:"error_code"`
	Downloadable  bool    `json:"downloadable"`
	ExpiresAt     *string `json:"expires_at"`
}

// requestWith is w4Client.request plus extra headers (Idempotency-Key / Range).
func (c *w4Client) requestWith(method, path string, body any, csrf string,
	headers map[string]string) (int, http.Header, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("[%s] marshal %s %s: %v", c.label, method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		c.t.Fatalf("[%s] build %s %s: %v", c.label, method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("[%s] %s %s: %v", c.label, method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("[%s] read %s %s: %v", c.label, method, path, err)
	}
	return resp.StatusCode, resp.Header, payload
}

func mustW5Status(t *testing.T, status int, headers http.Header, payload []byte, want int, what string) {
	t.Helper()
	if status != want {
		t.Fatalf("%s = %d, want %d; body=%s", what, status, want, payload)
	}
}

func w5IntHeader(t *testing.T, headers http.Header, name string) int {
	t.Helper()
	value := headers.Get(name)
	if value == "" {
		t.Fatalf("missing %s header", name)
	}
	parsed, err := time.ParseDuration(value + "s")
	if err != nil || parsed < 0 {
		t.Fatalf("%s = %q, want non-negative seconds", name, value)
	}
	return int(parsed.Seconds())
}

// w5WaitDeliveries polls content.broadcast_deliveries until the River fan-out
// reaches the expected count (the 202 response means "queued", 08 §2.14-4).
func w5WaitDeliveries(t *testing.T, conn *pgx.Conn, broadcastID string, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if got := w4DBCount(t, conn,
			"SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1::uuid", broadcastID); got == want {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("broadcast %s fan-out did not reach %d deliveries within 20s", broadcastID, want)
}

// w5WaitExport polls GET /api/export-jobs/{id} until the River worker reaches a
// terminal state (or fails loudly).
func w5WaitExport(t *testing.T, client *w4Client, jobID string) w5ExportJob {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last w5ExportJob
	for time.Now().Before(deadline) {
		status, headers, payload := client.request(http.MethodGet, "/api/export-jobs/"+jobID, nil, "")
		mustW5Status(t, status, headers, payload, http.StatusOK, "GET /api/export-jobs/{id}")
		assertW4Schema(t, "getExportJob", status, headers, payload)
		job := decodeW4JSON[w5ExportJob](t, payload)
		last = job
		switch job.Status {
		case "SUCCEEDED":
			return job
		case "FAILED":
			code := ""
			if job.ErrorCode != nil {
				code = *job.ErrorCode
			}
			t.Fatalf("export job failed: %s (%s)", job.Status, code)
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("export job %s did not finish within 30s; last=%+v", jobID, last)
	return last
}

// ---------------------------------------------------------------------------
// 链路①：文化投稿 → 审核 → 发布 → 点赞
// ---------------------------------------------------------------------------

func TestW5CultureChain(t *testing.T) {
	dsn, conn := newW4Database(t)
	seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	student := stack.newClient("culture-student")
	studentCSRF := student.login("w4_student_one", w4Password)
	teacher := stack.newClient("culture-teacher")
	teacherCSRF := teacher.login("w4_teacher", w4Password)

	// ---- 段 1：学生投稿 → 201 + PENDING（08 §2.13-1） -----------------------
	status, headers, payload := student.request(http.MethodPost, "/api/culture/articles", map[string]any{
		"category": "NOTE", "title": "W5 E2E 投稿", "content_md": "**算法心得**\n\n正文。",
	}, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusCreated, "POST /api/culture/articles (student)")
	first := decodeW4JSON[w5CultureArticle](t, payload)
	if first.Status != "PENDING" || first.PublishedAt != nil || first.RejectReason != nil {
		t.Fatalf("student submission = %+v, want PENDING without published_at/reject_reason", first)
	}
	if first.AuthorName != "W4 学生甲" || first.ContentMD == "" {
		t.Fatalf("submission author/content = %q/%q", first.AuthorName, first.ContentMD)
	}
	if location := headers.Get("Location"); location != "/api/culture/articles/"+first.ID {
		t.Fatalf("201 Location = %q, want the article path", location)
	}

	// ---- 段 2：教师审核发布 → PUBLISHED + published_at ----------------------
	status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+first.ID, map[string]any{
		"status": "PUBLISHED",
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH /api/culture/articles/{id} publish")
	published := decodeW4JSON[w5CultureArticle](t, payload)
	if published.Status != "PUBLISHED" || published.PublishedAt == nil || published.RejectReason != nil {
		t.Fatalf("published article = %+v, want PUBLISHED with published_at", published)
	}

	// ---- 段 3：点赞幂等（重复 PUT 计数不变）+ 详情回读 liked=true -----------
	status, headers, payload = student.request(http.MethodPut, "/api/culture/articles/"+first.ID+"/likes", nil, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PUT /api/culture/articles/{id}/likes")
	liked := decodeW4JSON[w5LikeState](t, payload)
	if !liked.Liked || liked.LikeCount != 1 {
		t.Fatalf("first like = %+v, want liked=true like_count=1", liked)
	}
	status, headers, payload = student.request(http.MethodPut, "/api/culture/articles/"+first.ID+"/likes", nil, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PUT like replay")
	if again := decodeW4JSON[w5LikeState](t, payload); !again.Liked || again.LikeCount != 1 {
		t.Fatalf("idempotent like = %+v, want like_count=1", again)
	}
	status, headers, payload = student.request(http.MethodGet, "/api/culture/articles/"+first.ID, nil, "")
	mustW5Status(t, status, headers, payload, http.StatusOK, "GET /api/culture/articles/{id}")
	detail := decodeW4JSON[w5CultureArticle](t, payload)
	if !detail.Liked || detail.LikeCount != 1 {
		t.Fatalf("article detail like state = %+v, want liked=true like_count=1", detail)
	}

	// ---- 段 4：第二篇驳回 → 作者编辑重投回 PENDING → 再发布 ----------------
	status, headers, payload = student.request(http.MethodPost, "/api/culture/articles", map[string]any{
		"category": "NOTE", "title": "W5 E2E 待驳回", "content_md": "第二篇正文。",
	}, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusCreated, "POST second article")
	second := decodeW4JSON[w5CultureArticle](t, payload)
	status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+second.ID, map[string]any{
		"status": "REJECTED", "reject_reason": "请补充题解细节",
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH reject article")
	rejected := decodeW4JSON[w5CultureArticle](t, payload)
	if rejected.Status != "REJECTED" || rejected.RejectReason == nil || *rejected.RejectReason != "请补充题解细节" {
		t.Fatalf("rejected article = %+v, want REJECTED with reason", rejected)
	}

	// 作者改内容 → 重新 PENDING、驳回理由清空、置顶清空（08 §2.13-1）。
	status, headers, payload = student.request(http.MethodPatch, "/api/culture/articles/"+second.ID, map[string]any{
		"title": "W5 E2E 重投标题", "content_md": "补充后的正文。",
	}, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH article (author resubmit)")
	resubmitted := decodeW4JSON[w5CultureArticle](t, payload)
	if resubmitted.Status != "PENDING" || resubmitted.RejectReason != nil || resubmitted.Pinned ||
		resubmitted.PublishedAt != nil {
		t.Fatalf("author resubmit = %+v, want PENDING with cleared reject_reason/pinned/published_at", resubmitted)
	}
	status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+second.ID, map[string]any{
		"status": "PUBLISHED",
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH publish resubmitted article")
	if again := decodeW4JSON[w5CultureArticle](t, payload); again.Status != "PUBLISHED" {
		t.Fatalf("resubmitted article status = %s, want PUBLISHED", again.Status)
	}

	// ---- 段 5：教师直接发布 2 篇 → 置顶 3 篇后第 4 篇 409 -------------------
	publishedIDs := []string{first.ID, second.ID}
	for i := 0; i < 2; i++ {
		status, headers, payload = teacher.request(http.MethodPost, "/api/culture/articles", map[string]any{
			"category": "NEWS", "title": "W5 E2E 置顶候选 " + string(rune('A'+i)), "content_md": "教师直接发布。",
		}, teacherCSRF)
		mustW5Status(t, status, headers, payload, http.StatusCreated, "POST staff direct article")
		direct := decodeW4JSON[w5CultureArticle](t, payload)
		if direct.Status != "PUBLISHED" {
			t.Fatalf("staff direct article status = %s, want PUBLISHED", direct.Status)
		}
		publishedIDs = append(publishedIDs, direct.ID)
	}
	for _, id := range publishedIDs[:3] {
		status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+id, map[string]any{
			"pinned": true,
		}, teacherCSRF)
		mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH pin article")
		if pinned := decodeW4JSON[w5CultureArticle](t, payload); !pinned.Pinned {
			t.Fatalf("article %s pinned = false, want true", id)
		}
	}
	w4RequireProblem(t, teacher, http.MethodPatch, "/api/culture/articles/"+publishedIDs[3],
		map[string]any{"pinned": true}, teacherCSRF, http.StatusConflict, "FAILED_PRECONDITION")
	// 取消一篇置顶后第 4 篇可以置顶（限额可恢复）。
	status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+publishedIDs[0], map[string]any{
		"pinned": false,
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH unpin article")
	status, headers, payload = teacher.request(http.MethodPatch, "/api/culture/articles/"+publishedIDs[3], map[string]any{
		"pinned": true,
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH pin after unpin")
}

// ---------------------------------------------------------------------------
// 链路②：群发 → River fan-out → 消息中心 → 已读
// ---------------------------------------------------------------------------

func TestW5BroadcastChain(t *testing.T) {
	dsn, conn := newW4Database(t)
	seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	teacher := stack.newClient("broadcast-teacher")
	teacherCSRF := teacher.login("w4_teacher", w4Password)
	student := stack.newClient("broadcast-student")
	studentCSRF := student.login("w4_student_one", w4Password)

	// 202 + Location + Retry-After（08 §2.14-3/4；投递是异步的）。
	status, headers, payload := teacher.request(http.MethodPost, "/api/broadcasts", map[string]any{
		"title": "W5 E2E 群发", "body": "全体 ACTIVE 可见。",
	}, teacherCSRF)
	mustW5Status(t, status, headers, payload, http.StatusAccepted, "POST /api/broadcasts")
	assertW4Schema(t, "postBroadcast", status, headers, payload)
	broadcast := decodeW4JSON[w5Broadcast](t, payload)
	if broadcast.Title != "W5 E2E 群发" || broadcast.AuthorName != "W4 教师" {
		t.Fatalf("broadcast = %+v", broadcast)
	}
	if location := headers.Get("Location"); location != "/api/broadcasts/"+broadcast.ID {
		t.Fatalf("202 Location = %q, want the broadcast path", location)
	}
	if seconds := w5IntHeader(t, headers, "Retry-After"); seconds < 0 {
		t.Fatalf("Retry-After = %d", seconds)
	}

	// fan-out 在作业执行时取 ACTIVE 用户；等 River worker 落完全部 delivery。
	activeUsers := w4DBCount(t, conn,
		"SELECT count(*) FROM iam.users WHERE status = 'ACTIVE' AND deleted_at IS NULL")
	if activeUsers == 0 {
		t.Fatal("fixture must have ACTIVE users")
	}
	w5WaitDeliveries(t, conn, broadcast.ID, activeUsers)
	if inserted := w4DBCount(t, conn,
		"SELECT count(*) FROM content.broadcast_deliveries WHERE broadcast_id = $1::uuid", broadcast.ID); inserted != activeUsers {
		t.Fatalf("deliveries = %d, want %d", inserted, activeUsers)
	}

	// 学生消息中心可见，未读。
	status, headers, payload = student.request(http.MethodGet, "/api/broadcasts", nil, "")
	mustW5Status(t, status, headers, payload, http.StatusOK, "GET /api/broadcasts")
	assertW4Schema(t, "getBroadcasts", status, headers, payload)
	inbox := decodeW4JSON[w5BroadcastsPage](t, payload)
	var row *w5BroadcastInbox
	for i := range inbox.Items {
		if inbox.Items[i].ID == broadcast.ID {
			row = &inbox.Items[i]
			break
		}
	}
	if row == nil || row.ReadAt != nil {
		t.Fatalf("broadcast inbox = %+v, want the new broadcast unread", inbox.Items)
	}

	status, headers, payload = student.request(http.MethodGet, "/api/content/unread-counts", nil, "")
	mustW5Status(t, status, headers, payload, http.StatusOK, "GET /api/content/unread-counts")
	assertW4Schema(t, "getContentUnreadCounts", status, headers, payload)
	unread := decodeW4JSON[w5UnreadCounts](t, payload)
	if unread.Broadcasts < 1 || unread.Total < 1 {
		t.Fatalf("unread counts = %+v, want at least one broadcast", unread)
	}

	// 已读：PATCH 返回 read_at；重复调用返回同一 read_at（幂等）。
	status, headers, payload = student.request(http.MethodPatch, "/api/broadcasts/"+broadcast.ID+"/read", nil, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH /api/broadcasts/{id}/read")
	assertW4Schema(t, "patchBroadcastRead", status, headers, payload)
	read := decodeW4JSON[w5BroadcastRead](t, payload)
	if read.BroadcastID != broadcast.ID || read.ReadAt == "" {
		t.Fatalf("broadcast read = %+v", read)
	}
	status, headers, payload = student.request(http.MethodPatch, "/api/broadcasts/"+broadcast.ID+"/read", nil, studentCSRF)
	mustW5Status(t, status, headers, payload, http.StatusOK, "PATCH broadcast read replay")
	if again := decodeW4JSON[w5BroadcastRead](t, payload); again.ReadAt != read.ReadAt {
		t.Fatalf("idempotent read changed read_at: %q -> %q", read.ReadAt, again.ReadAt)
	}

	status, headers, payload = student.request(http.MethodGet, "/api/content/unread-counts", nil, "")
	mustW5Status(t, status, headers, payload, http.StatusOK, "GET unread counts after read")
	if after := decodeW4JSON[w5UnreadCounts](t, payload); after.Broadcasts != 0 {
		t.Fatalf("unread broadcasts after read = %d, want 0", after.Broadcasts)
	}
}

// ---------------------------------------------------------------------------
// 链路③：导出创建 202 → 轮询 SUCCEEDED → 下载 200/206 → 边界 404/409/410
// ---------------------------------------------------------------------------

func TestW5ExportChain(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	student := stack.newClient("export-student")
	studentCSRF := student.login("w4_student_one", w4Password)
	other := stack.newClient("export-other")
	other.login("w4_student_two", w4Password)

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w5-e2e-1", "1679-B", "AC", base)
	w4InsertSubmission(t, conn, fx.studentOne, "ATCODER", "w5-e2e-2", "abc372_c", "WRONG_ANSWER", base.Add(90*time.Minute))

	payload := map[string]any{"target_type": "USER", "format": "CSV"}
	status, headers, body := student.requestWith(http.MethodPost, "/api/export-jobs", payload, studentCSRF,
		map[string]string{"Idempotency-Key": "w5-e2e-export-0001"})
	mustW5Status(t, status, headers, body, http.StatusAccepted, "POST /api/export-jobs")
	assertW4Schema(t, "postExportJob", status, headers, body)
	jobs := decodeW4JSON[w5ExportJob](t, body)
	if jobs.Status != "QUEUED" || jobs.PackageFormat != "SINGLE_FILE" || jobs.TargetID != nil {
		t.Fatalf("created export = %+v, want QUEUED SINGLE_FILE target_id=null", jobs)
	}
	location := headers.Get("Location")
	if location != "/api/export-jobs/"+jobs.ID {
		t.Fatalf("202 Location = %q, want %q", location, "/api/export-jobs/"+jobs.ID)
	}
	if seconds := w5IntHeader(t, headers, "Retry-After"); seconds < 0 {
		t.Fatalf("Retry-After = %d", seconds)
	}

	// 幂等键重放：同一 job / 同 Location，不新建。
	status, headers, body = student.requestWith(http.MethodPost, "/api/export-jobs", payload, studentCSRF,
		map[string]string{"Idempotency-Key": "w5-e2e-export-0001"})
	mustW5Status(t, status, headers, body, http.StatusAccepted, "POST /api/export-jobs replay")
	replay := decodeW4JSON[w5ExportJob](t, body)
	if replay.ID != jobs.ID || headers.Get("Location") != location {
		t.Fatalf("idempotent replay = %s @ %q, want %s @ %q", replay.ID, headers.Get("Location"), jobs.ID, location)
	}

	finished := w5WaitExport(t, student, jobs.ID)
	if finished.Status != "SUCCEEDED" || !finished.Downloadable || finished.Rows != 2 || finished.Students != 1 ||
		finished.Bytes == 0 || finished.ExpiresAt == nil {
		t.Fatalf("finished export = %+v, want SUCCEEDED rows=2 students=1 downloadable", finished)
	}

	// 下载 200：字节/BOM/表头/行数/隐私红线/安全头。
	status, headers, body = student.request(http.MethodGet, "/api/export-jobs/"+jobs.ID+"/file", nil, "")
	mustW5Status(t, status, headers, body, http.StatusOK, "GET export file")
	if contentType := headers.Get("Content-Type"); contentType != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", contentType)
	}
	if headers.Get("Cache-Control") != "no-store" || headers.Get("X-Content-Type-Options") != "nosniff" ||
		headers.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("download security headers = %v", headers)
	}
	disposition := headers.Get("Content-Disposition")
	marker := "filename*=UTF-8''"
	index := strings.Index(disposition, marker)
	if index < 0 {
		t.Fatalf("Content-Disposition = %q, want RFC 5987 filename*", disposition)
	}
	decoded, err := url.PathUnescape(disposition[index+len(marker):])
	if err != nil {
		t.Fatalf("decode filename*: %v", err)
	}
	if decoded != "w4_student_one-W4 学生甲.csv" {
		t.Fatalf("download filename = %q", decoded)
	}
	if !bytes.HasPrefix(body, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("CSV missing UTF-8 BOM")
	}
	text := strings.TrimPrefix(string(body), string([]byte{0xef, 0xbb, 0xbf}))
	lines := strings.Split(text, "\n")
	if len(lines) != 4 || lines[len(lines)-1] != "" {
		t.Fatalf("CSV lines = %d (last=%q), want 3 lines + trailing LF", len(lines), lines[len(lines)-1])
	}
	if lines[0] != "提交时间,平台,题号,题名,题目链接,状态" {
		t.Fatalf("CSV header = %q", lines[0])
	}
	if !strings.Contains(lines[1], "2026-12-01 08:00:00") || !strings.Contains(lines[1], "https://codeforces.com/problemset/problem/1679/B") {
		t.Fatalf("first CSV row = %q", lines[1])
	}
	if strings.Contains(text, "W4 学生甲") || strings.Contains(text, "w4_student_one") {
		t.Fatal("privacy red line: name/username must stay out of the file body")
	}

	// Range 206：单区间，Content-Range 与总长一致。
	status, headers, ranged := student.requestWith(http.MethodGet, "/api/export-jobs/"+jobs.ID+"/file", nil, "",
		map[string]string{"Range": "bytes=0-9"})
	mustW5Status(t, status, headers, ranged, http.StatusPartialContent, "GET export file (Range)")
	if got := headers.Get("Content-Range"); got != "bytes 0-9/"+itoa64(finished.Bytes) {
		t.Fatalf("Content-Range = %q, want bytes 0-9/%d", got, finished.Bytes)
	}
	if !bytes.Equal(ranged, body[:10]) {
		t.Fatal("range body is not the first 10 bytes")
	}

	// 非本人 / 不存在 → 404（不泄露存在性）。
	status, headers, body = other.request(http.MethodGet, "/api/export-jobs/"+jobs.ID+"/file", nil, "")
	mustW5Status(t, status, headers, body, http.StatusNotFound, "GET export file (non-owner)")
	status, headers, body = student.request(http.MethodGet, "/api/export-jobs/"+uuid.NewString()+"/file", nil, "")
	mustW5Status(t, status, headers, body, http.StatusNotFound, "GET export file (unknown id)")

	// 未完成 409：直接落一条 QUEUED 作业（状态夹具，接口仍走真实 handler）。
	queuedID := newW4UUID(t)
	w4Exec(t, conn, `INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status)
		VALUES ($1::uuid, $2::uuid, 'USER', 'CSV', 'SINGLE_FILE', 'QUEUED')`, queuedID, fx.studentOne)
	w4RequireProblem(t, student, http.MethodGet, "/api/export-jobs/"+queuedID+"/file",
		nil, "", http.StatusConflict, "FAILED_PRECONDITION")

	// 过期 410：把已完成作业的 expires_at 拨到过去。
	w4Exec(t, conn, `UPDATE export.export_jobs SET expires_at = now() - interval '1 hour' WHERE id = $1::uuid`, jobs.ID)
	status, headers, body = student.request(http.MethodGet, "/api/export-jobs/"+jobs.ID+"/file", nil, "")
	mustW5Status(t, status, headers, body, http.StatusGone, "GET export file (expired)")
	status, headers, body = student.request(http.MethodGet, "/api/export-jobs/"+jobs.ID, nil, "")
	mustW5Status(t, status, headers, body, http.StatusOK, "GET export job after expiry")
	if expired := decodeW4JSON[w5ExportJob](t, body); expired.Downloadable {
		t.Fatal("expired job must not be downloadable")
	}
}

// itoa64 renders an int64 for header comparisons.
func itoa64(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 20)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}
