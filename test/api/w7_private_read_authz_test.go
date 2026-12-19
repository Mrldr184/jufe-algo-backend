package api_test

// W7-04 (P0) — private-route default login gate and per-endpoint read authorization.
//
// Spec sources: 《权限与可见性》 (role matrix), private.yaml root `security: sessionCookie`
// (every private operation requires a session), private.yaml operation summaries
// (roster/template = 管理员, class detail/members = staff, class list + bulletins/assets = 所有登录用户), and the
// W7-04 audit (S1: nine private GETs answered anonymously).
//
// Everything here is L3: a real binary, a real PostgreSQL database and real HTTP.
// Without JUFE_TEST_POSTGRES_DSN the tests skip through testutil.RequirePostgres.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

const (
	w7Password = "w7-private-read-2026"
	// The roster fixture below carries this identity; an anonymous response that
	// contains any of these literals is a P0 leak regardless of its status code.
	w7PIIStudentID = "2202599999"
	w7PIIName      = "W7敏感姓名"
	w7PIIClassName = "W7敏感班级"
	w7TestUUID     = "01930000-0000-7000-8000-000000000001"
)

// w7Operation is one method+path pair parsed from the private contract.
type w7Operation struct {
	method string
	path   string
}

// loadPrivateOperations reads every operation declared in api/openapi/private.yaml.
// Driving the anonymous sweep from the CONTRACT (instead of a hand-copied list) is
// what keeps "every registered private path" honest when operations are added.
func loadPrivateOperations(t *testing.T) []w7Operation {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(t), "api", "openapi", "private.yaml"))
	if err != nil {
		t.Fatalf("read private contract: %v", err)
	}
	pathPattern := regexp.MustCompile(`^  (/api/\S+):$`)
	methodPattern := regexp.MustCompile(`^    (get|post|put|patch|delete):$`)
	var ops []w7Operation
	current := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "components:") {
			break
		}
		if match := pathPattern.FindStringSubmatch(line); match != nil {
			current = match[1]
			continue
		}
		if match := methodPattern.FindStringSubmatch(line); match != nil {
			if current == "" {
				t.Fatalf("operation %s outside a path block", strings.ToUpper(match[1]))
			}
			ops = append(ops, w7Operation{method: strings.ToUpper(match[1]), path: current})
		}
	}
	if len(ops) < 90 {
		t.Fatalf("private contract parse produced %d operations, want >=90 (parser drift?)", len(ops))
	}
	return ops
}

// fillPathParams replaces every {param} with a syntactically valid UUID. The login
// gate runs before route decoding, so the value never reaches a handler.
func fillPathParams(path string) string {
	return regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, w7TestUUID)
}

// requireW7Problem asserts status + problem+json + code, returning the body.
func requireW7Problem(t *testing.T, label string, status int, contentType string, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("%s = %d, want %d; body=%s", label, status, wantStatus, body)
	}
	if contentType != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json", label, contentType)
	}
	var problemBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &problemBody); err != nil {
		t.Fatalf("%s body is not JSON: %v (%s)", label, err, body)
	}
	if problemBody.Code != wantCode {
		t.Fatalf("%s code = %q, want %q; body=%s", label, problemBody.Code, wantCode, body)
	}
}

// requireNoPII fails when a response body carries the roster fixture identity.
func requireNoPII(t *testing.T, label string, body []byte) {
	t.Helper()
	for _, literal := range []string{w7PIIStudentID, w7PIIName, w7PIIClassName} {
		if bytes.Contains(body, []byte(literal)) {
			t.Fatalf("%s leaked %q; body=%s", label, literal, body)
		}
	}
}

