package api_test

// 权限矩阵 HTTP 级。
//
// 真实二进制路由（cmd/server serve）+ 真 PostgreSQL + 真 scs 会话 + 真双提交 CSRF，
// 不使用 fake 中间件。4 角色（STUDENT / ASSISTANT / ADMIN / TEACHER）x TASK/TEAM 关键格。
// 契约来源：api/openapi/private.yaml（权限/状态码描述）+ 《权限与可见性》。
//
// 本文件只放夹具与请求助手；用例见 permission_tasks_http_test.go / permission_teams_http_test.go。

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

const permPassword = "permission-pass-2026"

// permUsers 是 4 角色 + 若干学生夹具的 user id。
type permUsers struct {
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

// permSession 保存一个角色的 Cookie jar 与 CSRF token（每用户只登录一次，测试更快）。
type permSession struct {
	userID string
	jar    http.CookieJar
	csrf   string
}

// permFixture 是一套完整夹具：真实服务 + 一次性库 + 用户/班级/团队。
type permFixture struct {
	st        *stack
	conn      *pgx.Conn
	users     permUsers
	classA    string
	classB    string
	elective  string
	elective2 string

	leaderTeamID string
	sessions     map[string]permSession
}

// newPermFixture 起真实服务、播种 4 角色与 2 个班级、创建 2 个团队。
func newPermFixture(t *testing.T) *permFixture {
	t.Helper()
	_ = testutil.RequirePostgres(t, "权限矩阵 HTTP")
	st, dsn := startServer(t)
	conn := testutil.Connect(t, dsn)

	f := &permFixture{st: st, conn: conn, sessions: make(map[string]permSession)}
	f.classA = uuid.NewString()
	f.classB = uuid.NewString()
	f.elective = uuid.NewString()
	f.elective2 = uuid.NewString()

	f.exec(t, "INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,'ADMIN','权限行政班 A'), ($2::uuid,'ADMIN','权限行政班 B'), ($3::uuid,'ELECTIVE','权限选班 E1'), ($4::uuid,'ELECTIVE','权限选班 E2')",
		f.classA, f.classB, f.elective, f.elective2)

	hash := cheapFixtureHash(t, permPassword)
	insertUser := func(username, name, role, adminClass, electiveClass string) string {
		id := uuid.NewString()
		f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,$2,$3,$4,'ACTIVE',$5,now())",
			id, username, name, role, hash)
		f.exec(t, "INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid)",
			id, adminClass, electiveClass)
		return id
	}
	f.users = permUsers{
		leader:      insertUser("perm_leader", "权限学生组长", "STUDENT", f.classA, f.elective),
		member:      insertUser("perm_member", "权限同班学生", "STUDENT", f.classA, f.elective),
		other:       insertUser("perm_other", "权限无关学生", "STUDENT", f.classB, f.elective2),
		applicant:   insertUser("perm_applicant", "权限申请人", "STUDENT", f.classB, f.elective2),
		kickee:      insertUser("perm_kickee", "权限被踢成员", "STUDENT", f.classA, f.elective),
		teamCreator: insertUser("perm_teamcreator", "权限建队学生", "STUDENT", f.classB, f.elective2),
		assistant:   insertUser("perm_assistant", "权限助教", "ASSISTANT", "", f.elective),
		teacher:     insertUser("perm_teacher", "权限教师", "TEACHER", "", ""),
		admin:       insertUser("perm_admin", "权限管理员", "ADMIN", "", ""),
	}

	// 每个角色登录一次并缓存 jar/CSRF（少重复登录，测试更快）。
	for key, username := range map[string]string{
		"leader": "perm_leader", "member": "perm_member", "other": "perm_other",
		"applicant": "perm_applicant", "kickee": "perm_kickee", "teamCreator": "perm_teamcreator",
		"assistant": "perm_assistant", "teacher": "perm_teacher", "admin": "perm_admin",
	} {
		st.resetCookies(t)
		csrf, _ := st.loginAs(t, username, permPassword)
		f.sessions[key] = permSession{userID: f.userID(key), jar: st.client.Jar, csrf: csrf}
	}

	f.leaderTeamID = f.createTeam(t, "leader", "Alpha 队")
	f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER')",
		f.leaderTeamID, f.users.kickee)

	return f
}

