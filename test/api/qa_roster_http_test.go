package api_test

// 名单核心 HTTP 契约（真实二进制 + 真 PG + 真会话/CSRF）。
// 期望来自 《用户与登录》、private.yaml/public.yaml 与错误码字典；
// 导入 201 不返回 Location（导入日志不提供单条读取），只校验 body 与计数。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// qaRosterUpload sends a roster import with an explicit source field.
func (f *permFixture) qaRosterUpload(t *testing.T, key, kind, source, fileName string, data []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", kind); err != nil {
		t.Fatalf("write kind: %v", err)
	}
	if source != "" {
		if err := writer.WriteField("source", source); err != nil {
			t.Fatalf("write source: %v", err)
		}
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf("form-data; name=\"file\"; filename=\"%s\"", fileName))
	header.Set("Content-Type", "application/octet-stream")
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return f.doMultipartAs(t, key, http.MethodPost, "/api/roster-imports", buf.Bytes(), writer.FormDataContentType())
}

// qaRosterUploadWithoutFile sends a multipart body with only the kind field.
func (f *permFixture) qaRosterUploadWithoutFile(t *testing.T, key, kind string) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", kind); err != nil {
		t.Fatalf("write kind: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return f.doMultipartAs(t, key, http.MethodPost, "/api/roster-imports", buf.Bytes(), writer.FormDataContentType())
}

func (f *permFixture) qaFailedLogCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(),
		"SELECT count(*) FROM org.roster_imports WHERE status='FAILED'").Scan(&n); err != nil {
		t.Fatalf("count FAILED logs: %v", err)
	}
	return n
}

func (f *permFixture) qaStudentCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(), "SELECT count(*) FROM org.students").Scan(&n); err != nil {
		t.Fatalf("count students: %v", err)
	}
	return n
}

// qaJWCWorkbook builds a minimal synthetic academic-affairs workbook.
func qaJWCWorkbook(t *testing.T, rows [][]any) []byte {
	t.Helper()
	book := excelize.NewFile()
	defer func() { _ = book.Close() }()
	sheet := book.GetSheetName(0)
	if err := book.SetSheetName(sheet, "班级名册"); err != nil {
		t.Fatalf("rename sheet: %v", err)
	}
	sheet = "班级名册"
	for rowIndex, row := range rows {
		for colIndex, value := range row {
			axis, err := excelize.CoordinatesToCellName(colIndex+1, rowIndex+1)
			if err != nil {
				t.Fatalf("cell name: %v", err)
			}
			if err := book.SetCellValue(sheet, axis, value); err != nil {
				t.Fatalf("set cell: %v", err)
			}
		}
	}
	buffer, err := book.WriteToBuffer()
	if err != nil {
		t.Fatalf("write workbook: %v", err)
	}
	return buffer.Bytes()
}

func qaAdminCSV(rows ...string) []byte {
	body := "学号,姓名,学院,专业,班级\n"
	for _, row := range rows {
		body += row + "\n"
	}
	return []byte(body)
}

