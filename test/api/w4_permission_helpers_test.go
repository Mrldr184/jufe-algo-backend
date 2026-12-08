package api_test

// W4-12 权限矩阵 HTTP 级（Lead 追加交付）。
//
// 真实二进制路由（cmd/server serve）+ 真 PostgreSQL + 真 scs 会话 + 真双提交 CSRF，
// 不使用 fake 中间件。4 角色（STUDENT / ASSISTANT / ADMIN / TEACHER）x TASK/TEAM 关键格。
// 契约来源：api/openapi/private.yaml（权限/状态码描述）+ 08 §0.1/§2.11/§2.12。
//
// 本文件只放夹具与请求助手；用例见 w4_permission_matrix_test.go / w4_permission_team_test.go。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/test/testutil"
)

const w4PermPassword = "w4-permission-pass-2026"

// w4PermUsers 是 4 角色 + 若干学生夹具的 user id。
type w4PermUsers struct {
	leader      string // STUDENT，班级 A + 选班 E1，团队 leader
	member      string // STUDENT，班级 A + 选班 E1
	other       string // STUDENT，班级 B + 选班 E2（无关学生）
	applicant   string // STUDENT，班级 B + 选班 E2（入队申请）
	kickee      string // STUDENT，班级 A + 选班 E1（被踢成员）
	teamCreator string // STUDENT，班级 B + 选班 E2（POST /api/teams 201）
	assistant   string // ASSISTANT，选班 E1
	teacher     string // TEACHER
	admin       string // ADMIN
}

// w4PermSession 保存一个角色的 Cookie jar 与 CSRF token（每用户只登录一次，避开 5r/m）。
type w4PermSession struct {
	userID string
	jar    http.CookieJar
	csrf   string
}

// w4PermFixture 是一套完整夹具：真实服务 + 一次性库 + 用户/班级/团队。
type w4PermFixture struct {
	st        *stack
	conn      *pgx.Conn
	users     w4PermUsers
	classA    string
	classB    string
	elective  string
	elective2 string

	leaderTeamID string
	sessions     map[string]w4PermSession
}

// newW4PermFixture 起真实服务、播种 4 角色与 2 个班级、创建 2 个团队。
func newW4PermFixture(t *testing.T) *w4PermFixture {
	t.Helper()
	_ = testutil.RequirePostgres(t, "W4 权限矩阵 HTTP")
	st, dsn := startServer(t)
	conn := testutil.Connect(t, dsn)

	f := &w4PermFixture{st: st, conn: conn, sessions: make(map[string]w4PermSession)}
	f.classA = uuid.NewString()
	f.classB = uuid.NewString()
	f.elective = uuid.NewString()
	f.elective2 = uuid.NewString()

	f.exec(t, "INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,'ADMIN','W4 行政班 A'), ($2::uuid,'ADMIN','W4 行政班 B'), ($3::uuid,'ELECTIVE','W4 选班 E1'), ($4::uuid,'ELECTIVE','W4 选班 E2')",
		f.classA, f.classB, f.elective, f.elective2)

	hash := computeArgonHash(t, w4PermPassword)
	insertUser := func(username, name, role, adminClass, electiveClass string) string {
		id := uuid.NewString()
		f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,$2,$3,$4,'ACTIVE',$5,now())",
			id, username, name, role, hash)
		f.exec(t, "INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid)",
			id, adminClass, electiveClass)
		return id
	}
	f.users = w4PermUsers{
		leader:      insertUser("w4_perm_leader", "W4 学生组长", "STUDENT", f.classA, f.elective),
		member:      insertUser("w4_perm_member", "W4 同班学生", "STUDENT", f.classA, f.elective),
		other:       insertUser("w4_perm_other", "W4 无关学生", "STUDENT", f.classB, f.elective2),
		applicant:   insertUser("w4_perm_applicant", "W4 申请人", "STUDENT", f.classB, f.elective2),
		kickee:      insertUser("w4_perm_kickee", "W4 被踢成员", "STUDENT", f.classA, f.elective),
		teamCreator: insertUser("w4_perm_teamcreator", "W4 建队学生", "STUDENT", f.classB, f.elective2),
		assistant:   insertUser("w4_perm_assistant", "W4 助教", "ASSISTANT", "", f.elective),
		teacher:     insertUser("w4_perm_teacher", "W4 教师", "TEACHER", "", ""),
		admin:       insertUser("w4_perm_admin", "W4 管理员", "ADMIN", "", ""),
	}

	// 每个角色只登录一次并缓存 jar/CSRF（登录限流 5r/m/账号）。
	for key, username := range map[string]string{
		"leader": "w4_perm_leader", "member": "w4_perm_member", "other": "w4_perm_other",
		"applicant": "w4_perm_applicant", "kickee": "w4_perm_kickee", "teamCreator": "w4_perm_teamcreator",
		"assistant": "w4_perm_assistant", "teacher": "w4_perm_teacher", "admin": "w4_perm_admin",
	} {
		st.resetCookies(t)
		csrf, _ := st.loginAs(t, username, w4PermPassword)
		f.sessions[key] = w4PermSession{userID: f.userID(key), jar: st.client.Jar, csrf: csrf}
	}

	f.leaderTeamID = f.createTeam(t, "leader", "W4 Alpha")
	f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER')",
		f.leaderTeamID, f.users.kickee)

	return f
}

