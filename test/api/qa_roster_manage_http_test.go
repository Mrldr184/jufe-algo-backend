package api_test

// 独立验证（t5）· 名单管理四个端点的 HTTP 契约、权限、幂等与数据库后果。
//
// 真实二进制（cmd/server serve）+ 真 PostgreSQL + 真会话/CSRF。期望来源：
//   - private.yaml#getRosterStudents / putRosterStudent / deleteRosterStudent / postRosterClear；
//   - 08 §2.4（名单管理：DETACH / DELETE_ROWS / dry_run / 409 归档班 / 422 类型不符）；
//   - 08 §0.1（roster.read / roster.write 仅 ADMIN）、00 §5.1（problem+json、游标页六字段）。
//
// 本文件只放夹具与请求助手；用例见下半部分。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	"jufe-algo/test/contractkit"
)

// qaE2ESpec loads the merged OpenAPI document once per test process so real
// responses can be validated against the contract (L4 gate inside the e2e tier).
var qaE2ESpecState struct {
	once sync.Once
	doc  *openapi3.T
	err  error
}

func qaE2ESpec(t *testing.T) *openapi3.T {
	t.Helper()
	qaE2ESpecState.once.Do(func() {
		qaE2ESpecState.doc, qaE2ESpecState.err = contractkit.LoadSpec()
	})
	if qaE2ESpecState.err != nil {
		t.Fatalf("load OpenAPI contract: %v", qaE2ESpecState.err)
	}
	return qaE2ESpecState.doc
}

// qaRosterClearScope is private.yaml#RosterClearScope (响应回显的作用域).
type qaRosterClearScope struct {
	Kind    string  `json:"kind"`
	ClassID *string `json:"class_id"`
	Keyword *string `json:"keyword"`
}

// qaRosterClearResult mirrors private.yaml#RosterClearResult.
type qaRosterClearResult struct {
	Scope              qaRosterClearScope `json:"scope"`
	DryRun             bool               `json:"dry_run"`
	MatchedRows        int                `json:"matched_rows"`
	DetachedRows       int                `json:"detached_rows"`
	DeletedRows        int                `json:"deleted_rows"`
	MembershipsCleared int                `json:"memberships_cleared"`
	ClaimedRows        int                `json:"claimed_rows"`
}

// qaRosterAuditRow is one admin roster audit row.
type qaRosterAuditRow struct {
	ActorName string
	ActorRole string
	Detail    string
}

// qaRosterClass inserts one ACTIVE class and returns its id.
func (f *w4PermFixture) qaRosterClass(t *testing.T, classType, name string) string {
	t.Helper()
	id := uuid.NewString()
	f.exec(t, "INSERT INTO org.classes (id, type, name) VALUES ($1::uuid,$2,$3)", id, classType, name)
	return id
}

// qaRosterRow inserts one roster row (empty class id -> NULL).
func (f *w4PermFixture) qaRosterRow(t *testing.T, studentID, name, college, major, adminClass, electiveClass string) {
	t.Helper()
	f.exec(t, `INSERT INTO org.students (student_id, name, college, major, admin_class_id, elective_class_id)
VALUES ($1,$2,$3,$4,NULLIF($5,'')::uuid,NULLIF($6,'')::uuid)`,
		studentID, name, college, major, adminClass, electiveClass)
}

// qaRosterAccount creates the claimed account of one roster student and its
// membership projection; it returns the user id.
func (f *w4PermFixture) qaRosterAccount(t *testing.T, studentID, name, username, adminClass, electiveClass string) string {
	t.Helper()
	userID := uuid.NewString()
	f.exec(t, `INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at, student_id)
VALUES ($1::uuid,$2,$3,'STUDENT','ACTIVE',$4,now(),$5)`,
		userID, username, name, computeArgonHash(t, w4PermPassword), studentID)
	f.exec(t, `INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id)
VALUES ($1::uuid,NULLIF($2,'')::uuid,NULLIF($3,'')::uuid)`, userID, adminClass, electiveClass)
	return userID
}

// qaRosterImportLog inserts one historical import log row and returns its id.
func (f *w4PermFixture) qaRosterImportLog(t *testing.T, kind string) string {
	t.Helper()
	id := uuid.NewString()
	f.exec(t, `INSERT INTO org.roster_imports (id, kind, file_name, total_rows, inserted_rows, status, uploaded_by)
VALUES ($1::uuid,$2,'qa-roster.csv',3,3,'SUCCEEDED',$3::uuid)`, id, kind, f.users.admin)
	return id
}