// seedW7User inserts an ACTIVE user that already changed its password, so the
// forced-password-change gateway cannot mask the role decision under test.
func seedW7User(t *testing.T, dsn, username, name, role string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at)
		VALUES (gen_random_uuid(), $1, $2, $3, 'ACTIVE', $4, now())
		RETURNING id::text`,
		username, name, role, computeArgonHash(t, w7Password)).Scan(&id); err != nil {
		t.Fatalf("seed user %q: %v", username, err)
	}
	return id
}

// seedW7RosterImport persists a FAILED import log whose error_message carries the PII
// fixture, proving the anonymous assertions run against real server data (the list is
// admin-only; a FAILED row is the only import surface that can contain student text).
func seedW7RosterImport(t *testing.T, dsn string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var adminID string
	if err := conn.QueryRow(context.Background(),
		`SELECT id::text FROM iam.users WHERE username = $1`, adminUsername).Scan(&adminID); err != nil {
		t.Fatalf("load seeded admin: %v", err)
	}
	message := fmt.Sprintf("文件 w7-secret-roster.xlsx：第 2 行：学号 %s（%s，%s）无法解析",
		w7PIIStudentID, w7PIIName, w7PIIClassName)
	var importID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.roster_imports
		  (id, kind, file_name, status, error_message, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'w7-secret-roster.xlsx', 'FAILED', $1, $2::uuid)
		RETURNING id::text`, message, adminID).Scan(&importID); err != nil {
		t.Fatalf("seed roster import: %v", err)
	}
	return importID
}