func (f *permFixture) userID(key string) string {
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
		panic("unknown permission user key " + key)
	}
}

func (f *permFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.conn.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("fixture exec: %v (query: %s)", err, query)
	}
}

// doAs performs a request as a cached role session (correct CSRF).
func (f *permFixture) doAs(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, session.csrf)
}

// doWithoutCSRF performs a write as a role but omits X-CSRF-Token.
func (f *permFixture) doWithoutCSRF(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session := f.sessions[key]
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, "")
}

// doAnonymous performs a request with a clean cookie jar. The OpenAPI CsrfToken
// parameter is declared required, so a non-empty placeholder is sent: the CSRF
// middleware lets anonymous requests through (no session token to compare) and
// the request reaches the auth layer, which returns 401.
func (f *permFixture) doAnonymous(t *testing.T, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	f.st.useJar(jar)
	return f.st.do(t, method, path, body, "anonymous-request")
}

// doWithBadCSRF performs a write as a role with a present-but-wrong token.
func (f *permFixture) doWithBadCSRF(t *testing.T, key, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	session := f.sessions[key]
	f.st.useJar(session.jar)
	return f.st.do(t, method, path, body, "wrong-csrf-token")
}

// createTeam creates a team as the given role and returns its id.
func (f *permFixture) createTeam(t *testing.T, key, name string) string {
	t.Helper()
	_, payload := f.call(t, key, http.MethodPost, "/api/teams", map[string]any{"name": name}, http.StatusCreated, "")
	var team struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload, &team); err != nil || team.ID == "" {
		t.Fatalf("decode created team: %v (%s)", err, payload)
	}
	return team.ID
}

// createTask creates a task as key and returns its id plus item ids by type.
func (f *permFixture) createTask(t *testing.T, key, title string, targets, items []map[string]any) (string, map[string]string) {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodPost, "/api/tasks", map[string]any{
		"title": title, "start_at": "2026-03-02T00:00:00Z", "due_at": "2026-03-09T00:00:00Z",
		"targets": targets, "items": items,
	})
	requireStatus(t, resp, payload, http.StatusCreated)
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

func taskProblemItem() map[string]any {
	return map[string]any{"type": "PROBLEM", "platform": "CODEFORCES", "problem_key": "1-A"}
}

func taskManualItem() map[string]any {
	return map[string]any{"type": "MANUAL", "manual_title": "权限签到"}
}

func taskClassTarget(classID string) map[string]any {
	return map[string]any{"type": "CLASS", "target_id": classID}
}

func taskUserTarget(userID string) map[string]any {
	return map[string]any{"type": "USER", "target_id": userID}
}

// call performs a request as actor (anonymous when empty) and asserts its
// status/code contract before returning the response.
func (f *permFixture) call(t *testing.T, actor, method, path string, body any, wantStatus int, wantCode string) (*http.Response, []byte) {
	t.Helper()
	var resp *http.Response
	var payload []byte
	if actor == "" {
		resp, payload = f.doAnonymous(t, method, path, body)
	} else {
		resp, payload = f.doAs(t, actor, method, path, body)
	}
	if wantCode == "" {
		requireStatus(t, resp, payload, wantStatus)
	} else {
		requireProblem(t, resp, payload, wantStatus, wantCode)
	}
	return resp, payload
}

// permCase is one role/route cell asserted by checkCases.
type permCase struct {
	name   string
	actor  string // empty means anonymous
	method string
	path   string
	body   any
	status int
	code   string // non-empty => problem+json with this code
}

// checkCases runs a table of permission cells, each as an isolated subtest.
func (f *permFixture) checkCases(t *testing.T, cases []permCase) {
	t.Helper()
	for _, tc := range cases {
		actor := tc.actor
		if actor == "" {
			actor = "anonymous"
		}
		name := tc.name
		if name == "" {
			name = actor + " " + tc.method + " " + tc.path
		}
		t.Run(name, func(t *testing.T) {
			f.call(t, tc.actor, tc.method, tc.path, tc.body, tc.status, tc.code)
		})
	}
}

// decodeID decodes {"id": ...} from a team/application/task response.
func decodeID(t *testing.T, payload []byte) string {
	t.Helper()
	var row struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(payload, &row); err != nil || row.ID == "" {
		t.Fatalf("decode id: %v (%s)", err, payload)
	}
	return row.ID
}