func TestRosterHTTPContract(t *testing.T) {
	f := newPermFixture(t)

	good := qaAdminCSV("2205900001,甲,信息,计科,QA-HTTP-A", "2205900002,乙,信息,计科,QA-HTTP-A")
	resp, payload := f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http-good.csv", good)
	requireStatus(t, resp, payload, http.StatusCreated)
	var created struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		FileName     string `json:"file_name"`
		TotalRows    int    `json:"total_rows"`
		InsertedRows int    `json:"inserted_rows"`
		UpdatedRows  int    `json:"updated_rows"`
		Unchanged    int    `json:"unchanged_rows"`
		Status       string `json:"status"`
	}
	if err := json.Unmarshal(payload, &created); err != nil {
		t.Fatalf("decode import: %v (%s)", err, payload)
	}
	if created.Kind != "ADMIN" || created.FileName != "qa-http-good.csv" || created.Status != "SUCCEEDED" ||
		created.TotalRows != 2 || created.InsertedRows != 2 || created.UpdatedRows != 0 || created.Unchanged != 0 {
		t.Fatalf("import body = %+v", created)
	}
	// 不提供单条读取：201 不带 Location。
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("roster import 201 must not carry Location: %q", loc)
	}
	requireCount(t, "students", f.qaStudentCount(t), 2)

	// 同一文件重复导入：幂等，不 409。
	resp, payload = f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http-good.csv", good)
	requireStatus(t, resp, payload, http.StatusCreated)
	var again struct {
		Inserted  int `json:"inserted_rows"`
		Updated   int `json:"updated_rows"`
		Unchanged int `json:"unchanged_rows"`
	}
	if err := json.Unmarshal(payload, &again); err != nil {
		t.Fatalf("decode repeat: %v (%s)", err, payload)
	}
	if again.Inserted != 0 || again.Updated != 0 || again.Unchanged != 2 {
		t.Fatalf("repeat import = %+v, want 0/0/2", again)
	}

	// 导入失败边界：422 重复学号（留 FAILED 日志）、415/413/缺 file（不写日志）、0 字节（留日志）。
	dup := qaAdminCSV("2205900003,丙,信息,计科,QA-HTTP-A", "2205900003,丁,信息,计科,QA-HTTP-A")
	for _, tc := range []struct {
		name     string
		upload   func() (*http.Response, []byte)
		status   int
		code     string
		logDelta int
		contains []string
	}{
		{"duplicate student", func() (*http.Response, []byte) {
			return f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http-dup.csv", dup)
		}, http.StatusUnprocessableEntity, "UNPROCESSABLE", 1, []string{"qa-http-dup.csv", "第 3 行"}},
		{"unsupported extension", func() (*http.Response, []byte) {
			return f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http.txt", []byte("学号,姓名,班级\n2205900009,戊,QA-HTTP-A\n"))
		}, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", 0, nil},
		{"too large", func() (*http.Response, []byte) {
			return f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http-big.csv", bytes.Repeat([]byte("x"), 5*1024*1024+1))
		}, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", 0, nil},
		{"empty file", func() (*http.Response, []byte) {
			return f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-http-empty.csv", nil)
		}, http.StatusBadRequest, "INVALID_ARGUMENT", 1, nil},
		{"missing file field", func() (*http.Response, []byte) {
			return f.qaRosterUploadWithoutFile(t, "admin", "ADMIN")
		}, http.StatusBadRequest, "INVALID_ARGUMENT", 0, nil},
	} {
		failedBefore := f.qaFailedLogCount(t)
		resp, payload := tc.upload()
		requireProblem(t, resp, payload, tc.status, tc.code)
		for _, want := range tc.contains {
			if !strings.Contains(string(payload), want) {
				t.Fatalf("%s: 422 body must carry %q: %s", tc.name, want, payload)
			}
		}
		requireCount(t, tc.name+" FAILED logs", f.qaFailedLogCount(t)-failedBefore, tc.logDelta)
	}
	requireCount(t, "students after rejected imports", f.qaStudentCount(t), 2)

	// 列表：游标页对象六字段、无 total；kind/status 过滤；非法 limit/cursor 400。
	_, payload = f.call(t, "admin", http.MethodGet, "/api/roster-imports?kind=ADMIN&limit=2", nil, http.StatusOK, "")
	var page map[string]json.RawMessage
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode page: %v (%s)", err, payload)
	}
	for _, key := range []string{"items", "self", "first", "prev", "next", "last"} {
		if _, ok := page[key]; !ok {
			t.Fatalf("page missing %q: %s", key, payload)
		}
	}
	if _, ok := page["total"]; ok {
		t.Fatalf("page must not expose total: %s", payload)
	}
	_, payload = f.call(t, "admin", http.MethodGet, "/api/roster-imports?status=FAILED&limit=100", nil, http.StatusOK, "")
	var failedPage struct {
		Items []struct {
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &failedPage); err != nil {
		t.Fatalf("decode failed page: %v (%s)", err, payload)
	}
	if len(failedPage.Items) == 0 {
		t.Fatal("status=FAILED returned no items after a failed import")
	}
	for _, item := range failedPage.Items {
		if item.Status != "FAILED" {
			t.Fatalf("status filter leaked %q", item.Status)
		}
	}
	f.call(t, "admin", http.MethodGet, "/api/roster-imports?limit=101", nil, http.StatusBadRequest, "INVALID_ARGUMENT")
	f.call(t, "admin", http.MethodGet, "/api/roster-imports?cursor=not-base64", nil, http.StatusBadRequest, "INVALID_ARGUMENT")

	// 旧详情/提交接口返回 404/405 且为 problem+json。
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/api/roster-imports/" + created.ID},
		{http.MethodPatch, "/api/roster-imports/" + created.ID},
	} {
		resp, payload := f.doAs(t, "admin", probe.method, probe.path, map[string]any{"status": "COMMITTED"})
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 404/405; body=%s", probe.method, probe.path, resp.StatusCode, payload)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("%s %s Content-Type = %q, want problem+json", probe.method, probe.path, ct)
		}
	}

	// 权限：非管理员 403；无 CSRF 403；未登录 401。
	resp, payload = f.qaRosterUpload(t, "assistant", "ADMIN", "", "qa-http-perm.csv", good)
	requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.doWithoutCSRF(t, "admin", http.MethodPost, "/api/classes", map[string]any{"type": "ADMIN", "name": "QA-NO-CSRF"})
	requireProblem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
	f.call(t, "", http.MethodGet, "/api/roster-imports", nil, http.StatusUnauthorized, "UNAUTHENTICATED")
}