// qaCount runs one scalar count.
func (f *w4PermFixture) qaCount(t *testing.T, query string, args ...any) int {
	t.Helper()
	var count int
	if err := f.conn.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return count
}

// qaNullable reads one nullable uuid column as a string (empty when NULL).
func (f *w4PermFixture) qaNullable(t *testing.T, query string, args ...any) string {
	t.Helper()
	var value *string
	if err := f.conn.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	if value == nil {
		return ""
	}
	return *value
}

// qaRosterAudits loads one action's rows for one target in insertion order.
func (f *w4PermFixture) qaRosterAudits(t *testing.T, action, targetID string) []qaRosterAuditRow {
	t.Helper()
	rows, err := f.conn.Query(context.Background(), `
SELECT actor_name, coalesce(actor_role,''), coalesce(detail::text,'')
FROM ops.operation_logs WHERE action = $1 AND target_id = $2
ORDER BY created_at, id`, action, targetID)
	if err != nil {
		t.Fatalf("query audit %s/%s: %v", action, targetID, err)
	}
	defer rows.Close()
	var out []qaRosterAuditRow
	for rows.Next() {
		var row qaRosterAuditRow
		if err := rows.Scan(&row.ActorName, &row.ActorRole, &row.Detail); err != nil {
			t.Fatalf("scan audit %s/%s: %v", action, targetID, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit %s/%s: %v", action, targetID, err)
	}
	return out
}

// qaRequireClearResult decodes a cleanup result and asserts the counts.
func qaRequireClearResult(t *testing.T, payload []byte, want qaRosterClearResult) qaRosterClearResult {
	t.Helper()
	var got qaRosterClearResult
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode RosterClearResult: %v (%s)", err, payload)
	}
	if got.Scope.Kind != want.Scope.Kind {
		t.Fatalf("scope.kind = %q, want %q", got.Scope.Kind, want.Scope.Kind)
	}
	if want.Scope.ClassID != nil {
		if got.Scope.ClassID == nil || *got.Scope.ClassID != *want.Scope.ClassID {
			t.Fatalf("scope.class_id = %v, want %q", got.Scope.ClassID, *want.Scope.ClassID)
		}
	}
	if got.DryRun != want.DryRun || got.MatchedRows != want.MatchedRows || got.DetachedRows != want.DetachedRows ||
		got.DeletedRows != want.DeletedRows || got.MembershipsCleared != want.MembershipsCleared ||
		got.ClaimedRows != want.ClaimedRows {
		t.Fatalf("clear result = %+v, want %+v", got, want)
	}
	return got
}

// TestQARosterClearHTTPBehavior covers permission, dry_run, DETACH / DELETE_ROWS,
// idempotency and the real database consequences of 08 §2.4.
func TestQARosterClearHTTPBehavior(t *testing.T) {
	f := newW4PermFixture(t)

	adminClass := f.qaRosterClass(t, "ADMIN", "QA-CLEAR-A")
	electiveClass := f.qaRosterClass(t, "ELECTIVE", "QA-CLEAR-E")
	// s1 两班都有；s2 只有行政班；s3 只有选课班。
	f.qaRosterRow(t, "2205910001", "甲一", "信息学院", "计科", adminClass, electiveClass)
	f.qaRosterRow(t, "2205910002", "乙二", "", "", adminClass, "")
	f.qaRosterRow(t, "2205910003", "丙三", "", "", "", electiveClass)
	// u1 = s1 的账号（两列）；u2 = s2 的账号（行政班）；u3 = 只有选课班归属的账号（名单行已被删）。
	u1 := f.qaRosterAccount(t, "2205910001", "甲一", "qa_clear_u1", adminClass, electiveClass)
	u2 := f.qaRosterAccount(t, "2205910002", "乙二", "qa_clear_u2", adminClass, "")
	f.exec(t, "INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid,NULL,$2::uuid)",
		uuid.NewString(), electiveClass)
	importLog := f.qaRosterImportLog(t, "ADMIN")
	usersBefore := f.qaCount(t, "SELECT count(*) FROM iam.users")
	classesBefore := f.qaCount(t, "SELECT count(*) FROM org.classes")

	// 权限：仅 ADMIN（08 §0.1 roster.write）。非管理员 403，未登录 401，缺 CSRF 403。
	// 作用域收窄到本用例的两个班：memberships_cleared 才是可控的确定值（否则会数到夹具用户的归属列）。
	clearBody := map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": adminClass}
	for _, role := range []string{"assistant", "teacher", "leader"} {
		resp, payload := f.doAs(t, role, http.MethodPost, "/api/roster-clear", clearBody)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	}
	resp, payload := f.doAnonymous(t, http.MethodPost, "/api/roster-clear", clearBody)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	resp, payload = f.doWithoutCSRF(t, "admin", http.MethodPost, "/api/roster-clear", clearBody)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
	// 浏览同样 ADMIN-only。
	resp, payload = f.doAs(t, "assistant", http.MethodGet, "/api/roster-students?limit=5", nil)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

	// dry_run：只统计不写库（名单、归属、审计都不动）。
	resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/roster-clear",
		map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": adminClass, "dry_run": true})
	requireW4Status(t, resp, payload, http.StatusOK)
	qaRequireClearResult(t, payload, qaRosterClearResult{
		Scope:  qaRosterClearScope{Kind: "ADMIN", ClassID: &adminClass},
		DryRun: true, MatchedRows: 2, DetachedRows: 1, DeletedRows: 1, MembershipsCleared: 2, ClaimedRows: 2,
	})
	if got := f.qaCount(t, "SELECT count(*) FROM org.students"); got != 3 {
		t.Fatalf("students after dry run = %d, want 3 (no write)", got)
	}
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", u1); got != adminClass {
		t.Fatalf("u1 admin class after dry run = %q, want %q", got, adminClass)
	}
	if rows := f.qaRosterAudits(t, "admin.roster.clear", adminClass); len(rows) != 0 {
		t.Fatalf("dry run wrote %d audit rows, want 0 (只统计不写库)", len(rows))
	}

	// 真执行 DETACH：s1 保留行并摘列；s2 只剩这一列 → 物理删除；s3 不在 ADMIN 作用域。
	resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/roster-clear", clearBody)
	requireW4Status(t, resp, payload, http.StatusOK)
	qaRequireClearResult(t, payload, qaRosterClearResult{
		Scope:       qaRosterClearScope{Kind: "ADMIN", ClassID: &adminClass},
		MatchedRows: 2, DetachedRows: 1, DeletedRows: 1, MembershipsCleared: 2, ClaimedRows: 2,
	})
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.students WHERE student_id='2205910001'"); got != "" {
		t.Fatalf("s1 admin class after DETACH = %q, want NULL", got)
	}
	if got := f.qaNullable(t, "SELECT elective_class_id::text FROM org.students WHERE student_id='2205910001'"); got != electiveClass {
		t.Fatalf("s1 elective class after DETACH = %q, want %q (other column untouched)", got, electiveClass)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM org.students WHERE student_id='2205910002'"); got != 0 {
		t.Fatalf("s2 still exists: a row without any class violates ck_students_has_class")
	}
	if got := f.qaNullable(t, "SELECT elective_class_id::text FROM org.students WHERE student_id='2205910003'"); got != electiveClass {
		t.Fatalf("s3 (elective-only) = %q, want untouched %q", got, electiveClass)
	}
	// memberships 行保留、只清对应列；账号不删。
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", u1); got != "" {
		t.Fatalf("u1 admin class = %q, want NULL", got)
	}
	if got := f.qaNullable(t, "SELECT elective_class_id::text FROM org.memberships WHERE user_id=$1::uuid", u1); got != electiveClass {
		t.Fatalf("u1 elective class = %q, want %q", got, electiveClass)
	}
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", u2); got != "" {
		t.Fatalf("u2 admin class = %q, want NULL", got)
	}
	// 班级 / 导入日志 / 账号：0 行改动（08 §2.4「破坏性边界」）。
	if got := f.qaCount(t, "SELECT count(*) FROM org.classes"); got != classesBefore {
		t.Fatalf("classes = %d, want %d (clear never creates, deletes or archives a class)", got, classesBefore)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM org.classes WHERE id IN ($1::uuid,$2::uuid) AND status='ACTIVE'",
		adminClass, electiveClass); got != 2 {
		t.Fatalf("cleared classes are no longer ACTIVE (%d/2)", got)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM org.roster_imports WHERE id=$1::uuid", importLog); got != 1 {
		t.Fatalf("import log row missing after clear")
	}
	if got := f.qaCount(t, "SELECT count(*) FROM iam.users"); got != usersBefore {
		t.Fatalf("iam.users = %d, want %d (accounts survive)", got, usersBefore)
	}
	// 一次请求一条审计，target=本次作用域（班级 id），detail 不含姓名。
	audits := f.qaRosterAudits(t, "admin.roster.clear", adminClass)
	if len(audits) != 1 {
		t.Fatalf("admin.roster.clear rows = %d, want 1", len(audits))
	}
	if audits[0].ActorRole != "ADMIN" || audits[0].ActorName == "" {
		t.Fatalf("audit attribution = %+v", audits[0])
	}
	if strings.Contains(audits[0].Detail, "甲一") || strings.Contains(audits[0].Detail, "乙二") {
		t.Fatalf("audit detail leaks a roster name: %s", audits[0].Detail)
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(audits[0].Detail), &detail); err != nil {
		t.Fatalf("audit detail is not JSON: %v", err)
	}
	for _, key := range []string{"kind", "mode", "dry_run", "matched", "detached", "deleted", "memberships_cleared", "claimed"} {
		if _, ok := detail[key]; !ok {
			t.Errorf("audit detail missing %q: %s", key, audits[0].Detail)
		}
	}

	// 幂等：重复调用 200 + 全 0，并再写一条审计（一次请求一条）。
	resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/roster-clear", clearBody)
	requireW4Status(t, resp, payload, http.StatusOK)
	qaRequireClearResult(t, payload, qaRosterClearResult{Scope: qaRosterClearScope{Kind: "ADMIN", ClassID: &adminClass}})
	if got := len(f.qaRosterAudits(t, "admin.roster.clear", adminClass)); got != 2 {
		t.Fatalf("cleanup audits = %d, want 2 (one per request)", got)
	}

	// DELETE_ROWS：选课班列上的 s1/s3 直接删行，已认领账号的 memberships 两列清空。
	resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/roster-clear",
		map[string]any{"kind": "ELECTIVE", "mode": "DELETE_ROWS"})
	requireW4Status(t, resp, payload, http.StatusOK)
	qaRequireClearResult(t, payload, qaRosterClearResult{
		Scope:       qaRosterClearScope{Kind: "ELECTIVE"},
		MatchedRows: 2, DetachedRows: 0, DeletedRows: 2, MembershipsCleared: 1, ClaimedRows: 1,
	})
	if got := f.qaCount(t, "SELECT count(*) FROM org.students"); got != 0 {
		t.Fatalf("students after DELETE_ROWS = %d, want 0", got)
	}
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", u1); got != "" {
		t.Fatalf("u1 admin class = %q, want NULL", got)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM iam.users WHERE id=$1::uuid", u1); got != 1 {
		t.Fatalf("u1 account deleted: accounts must survive a roster cleanup")
	}
}