// seedW7Class inserts one ACTIVE administrative class.
func seedW7Class(t *testing.T, dsn string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.classes (id, type, name, college, major)
		VALUES (gen_random_uuid(), 'ADMIN', 'W7 测试班', '信息', '计科')
		RETURNING id::text`).Scan(&id); err != nil {
		t.Fatalf("seed class: %v", err)
	}
	return id
}

// loginFresh resets the client jar and logs in as username, returning the CSRF token.
func loginFresh(t *testing.T, st *stack, username string) string {
	t.Helper()
	st.resetCookies(t)
	csrf, mustChange := st.loginAs(t, username, w7Password)
	if mustChange {
		t.Fatalf("fixture user %q must not be in the forced-password-change state", username)
	}
	return csrf
}

// TestW7AnonymousPrivateOperationsAre401 sweeps EVERY operation in private.yaml
// anonymously and requires 401 UNAUTHENTICATED problem+json, then re-checks the nine
// audited endpoints against a roster batch that really contains PII.
func TestW7AnonymousPrivateOperationsAre401(t *testing.T) {
	testutil.RequirePostgres(t, "私有路由默认登录门（匿名 401 全量矩阵）")
	st, dsn := startServer(t)
	seedW7RosterImport(t, dsn)

	for _, op := range loadPrivateOperations(t) {
		path := fillPathParams(op.path)
		label := op.method + " " + path
		resp, body := st.do(t, op.method, path, nil, "")
		requireW7Problem(t, "anonymous "+label, resp.StatusCode, resp.Header.Get("Content-Type"), body,
			http.StatusUnauthorized, "UNAUTHENTICATED")
		requireNoPII(t, "anonymous "+label, body)
		if cookie := resp.Header.Get("Set-Cookie"); cookie != "" {
			t.Fatalf("anonymous %s must not mint a session cookie, got %q", label, cookie)
		}
	}

	// The nine audited endpoints, with the PII-bearing roster data present.
	leaked := []struct{ method, path string }{
		{http.MethodGet, "/api/classes"},
		{http.MethodGet, "/api/classes/" + w7TestUUID},
		{http.MethodGet, "/api/classes/" + w7TestUUID + "/members"},
		{http.MethodGet, "/api/roster-imports"},
		{http.MethodGet, "/api/roster-templates?kind=ADMIN"},
		{http.MethodGet, "/api/bulletins"},
		{http.MethodGet, "/api/bulletins/" + w7TestUUID},
		{http.MethodGet, "/api/culture/assets/" + w7TestUUID},
	}
	for _, endpoint := range leaked {
		label := "anonymous " + endpoint.method + " " + endpoint.path
		resp, body := st.do(t, endpoint.method, endpoint.path, nil, "")
		requireW7Problem(t, label, resp.StatusCode, resp.Header.Get("Content-Type"), body,
			http.StatusUnauthorized, "UNAUTHENTICATED")
		requireNoPII(t, label, body)
	}
	// A write regression: the platform chain must still reject anonymous unsafe
	// requests with the login gate (not pass them through to CSRF/version).
	for _, write := range []struct{ method, path string }{
		{http.MethodPost, "/api/classes"},
		{http.MethodPatch, "/api/classes/" + w7TestUUID},
		{http.MethodDelete, "/api/classes/" + w7TestUUID},
		{http.MethodPost, "/api/roster-imports"},
		{http.MethodPost, "/api/bulletins"},
		{http.MethodPost, "/api/culture/assets"},
	} {
		resp, body := st.do(t, write.method, write.path, nil, "")
		requireW7Problem(t, "anonymous "+write.method+" "+write.path, resp.StatusCode,
			resp.Header.Get("Content-Type"), body, http.StatusUnauthorized, "UNAUTHENTICATED")
	}
}

// TestW7RosterReadsAreAdminOnly pins the roster read authorization: the import log's
// error_message can carry student text, so STUDENT/ASSISTANT/TEACHER must get 403 and
// ADMIN must still receive the row (otherwise the fixture could silently be empty).
func TestW7RosterReadsAreAdminOnly(t *testing.T) {
	testutil.RequirePostgres(t, "名单读取仅管理员")
	st, dsn := startServer(t)
	seedW7RosterImport(t, dsn)
	paths := []string{
		"/api/roster-imports",
		"/api/roster-templates?kind=ADMIN",
	}

	for index, role := range []string{"STUDENT", "ASSISTANT", "TEACHER"} {
		username := fmt.Sprintf("w7_roster_%d", index)
		seedW7User(t, dsn, username, "名单用户"+role, role)
		loginFresh(t, st, username)
		for _, path := range paths {
			resp, body := st.do(t, http.MethodGet, path, nil, "")
			label := role + " GET " + path
			requireW7Problem(t, label, resp.StatusCode, resp.Header.Get("Content-Type"), body,
				http.StatusForbidden, "PERMISSION_DENIED")
			requireNoPII(t, label, body)
		}
	}

	st.resetCookies(t)
	st.unlockAdmin(t)
	resp, body := st.do(t, http.MethodGet, "/api/roster-imports", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ADMIN GET /api/roster-imports = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if !bytes.Contains(body, []byte(w7PIIStudentID)) || !bytes.Contains(body, []byte(w7PIIName)) {
		t.Fatalf("ADMIN list must expose the seeded error_message (fixture sanity), body=%s", body)
	}
	resp, body = st.do(t, http.MethodGet, "/api/roster-templates?kind=ADMIN", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ADMIN GET /api/roster-templates = %d, want 200; body=%s", resp.StatusCode, body)
	}
}

// TestW7ClassCatalogReadBoundaries pins the split class read surface: the list
// (GET /api/classes?status=ACTIVE) is readable by any logged-in user for the public
// overview, while class detail/members stay staff-only (TEACHER/ASSISTANT/ADMIN),
// so member details never follow the list. Students get 403 on detail/members even
// for an unknown id.
func TestW7ClassCatalogReadBoundaries(t *testing.T) {
	testutil.RequirePostgres(t, "班级目录列表登录可读，详情/成员限 staff")
	st, dsn := startServer(t)
	classID := seedW7Class(t, dsn)
	listPath := "/api/classes?status=ACTIVE"
	staffPaths := []string{
		listPath,
		"/api/classes/" + classID,
		"/api/classes/" + classID + "/members",
	}

	seedW7User(t, dsn, "w7_class_student", "班级学生", "STUDENT")
	loginFresh(t, st, "w7_class_student")
	resp, body := st.do(t, http.MethodGet, listPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("STUDENT GET %s = %d, want 200; body=%s", listPath, resp.StatusCode, body)
	}
	for _, path := range []string{
		"/api/classes/" + classID,
		"/api/classes/" + classID + "/members",
		"/api/classes/" + w7TestUUID,
		"/api/classes/" + w7TestUUID + "/members",
	} {
		resp, body = st.do(t, http.MethodGet, path, nil, "")
		label := "STUDENT GET " + path
		requireW7Problem(t, label, resp.StatusCode, resp.Header.Get("Content-Type"), body,
			http.StatusForbidden, "PERMISSION_DENIED")
	}

	for index, role := range []string{"TEACHER", "ASSISTANT"} {
		username := fmt.Sprintf("w7_class_staff_%d", index)
		seedW7User(t, dsn, username, "班级"+role, role)
		loginFresh(t, st, username)
		for _, path := range staffPaths {
			resp, body = st.do(t, http.MethodGet, path, nil, "")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s GET %s = %d, want 200; body=%s", role, path, resp.StatusCode, body)
			}
		}
	}

	st.resetCookies(t)
	st.unlockAdmin(t)
	for _, path := range staffPaths {
		resp, body = st.do(t, http.MethodGet, path, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("ADMIN GET %s = %d, want 200; body=%s", path, resp.StatusCode, body)
		}
	}
}

// TestW7BulletinsAndCultureAssetReadableByStudent pins the "any logged-in user"
// reads and re-checks that the login gate did not change the CSRF/forced-password
// chain (authenticated unsafe requests still need X-CSRF-Token).
func TestW7BulletinsAndCultureAssetReadableByStudent(t *testing.T) {
	testutil.RequirePostgres(t, "公告/图片任意登录用户可读 + CSRF 回归")
	st, dsn := startServer(t)
	csrf := st.unlockAdmin(t)

	// Authenticated write WITHOUT the CSRF token must still be 403 CSRF_FAILED: the
	// new login gate sits after CSRF, and it must not have bypassed it.
	resp, body := st.do(t, http.MethodPost, "/api/bulletins", map[string]any{
		"title": "W7 公告", "content_md": "# 正文",
	}, "")
	requireW7Problem(t, "admin POST /api/bulletins without CSRF", resp.StatusCode,
		resp.Header.Get("Content-Type"), body, http.StatusForbidden, "CSRF_FAILED")

	resp, body = st.do(t, http.MethodPost, "/api/bulletins", map[string]any{
		"title": "W7 公告", "content_md": "# 正文",
	}, csrf)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin POST /api/bulletins = %d, want 201; body=%s", resp.StatusCode, body)
	}
	var bulletin struct {
		Id string `json:"id"`
	}
	if err := json.Unmarshal(body, &bulletin); err != nil || bulletin.Id == "" {
		t.Fatalf("decode bulletin: %v (%s)", err, body)
	}

	assetID := uploadW7Asset(t, st, csrf)

	seedW7User(t, dsn, "w7_reader_student", "阅读学生", "STUDENT")
	loginFresh(t, st, "w7_reader_student")

	resp, body = st.do(t, http.MethodGet, "/api/bulletins", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("STUDENT GET /api/bulletins = %d, want 200; body=%s", resp.StatusCode, body)
	}
	resp, body = st.do(t, http.MethodGet, "/api/bulletins/"+bulletin.Id, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("STUDENT GET /api/bulletins/{id} = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var detail struct {
		ContentMd string `json:"content_md"`
	}
	if err := json.Unmarshal(body, &detail); err != nil || detail.ContentMd == "" {
		t.Fatalf("bulletin detail must carry content_md: %v (%s)", err, body)
	}

	resp, body = st.do(t, http.MethodGet, "/api/culture/assets/"+assetID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("STUDENT GET /api/culture/assets/{id} = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "image/png" {
		t.Fatalf("asset Content-Type = %q, want image/png", contentType)
	}
	if cache := resp.Header.Get("Cache-Control"); cache != "private, max-age=86400" {
		t.Fatalf("asset Cache-Control = %q, want private, max-age=86400", cache)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("asset X-Content-Type-Options = %q, want nosniff", nosniff)
	}
}

// uploadW7Asset uploads a 1x1 PNG as the authenticated admin and returns its id.
func uploadW7Asset(t *testing.T, st *stack, csrf string) string {
	t.Helper()
	imageBytes := w7PNG(t)
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="file"; filename="pixel.png"`)
	header.Set("Content-Type", "image/png")
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatalf("create multipart part: %v", err)
	}
	if _, err := part.Write(imageBytes); err != nil {
		t.Fatalf("write multipart part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	request, err := http.NewRequest(http.MethodPost, st.baseURL+"/api/culture/assets", &buffer)
	if err != nil {
		t.Fatalf("build upload request: %v", err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("X-CSRF-Token", csrf)
	resp, err := st.client.Do(request)
	if err != nil {
		t.Fatalf("upload asset: %v", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload asset = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	location := resp.Header.Get("Location")
	const prefix = "/api/culture/assets/"
	if !strings.HasPrefix(location, prefix) {
		t.Fatalf("upload Location = %q, want prefix %q", location, prefix)
	}
	return strings.TrimPrefix(location, prefix)
}

// w7PNG builds a valid 1x1 PNG (the asset pipeline decodes real bytes).
func w7PNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}