func TestClaimHTTPContract(t *testing.T) {
	f := newPermFixture(t)
	// 先由管理员导入一份名单，认领读取 org.students。
	roster := qaAdminCSV(
		"2205900001,甲,信息,计科,QA-CLAIM",
		"2205900002,乙,信息,计科,QA-CLAIM",
	)
	resp, payload := f.qaRosterUpload(t, "admin", "ADMIN", "", "qa-claim.csv", roster)
	requireStatus(t, resp, payload, http.StatusCreated)

	claim := func(studentID, name, username string) (*http.Response, []byte) {
		return f.doAnonymous(t, http.MethodPost, "/api/auth/claim-registrations", map[string]any{
			"student_id": studentID, "name": name, "username": username, "password": "password-2026",
		})
	}

	resp, payload = claim("2205900001", "甲", "qa_claim_ok")
	requireStatus(t, resp, payload, http.StatusCreated)
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("claim 201 must not carry Location: %q", loc)
	}
	if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("claim must not create a session: %v", cookies)
	}
	var createdUser struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Role     string `json:"role"`
	}
	if err := json.Unmarshal(payload, &createdUser); err != nil {
		t.Fatalf("decode claim: %v (%s)", err, payload)
	}
	if createdUser.Username != "qa_claim_ok" || createdUser.Name != "甲" || createdUser.Role != "STUDENT" {
		t.Fatalf("claim body = %+v", createdUser)
	}

	for _, tc := range []struct {
		name                       string
		studentID, userName, login string
		status                     int
		code                       string
	}{
		{"short student id", "0256853", "甲", "qa_claim_seven", http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"missing roster student", "2205909999", "无名", "qa_claim_missing", http.StatusNotFound, "NOT_FOUND"},
		{"wrong name", "2205900001", "错名", "qa_claim_wrong", http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		{"duplicate claim", "2205900001", "甲", "qa_claim_dup", http.StatusConflict, "ALREADY_EXISTS"},
		{"duplicate username", "2205900002", "乙", "qa_claim_ok", http.StatusConflict, "ALREADY_EXISTS"},
	} {
		resp, payload := claim(tc.studentID, tc.userName, tc.login)
		requireProblem(t, resp, payload, tc.status, tc.code)
	}
}