// TestQARosterClearHTTPPreconditions covers the 400/404/409/422 boundary of 08 §2.4.
func TestQARosterClearHTTPPreconditions(t *testing.T) {
	f := newW4PermFixture(t)

	adminClass := f.qaRosterClass(t, "ADMIN", "QA-PRE-A")
	electiveClass := f.qaRosterClass(t, "ELECTIVE", "QA-PRE-E")
	archivedClass := f.qaRosterClass(t, "ADMIN", "QA-PRE-OLD")
	f.exec(t, "UPDATE org.classes SET status='ARCHIVED' WHERE id=$1::uuid", archivedClass)

	cases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"archived class", map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": archivedClass},
			http.StatusConflict, "FAILED_PRECONDITION"},
		{"unknown class", map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": uuid.NewString()},
			http.StatusNotFound, "NOT_FOUND"},
		{"kind/class mismatch", map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": electiveClass},
			http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		{"blank keyword", map[string]any{"kind": "ADMIN", "mode": "DETACH", "keyword": "   "},
			http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"unknown kind", map[string]any{"kind": "ALL", "mode": "DETACH"},
			http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"unknown mode", map[string]any{"kind": "ADMIN", "mode": "REPLACE"},
			http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"missing mode", map[string]any{"kind": "ADMIN"},
			http.StatusBadRequest, "INVALID_ARGUMENT"},
		{"undeclared member", map[string]any{"kind": "ADMIN", "mode": "DETACH", "scope": "ALL"},
			http.StatusBadRequest, "INVALID_ARGUMENT"},
	}
	for _, testCase := range cases {
		resp, payload := f.doAs(t, "admin", http.MethodPost, "/api/roster-clear", testCase.body)
		requireW4Problem(t, resp, payload, testCase.status, testCase.code)
	}
	// 被拒绝的请求零副作用、零审计。
	if got := f.qaCount(t, "SELECT count(*) FROM org.students"); got != 0 {
		t.Fatalf("students after rejected clears = %d, want 0", got)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM ops.operation_logs WHERE action='admin.roster.clear'"); got != 0 {
		t.Fatalf("rejected clears wrote %d audit rows, want 0", got)
	}
	// 归档班仍存在（409 是「状态不允许」，不是「不存在」）：直接查库确认它是 ARCHIVED。
	if got := f.qaNullable(t, "SELECT status FROM org.classes WHERE id=$1::uuid", archivedClass); got != "ARCHIVED" {
		t.Fatalf("archived class status = %q, want ARCHIVED", got)
	}
	// 同一作用域换成在办班：请求本身合法（200 + 全 0），证明拒绝来自数据而不是语法。
	resp, payload := f.doAs(t, "admin", http.MethodPost, "/api/roster-clear",
		map[string]any{"kind": "ADMIN", "mode": "DETACH", "class_id": adminClass})
	requireW4Status(t, resp, payload, http.StatusOK)
}