func (f *w4PermFixture) userID(key string) string {
	switch key {
	case "leader":
		return f.users.leader
	case "member":
		return f.users.member
	case "other":
		return f.users.other
	case "applicant":
		return f.users.applicant
	case "kickee":
		return f.users.kickee
	case "teamCreator":
		return f.users.teamCreator
	case "assistant":
		return f.users.assistant
	case "teacher":
		return f.users.teacher
	case "admin":
		return f.users.admin
	default:
		panic("unknown w4 permission user key " + key)
	}
}

func (f *w4PermFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.conn.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("fixture exec: %v (query: %s)", err, query)
	}
}

// doAs performs a request as a cached role session (correct CSRF).
func (f *w4PermFixture) doAs(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, session.csrf)
}

// doWithoutCSRF performs a write as a role but omits X-CSRF-Token.
func (f *w4PermFixture) doWithoutCSRF(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session := f.sessions[key]
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, "")
}

// doAnonymous performs a request with a clean cookie jar. The OpenAPI CsrfToken
// parameter is declared required, so a non-empty placeholder is sent: the CSRF
// middleware lets anonymous requests through (no session token to compare) and
// the request reaches the auth layer, which returns 401.
func (f *w4PermFixture) doAnonymous(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	f.st.useJar(jar)
	return f.st.do(t, method, path, body, "anonymous-request")
}

// doWithBadCSRF performs a write as a role with a present-but-wrong token.
func (f *w4PermFixture) doWithBadCSRF(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session := f.sessions[key]
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, "wrong-csrf-token")
}

// createTeam creates a team as the given role and returns its id.
func (f *w4PermFixture) createTeam(t *testing.T, key, name string) string {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodPost, "/api/teams", map[string]any{"name": name})
	requireW4Status(t, resp, payload, http.StatusCreated)
	var team struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload, &team); err != nil || team.ID == "" {
		t.Fatalf("decode created team: %v (%s)", err, payload)
	}
	return team.ID
}

// createTask creates a task as key and returns its id plus item ids by type.
func (f *w4PermFixture) createTask(t *testing.T, key, title string, targets, items []map[string]any) (string, map[string]string) {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodPost, "/api/tasks", map[string]any{
		"title": title, "start_at": "2026-03-02T00:00:00Z", "due_at": "2026-03-09T00:00:00Z",
		"targets": targets, "items": items,
	})
	requireW4Status(t, resp, payload, http.StatusCreated)
	if location := resp.Header.Get("Location"); location == "" {
		t.Fatalf("POST /api/tasks must return Location; headers=%v", resp.Header)
	}
	var task struct {
		ID    string `json:"id"`
		Items []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &task); err != nil || task.ID == "" {
		t.Fatalf("decode created task: %v (%s)", err, payload)
	}
	itemsByType := make(map[string]string, len(task.Items))
	for _, item := range task.Items {
		itemsByType[item.Type] = item.ID
	}
	return task.ID, itemsByType
}

func w4ProblemItem() map[string]any {
	return map[string]any{"type": "PROBLEM", "platform": "CODEFORCES", "problem_key": "1-A"}
}

func w4ManualItem() map[string]any {
	return map[string]any{"type": "MANUAL", "manual_title": "W4 签到"}
}

func w4ClassTarget(classID string) map[string]any {
	return map[string]any{"type": "CLASS", "target_id": classID}
}

func w4UserTarget(userID string) map[string]any {
	return map[string]any{"type": "USER", "target_id": userID}
}

// requireW4Status asserts an exact status and prints the body on mismatch.
func requireW4Status(t *testing.T, resp *http.Response, payload []byte, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, want, payload)
	}
}

// requireW4Problem asserts status + problem code.
func requireW4Problem(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode string) {
	t.Helper()
	requireW4Status(t, resp, payload, wantStatus)
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json; body=%s", ct, payload)
	}
	var problemBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload, &problemBody); err != nil {
		t.Fatalf("decode problem: %v (%s)", err, payload)
	}
	if problemBody.Code != wantCode {
		t.Fatalf("problem code = %q, want %q; body=%s", problemBody.Code, wantCode, payload)
	}
}

// decodeW4ID decodes {"id": ...} from a team/application/task response.
func decodeW4ID(t *testing.T, payload []byte) string {
	t.Helper()
	var row struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload, &row); err != nil || row.ID == "" {
		t.Fatalf("decode id: %v (%s)", err, payload)
	}
	return row.ID
}