func TestClassHTTPContract(t *testing.T) {
	f := newPermFixture(t)

	createClass := func(name, classType string) string {
		_, payload := f.call(t, "admin", http.MethodPost, "/api/classes", map[string]any{"type": classType, "name": name}, http.StatusCreated, "")
		var body struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &body); err != nil || body.ID == "" {
			t.Fatalf("decode class: %v (%s)", err, payload)
		}
		return body.ID
	}

	classID := createClass("QA-HTTP-CLASS", "ADMIN")
	f.call(t, "admin", http.MethodPost, "/api/classes", map[string]any{"type": "ADMIN", "name": "QA-HTTP-CLASS"},
		http.StatusConflict, "ALREADY_EXISTS")

	// 归档：空班 204；重复归档幂等 204。
	f.call(t, "admin", http.MethodDelete, "/api/classes/"+classID, nil, http.StatusNoContent, "")
	f.call(t, "admin", http.MethodDelete, "/api/classes/"+classID, nil, http.StatusNoContent, "")
	// 同名重建恢复同一个班（《班级与名单》）。
	requireText(t, "restored class id", createClass("QA-HTTP-CLASS", "ADMIN"), classID)

	// 有未认领名单学生 → 归档 409 FAILED_PRECONDITION。
	busy := createClass("QA-HTTP-BUSY", "ADMIN")
	f.exec(t, "INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2205900009','学生',$1::uuid)", busy)
	f.call(t, "admin", http.MethodDelete, "/api/classes/"+busy, nil, http.StatusConflict, "FAILED_PRECONDITION")

	// 合并：迁移 students，moved_members 只数 memberships；重复/类型不同 409 FAILED_PRECONDITION。
	src := createClass("QA-HTTP-SRC", "ADMIN")
	dst := createClass("QA-HTTP-DST", "ADMIN")
	f.exec(t, "INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2205900010','学生2',$1::uuid)", src)
	_, payload := f.call(t, "admin", http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": src, "target_class_id": dst}, http.StatusOK, "")
	var merged struct {
		MovedMembers int `json:"moved_members"`
	}
	if err := json.Unmarshal(payload, &merged); err != nil || merged.MovedMembers != 0 {
		t.Fatalf("merge response = %+v (%v); want moved_members=0 for an unclaimed student", merged, err)
	}
	var movedClass string
	if err := f.conn.QueryRow(context.Background(),
		"SELECT admin_class_id::text FROM org.students WHERE student_id='2205900010'").Scan(&movedClass); err != nil {
		t.Fatalf("read merged student: %v", err)
	}
	requireText(t, "student class after merge", movedClass, dst)
	f.call(t, "admin", http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": src, "target_class_id": dst}, http.StatusConflict, "FAILED_PRECONDITION")
	elective := createClass("QA-HTTP-ELECTIVE", "ELECTIVE")
	f.call(t, "admin", http.MethodPost, "/api/class-merges",
		map[string]any{"source_class_id": dst, "target_class_id": elective}, http.StatusConflict, "FAILED_PRECONDITION")
}

func TestRosterJWCImportHTTP(t *testing.T) {
	f := newPermFixture(t)
	// JWC 走 source 字段；同一份 xlsx 内容由 parser 用例生成，这里用模板 xlsx 的表头
	// 不足以证明来源选择，故上传一个同构的最小 xlsx。
	xlsx := qaJWCWorkbook(t, [][]any{
		{"学号/工号", "姓名", "院系", "专业", "班级"},
		{"0256853", "张三", "信息学院", "软件工程", "QA-JWC-261"},
	})
	resp, payload := f.qaRosterUpload(t, "admin", "ADMIN", "JWC", "qa-jwc.xlsx", xlsx)
	requireStatus(t, resp, payload, http.StatusCreated)
	var body struct {
		Source    string `json:"source"`
		TotalRows int    `json:"total_rows"`
		Inserted  int    `json:"inserted_rows"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.TotalRows != 1 || body.Inserted != 1 {
		t.Fatalf("JWC import = %+v (%s)", body, payload)
	}
	// 契约不存、不展示来源：响应里不应出现 source 字段。
	if strings.Contains(string(payload), "\"source\"") {
		t.Fatalf("import response must not expose source: %s", payload)
	}
	// csv+JWC → 415。
	resp, payload = f.qaRosterUpload(t, "admin", "ADMIN", "JWC", "qa-jwc.csv", []byte("学号,姓名,班级\n0256853,张三,X\n"))
	requireProblem(t, resp, payload, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE")
}