// TestQARosterStudentsBrowseHTTP covers the admin browse page (08 §2.4).
func TestQARosterStudentsBrowseHTTP(t *testing.T) {
	f := newW4PermFixture(t)
	doc := qaE2ESpec(t)

	adminClass := f.qaRosterClass(t, "ADMIN", "QA-LIST-A")
	electiveClass := f.qaRosterClass(t, "ELECTIVE", "QA-LIST-E")
	f.qaRosterRow(t, "2205920001", "甲一", "信息学院", "计科", adminClass, electiveClass)
	f.qaRosterRow(t, "2205920002", "乙二", "", "", adminClass, "")
	f.qaRosterRow(t, "2205920003", "丙三", "", "", "", electiveClass)
	f.qaRosterAccount(t, "2205920001", "甲一", "qa_list_u1", adminClass, electiveClass)

	resp, payload := f.doAs(t, "admin", http.MethodGet, "/api/roster-students?limit=20", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if err := contractkit.CheckResponse(doc, "getRosterStudents", http.StatusOK, resp.Header, payload); err != nil {
		t.Fatalf("real roster page violates the contract: %v", err)
	}
	if err := contractkit.CheckPage("getRosterStudents", payload); err != nil {
		t.Fatalf("real roster page violates the cursor page shape: %v", err)
	}
	var page struct {
		Items []struct {
			StudentID  string `json:"student_id"`
			Name       string `json:"name"`
			Claimed    bool   `json:"claimed"`
			AdminClass *struct {
				Name string `json:"name"`
			} `json:"admin_class"`
			ElectiveClass *struct {
				Name string `json:"name"`
			} `json:"elective_class"`
			Account *struct {
				Username string `json:"username"`
			} `json:"account"`
		} `json:"items"`
		Self string `json:"self"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode roster page: %v (%s)", err, payload)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(page.Items))
	}
	// 固定 student_id 升序（keyset）。
	for index, want := range []string{"2205920001", "2205920002", "2205920003"} {
		if page.Items[index].StudentID != want {
			t.Fatalf("items[%d] = %s, want %s (student_id ASC)", index, page.Items[index].StudentID, want)
		}
	}
	first := page.Items[0]
	if !first.Claimed || first.Account == nil || first.Account.Username != "qa_list_u1" {
		t.Fatalf("claimed projection = %+v, want claimed=true and the account username", first)
	}
	if first.AdminClass == nil || first.AdminClass.Name != "QA-LIST-A" || first.ElectiveClass == nil {
		t.Fatalf("class projection = %+v, want both class refs", first)
	}
	if page.Items[1].Claimed || page.Items[1].Account != nil {
		t.Fatalf("unclaimed projection = %+v, want claimed=false and account=null", page.Items[1])
	}

	// kind = 当前归属列：两班都有的学生两种筛选各出现一次。
	for _, probe := range []struct {
		query string
		want  int
	}{
		{"kind=ADMIN", 2}, {"kind=ELECTIVE", 2}, {"keyword=乙二", 1},
		{"keyword=2205920003", 1}, {"class_id=" + adminClass, 2}, {"class_id=" + electiveClass, 2},
	} {
		resp, payload := f.doAs(t, "admin", http.MethodGet, "/api/roster-students?"+probe.query, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		var filtered struct {
			Items []struct {
				StudentID string `json:"student_id"`
			} `json:"items"`
		}
		if err := json.Unmarshal(payload, &filtered); err != nil {
			t.Fatalf("%s: decode: %v", probe.query, err)
		}
		if len(filtered.Items) != probe.want {
			t.Fatalf("%s returned %d items, want %d (%s)", probe.query, len(filtered.Items), probe.want, payload)
		}
	}
	// keyword 是学号前缀或姓名包含：前缀不得命中别的学号。
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?keyword=22059200", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var prefixPage struct {
		Items []struct {
			StudentID string `json:"student_id"`
			Name      string `json:"name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &prefixPage); err != nil {
		t.Fatalf("decode prefix page: %v", err)
	}
	if len(prefixPage.Items) != 3 {
		t.Fatalf("prefix keyword matched %d rows, want 3", len(prefixPage.Items))
	}

	// 错误边界：班级缺失 404、类型不符 422、limit 越界 400、游标非法 400、空白 keyword 400。
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?class_id="+uuid.NewString(), nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?kind=ADMIN&class_id="+electiveClass, nil)
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?limit=101", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?cursor=not-base64", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-students?keyword=%20%20", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
}

// TestQARosterStudentEditAndDeleteHTTP covers PUT/DELETE one roster row (08 §2.4).
func TestQARosterStudentEditAndDeleteHTTP(t *testing.T) {
	f := newW4PermFixture(t)
	doc := qaE2ESpec(t)

	adminClass := f.qaRosterClass(t, "ADMIN", "QA-EDIT-A")
	electiveClass := f.qaRosterClass(t, "ELECTIVE", "QA-EDIT-E")
	archivedElective := f.qaRosterClass(t, "ELECTIVE", "QA-EDIT-OLD")
	f.exec(t, "UPDATE org.classes SET status='ARCHIVED' WHERE id=$1::uuid", archivedElective)
	f.qaRosterRow(t, "2205930001", "甲一", "", "", adminClass, "")
	f.qaRosterRow(t, "2205930002", "乙二", "", "", adminClass, "")
	claimedUser := f.qaRosterAccount(t, "2205930001", "甲一", "qa_edit_u1", adminClass, "")

	// 整行替换：姓名/学院/专业/两个班级列；已认领账号 memberships 重写、姓名同事务同步。
	body := map[string]any{
		"name": "甲一改", "college": "信息学院", "major": "软件工程",
		"admin_class_id": adminClass, "elective_class_id": electiveClass,
	}
	resp, payload := f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", body)
	requireW4Status(t, resp, payload, http.StatusOK)
	if err := contractkit.CheckResponse(doc, "putRosterStudent", http.StatusOK, resp.Header, payload); err != nil {
		t.Fatalf("real PUT response violates RosterStudent: %v", err)
	}
	var updated struct {
		StudentID string `json:"student_id"`
		Name      string `json:"name"`
		College   string `json:"college"`
		Major     string `json:"major"`
		Claimed   bool   `json:"claimed"`
	}
	if err := json.Unmarshal(payload, &updated); err != nil {
		t.Fatalf("decode PUT: %v (%s)", err, payload)
	}
	if updated.StudentID != "2205930001" || updated.Name != "甲一改" || updated.College != "信息学院" ||
		updated.Major != "软件工程" || !updated.Claimed {
		t.Fatalf("PUT body = %+v", updated)
	}
	if got := f.qaNullable(t, "SELECT name FROM iam.users WHERE id=$1::uuid", claimedUser); got != "甲一改" {
		t.Fatalf("iam.users.name = %q, want the roster name (名单是姓名的唯一来源)", got)
	}
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", claimedUser); got != adminClass {
		t.Fatalf("membership admin class = %q, want %q", got, adminClass)
	}
	if got := f.qaNullable(t, "SELECT elective_class_id::text FROM org.memberships WHERE user_id=$1::uuid", claimedUser); got != electiveClass {
		t.Fatalf("membership elective class = %q, want %q", got, electiveClass)
	}
	// 幂等：同一请求体重复提交结果不变（不会再造出第二行/第二个账号）。
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", body)
	requireW4Status(t, resp, payload, http.StatusOK)
	if got := f.qaCount(t, "SELECT count(*) FROM org.students WHERE student_id='2205930001'"); got != 1 {
		t.Fatalf("students rows = %d, want 1", got)
	}
	audits := f.qaRosterAudits(t, "admin.roster.student.update", "2205930001")
	if len(audits) != 2 {
		t.Fatalf("admin.roster.student.update rows = %d, want 2 (one per request)", len(audits))
	}
	if !strings.Contains(audits[0].Detail, "name") || !strings.Contains(audits[0].Detail, "name_synced") {
		t.Fatalf("update audit detail = %s, want changed fields and name_synced", audits[0].Detail)
	}

	// 校验边界：两列同 null 422、缺必填 400、学号字段 400、归档班 422、未知学号 404。
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", map[string]any{
		"name": "甲一改", "college": "", "major": "", "admin_class_id": nil, "elective_class_id": nil,
	})
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", map[string]any{
		"name": "甲一改", "college": "", "major": "", "elective_class_id": electiveClass,
	})
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", map[string]any{
		"name": "甲一改", "college": "", "major": "", "admin_class_id": adminClass,
		"elective_class_id": electiveClass, "student_id": "2205930002",
	})
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205930001", map[string]any{
		"name": "甲一改", "college": "", "major": "", "admin_class_id": adminClass,
		"elective_class_id": archivedElective,
	})
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	resp, payload = f.doAs(t, "admin", http.MethodPut, "/api/roster-students/2205939999", body)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.doAs(t, "assistant", http.MethodPut, "/api/roster-students/2205930001", body)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	// 失败请求不半写：姓名/归属保持上一轮成功编辑的结果。
	if got := f.qaNullable(t, "SELECT name FROM org.students WHERE student_id='2205930001'"); got != "甲一改" {
		t.Fatalf("roster name after rejected edits = %q, want 甲一改", got)
	}

	// 单行删除：未认领 204；已认领 204 且账号保留、memberships 两列清空。
	resp, payload = f.doAs(t, "admin", http.MethodDelete, "/api/roster-students/2205930002", nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	if len(payload) != 0 {
		t.Fatalf("DELETE 204 must have an empty body, got %q", payload)
	}
	if got := f.qaCount(t, "SELECT count(*) FROM org.students WHERE student_id='2205930002'"); got != 0 {
		t.Fatalf("unclaimed roster row still exists")
	}
	resp, payload = f.doAs(t, "admin", http.MethodDelete, "/api/roster-students/2205930002", nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")

	resp, payload = f.doAs(t, "admin", http.MethodDelete, "/api/roster-students/2205930001", nil)
	requireW4Status(t, resp, payload, http.StatusNoContent)
	if got := f.qaCount(t, "SELECT count(*) FROM org.students WHERE student_id='2205930001'"); got != 0 {
		t.Fatalf("claimed roster row still exists")
	}
	if got := f.qaCount(t, "SELECT count(*) FROM iam.users WHERE id=$1::uuid", claimedUser); got != 1 {
		t.Fatalf("claimed account deleted: 账号必须保留（08 §2.4）")
	}
	if got := f.qaNullable(t, "SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1::uuid", claimedUser); got != "" {
		t.Fatalf("membership admin class = %q, want NULL", got)
	}
	if got := f.qaNullable(t, "SELECT elective_class_id::text FROM org.memberships WHERE user_id=$1::uuid", claimedUser); got != "" {
		t.Fatalf("membership elective class = %q, want NULL", got)
	}
	if got := len(f.qaRosterAudits(t, "admin.roster.student.delete", "2205930001")); got != 1 {
		t.Fatalf("delete audit rows = %d, want 1", got)
	}
	resp, payload = f.doAs(t, "assistant", http.MethodDelete, "/api/roster-students/2205930001", nil)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
}
