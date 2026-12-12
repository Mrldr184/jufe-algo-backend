package app

// 独立验证（t5）· 名单管理用例编排（08 §2.4 / A 包 spec 01a）。
//
// 只通过导出的 app API 与内存端口观察行为，不复用实现者的断言：
//   - 清空 DETACH / DELETE_ROWS 的计数与 org.students / org.memberships 实际后果；
//   - dry_run 只统计不写库（含不写审计）；重复调用幂等（全 0）；
//   - 归档班 409、班级缺失 404、类型与 kind 不一致 422、keyword/模式非法 400；
//   - 单行改/删对已认领账号的影响（账号保留、memberships 两列清空、姓名同事务同步）；
//   - 审计动作与 detail 脱敏（不含姓名）。
//
// 权限（仅 ADMIN，403）在 HTTP 层断言（test/api/qa_roster_manage_http_test.go），见 08 §0.1。

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"
)

// fakeAuditWriter captures one audit.Entry per admin write (ADR-009: never in tx).
type fakeAuditWriter struct {
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

func (f *fakeAuditWriter) Write(_ context.Context, entry audit.Entry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.entries = append(f.entries, entry)
	return nil
}

func (f *fakeAuditWriter) snapshot() []audit.Entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]audit.Entry(nil), f.entries...)
}

// fakeNameSyncer records roster name projections onto claimed accounts.
type fakeNameSyncer struct {
	mu    sync.Mutex
	calls []map[string]string
	err   error
}

func (f *fakeNameSyncer) SyncNamesFromRoster(_ context.Context, updates map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, updates)
	return nil
}

func (f *fakeNameSyncer) snapshot() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.calls...)
}

// qaIAM is an IAMReader fake that honours the requested student ids. The shared
// memIAM returns every mapping regardless of the input, which would blur
// keyword-scoped cleanup (only the matched students may be detached).
type qaIAM struct {
	mu    sync.Mutex
	users map[string]string
}

func newQAIAM() *qaIAM { return &qaIAM{users: map[string]string{}} }

func (m *qaIAM) GetUsersByStudentIDs(_ context.Context, studentIDs []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(studentIDs))
	for _, studentID := range studentIDs {
		if userID, ok := m.users[studentID]; ok {
			out[studentID] = userID
		}
	}
	return out, nil
}

func (m *qaIAM) link(studentID, userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[studentID] = userID
}

// qaRosterAdminFixture wires RosterAdminService over the package fakes.
type qaRosterAdminFixture struct {
	svc      *RosterAdminService
	classes  *memClasses
	students *memStudents
	members  *memMembers
	imports  *memImports
	iam      *qaIAM
	auditor  *fakeAuditWriter
	names    *fakeNameSyncer
}

func newQARosterAdminFixture() *qaRosterAdminFixture {
	classes := newMemClasses()
	students := newMemStudents()
	members := newMemMembers()
	imports := newMemImports()
	iam := newQAIAM()
	auditor := &fakeAuditWriter{}
	names := &fakeNameSyncer{}
	svc := NewRosterAdminService(RosterAdminDeps{
		Placement:   newPlacementFor(students, members),
		Students:    students,
		Memberships: members,
		Classes:     classes,
		Imports:     imports,
		IAM:         iam,
		Names:       names,
		Tx:          immediateTx{},
		Audit:       auditor,
		Logger:      testLogger(),
	})
	return &qaRosterAdminFixture{svc: svc, classes: classes, students: students,
		members: members, imports: imports, iam: iam, auditor: auditor, names: names}
}

// addClass inserts one ACTIVE class and returns its id.
func (f *qaRosterAdminFixture) addClass(t *testing.T, classType, name string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := f.classes.Create(context.Background(), domain.Class{
		ID: id, Type: classType, Name: name, Status: domain.ClassStatusActive,
	}); err != nil {
		t.Fatalf("seed class %s: %v", name, err)
	}
	return id
}

// archiveClass flips one class to ARCHIVED (fixture-only mutation).
func (f *qaRosterAdminFixture) archiveClass(t *testing.T, classID string) {
	t.Helper()
	if _, err := f.classes.SetStatus(context.Background(), classID, domain.ClassStatusArchived); err != nil {
		t.Fatalf("archive class: %v", err)
	}
}

// addStudent inserts one roster row.
func (f *qaRosterAdminFixture) addStudent(t *testing.T, student domain.Student) {
	t.Helper()
	if err := f.students.Insert(context.Background(), student); err != nil {
		t.Fatalf("seed student %s: %v", student.StudentID, err)
	}
}

// claim links one roster student to an account id and seeds its membership.
func (f *qaRosterAdminFixture) claim(t *testing.T, studentID, userID, adminClassID, electiveClassID string) {
	t.Helper()
	f.iam.link(studentID, userID)
	if err := f.members.Create(context.Background(), userID, adminClassID, electiveClassID); err != nil {
		t.Fatalf("seed membership %s: %v", userID, err)
	}
}

// student reads one roster row, failing when it is missing.
func (f *qaRosterAdminFixture) student(t *testing.T, studentID string) domain.Student {
	t.Helper()
	f.students.mu.Lock()
	defer f.students.mu.Unlock()
	student, ok := f.students.items[studentID]
	if !ok {
		t.Fatalf("roster row %s missing", studentID)
	}
	return student
}

// hasStudent reports whether one roster row still exists.
func (f *qaRosterAdminFixture) hasStudent(studentID string) bool {
	f.students.mu.Lock()
	defer f.students.mu.Unlock()
	_, ok := f.students.items[studentID]
	return ok
}

// membership reads one membership projection.
func (f *qaRosterAdminFixture) membership(t *testing.T, userID string) Membership {
	t.Helper()
	f.members.mu.Lock()
	defer f.members.mu.Unlock()
	return f.members.rows[userID]
}

// clearAudits keeps only the admin.roster.clear entries.
func (f *qaRosterAdminFixture) clearAudits() []audit.Entry {
	out := make([]audit.Entry, 0)
	for _, entry := range f.auditor.snapshot() {
		if entry.Action == "admin.roster.clear" {
			out = append(out, entry)
		}
	}
	return out
}

// requireRosterCode asserts the coded domain error of one use case call.
func requireRosterCode(t *testing.T, err error, want string) {
	t.Helper()
	code, ok := qaCode(err)
	if !ok || code != want {
		t.Fatalf("error code = %q (ok=%v), want %s: %v", code, ok, want, err)
	}
}

// qaClearFixture seeds two admin-claimed rows, one admin-only row and one
// elective-only row:
//
//	s1 2205900001 张三 admin=A elective=E  claimed u1 {admin:A, elective:E}
//	s2 2205900002 李四 admin=A              claimed u2 {admin:A}
//	s3 2205900003 王五 elective=E           unclaimed, account u3 {elective:E}
func qaClearFixture(t *testing.T) (*qaRosterAdminFixture, string, string) {
	t.Helper()
	f := newQARosterAdminFixture()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程251")
	electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班A")
	f.addStudent(t, domain.Student{StudentID: "2205900001", Name: "张三", AdminClassID: adminA, ElectiveClassID: electiveE})
	f.addStudent(t, domain.Student{StudentID: "2205900002", Name: "李四", AdminClassID: adminA})
	f.addStudent(t, domain.Student{StudentID: "2205900003", Name: "王五", ElectiveClassID: electiveE})
	f.claim(t, "2205900001", "0192f0c4-7a3b-7c4d-8e9f-0000000000u1", adminA, electiveE)
	f.claim(t, "2205900002", "0192f0c4-7a3b-7c4d-8e9f-0000000000u2", adminA, "")
	// u3 是选课班成员，名单行存在但不是本次 kind 的作用域。
	if err := f.members.Create(context.Background(), "0192f0c4-7a3b-7c4d-8e9f-0000000000u3", "", electiveE); err != nil {
		t.Fatalf("seed membership u3: %v", err)
	}
	return f, adminA, electiveE
}

// TestQARosterClearDetachKeepsRowsAndAccounts covers 08 §2.4「mode=DETACH」.
func TestQARosterClearDetachKeepsRowsAndAccounts(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()
	actor := testAdminActor()

	result, err := f.svc.Clear(ctx, actor, ClearInput{Kind: "ADMIN", Mode: "DETACH"})
	if err != nil {
		t.Fatalf("clear DETACH: %v", err)
	}
	// 命中 2 行（有行政班的 s1/s2）：s1 保留行并摘列，s2 只剩这一列 → 物理删除。
	if result.MatchedRows != 2 || result.DetachedRows != 1 || result.DeletedRows != 1 {
		t.Fatalf("counts matched/detached/deleted = %d/%d/%d, want 2/1/1",
			result.MatchedRows, result.DetachedRows, result.DeletedRows)
	}
	// memberships 只清行政班列：u1、u2 各 1 列；u3（选课班）不受影响。
	if result.MembershipsCleared != 2 {
		t.Fatalf("memberships_cleared = %d, want 2 (u1+u2 admin column only)", result.MembershipsCleared)
	}
	if result.ClaimedRows != 2 {
		t.Fatalf("claimed_rows = %d, want 2", result.ClaimedRows)
	}

	kept := f.student(t, "2205900001")
	if kept.AdminClassID != "" || kept.ElectiveClassID != electiveE || kept.Name != "张三" {
		t.Fatalf("s1 after DETACH = %+v, want admin cleared, elective kept, name untouched", kept)
	}
	if f.hasStudent("2205900002") {
		t.Fatal("s2 must be physically deleted: detaching admin would leave it without any class (ck_students_has_class)")
	}
	if remaining := f.student(t, "2205900003"); remaining.ElectiveClassID != electiveE {
		t.Fatalf("s3 (elective-only) must be untouched by an ADMIN-scoped clear: %+v", remaining)
	}

	// 账号与归属行保留：只清列，不删 iam.users / org.memberships 行。
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u1"); m.AdminClassID != "" || m.ElectiveClassID != electiveE {
		t.Fatalf("u1 membership = %+v, want admin cleared, elective kept", m)
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u2"); m.AdminClassID != "" || m.ElectiveClassID != "" {
		t.Fatalf("u2 membership = %+v, want both columns cleared but the row kept", m)
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u3"); m.ElectiveClassID != electiveE {
		t.Fatalf("u3 membership = %+v, want elective untouched", m)
	}

	// 班级不删不归档；导入日志不动。08 §2.4「破坏性边界」。
	if class, err := f.classes.Get(ctx, adminA); err != nil || !class.IsActive() {
		t.Fatalf("class after clear = %+v, %v; want ACTIVE and untouched", class, err)
	}
	if len(f.classes.items) != 2 {
		t.Fatalf("classes = %d, want 2 (clear never creates or deletes classes)", len(f.classes.items))
	}
	if len(f.imports.items) != 0 || f.imports.locked != 1 {
		t.Fatalf("import logs = %d locked = %d, want 0 logs and one advisory lock", len(f.imports.items), f.imports.locked)
	}

	// 一次请求一条审计：target 是 kind（无 class_id），detail 只有作用域与计数。
	entries := f.clearAudits()
	if len(entries) != 1 {
		t.Fatalf("admin.roster.clear rows = %d, want exactly 1", len(entries))
	}
	if entries[0].TargetType != "roster" || entries[0].TargetID != "ADMIN" {
		t.Fatalf("audit target = %s/%s, want roster/ADMIN", entries[0].TargetType, entries[0].TargetID)
	}
	var detail map[string]any
	if err := json.Unmarshal(entries[0].Detail, &detail); err != nil {
		t.Fatalf("audit detail is not JSON: %v", err)
	}
	for _, key := range []string{"kind", "class_id", "keyword", "mode", "dry_run", "matched", "detached", "deleted", "memberships_cleared", "claimed"} {
		if _, ok := detail[key]; !ok {
			t.Errorf("audit detail missing %q: %s", key, entries[0].Detail)
		}
	}
	// 08 §2.4：detail 不含姓名。
	if text := string(entries[0].Detail); strings.Contains(text, "张三") || strings.Contains(text, "李四") {
		t.Fatalf("audit detail leaks a roster name: %s", text)
	}
}

// TestQARosterClearDeleteRowsRemovesRowsAndPlacements covers mode=DELETE_ROWS.
func TestQARosterClearDeleteRowsRemovesRowsAndPlacements(t *testing.T) {
	f, _, electiveE := qaClearFixture(t)
	ctx := context.Background()

	result, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DELETE_ROWS"})
	if err != nil {
		t.Fatalf("clear DELETE_ROWS: %v", err)
	}
	if result.MatchedRows != 2 || result.DeletedRows != 2 || result.DetachedRows != 0 {
		t.Fatalf("counts matched/deleted/detached = %d/%d/%d, want 2/2/0",
			result.MatchedRows, result.DeletedRows, result.DetachedRows)
	}
	// 两个已认领账号的**两列**都清空：u1(2 列) + u2(1 列) = 3。
	if result.MembershipsCleared != 3 {
		t.Fatalf("memberships_cleared = %d, want 3", result.MembershipsCleared)
	}
	if f.hasStudent("2205900001") || f.hasStudent("2205900002") {
		t.Fatal("DELETE_ROWS must physically remove every matched roster row")
	}
	if remaining := f.student(t, "2205900003"); remaining.ElectiveClassID != electiveE {
		t.Fatalf("an ELECTIVE-only row is out of the ADMIN scope: %+v", remaining)
	}
	// 账号保留（memberships 行保留、两列为 NULL）。
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u1"); m.AdminClassID != "" || m.ElectiveClassID != "" {
		t.Fatalf("u1 membership = %+v, want both columns cleared", m)
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u2"); m.AdminClassID != "" || m.ElectiveClassID != "" {
		t.Fatalf("u2 membership = %+v, want both columns cleared", m)
	}
	if len(f.clearAudits()) != 1 {
		t.Fatalf("admin.roster.clear rows = %d, want 1", len(f.clearAudits()))
	}
}

// TestQARosterClearDryRunWritesNothing covers dry_run=true (预演计数，无副作用).
func TestQARosterClearDryRunWritesNothing(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()

	preview, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DETACH", DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !preview.DryRun || preview.MatchedRows != 2 || preview.DetachedRows != 1 ||
		preview.DeletedRows != 1 || preview.MembershipsCleared != 2 || preview.ClaimedRows != 2 {
		t.Fatalf("dry run counts = %+v, want the same numbers as the real run", preview)
	}
	// 预演零写：名单、归属、审计都不动。
	if len(f.students.items) != 3 {
		t.Fatalf("students after dry run = %d, want 3 (no write)", len(f.students.items))
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u1"); m.AdminClassID != adminA || m.ElectiveClassID != electiveE {
		t.Fatalf("u1 membership after dry run = %+v, want untouched", m)
	}
	if rows := f.auditor.snapshot(); len(rows) != 0 {
		t.Fatalf("dry run must not write an audit row, got %d", len(rows))
	}

	real, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DETACH"})
	if err != nil {
		t.Fatalf("real run after dry run: %v", err)
	}
	if real.MatchedRows != preview.MatchedRows || real.DeletedRows != preview.DeletedRows ||
		real.DetachedRows != preview.DetachedRows || real.MembershipsCleared != preview.MembershipsCleared {
		t.Fatalf("real run %+v disagrees with the preview %+v", real, preview)
	}
}

// TestQARosterClearIsIdempotent covers「重复调用返回 200 + 全 0」.
func TestQARosterClearIsIdempotent(t *testing.T) {
	f, _, _ := qaClearFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DETACH"}); err != nil {
		t.Fatalf("first clear: %v", err)
	}
	second, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DETACH"})
	if err != nil {
		t.Fatalf("repeat clear: %v", err)
	}
	if second.MatchedRows != 0 || second.DetachedRows != 0 || second.DeletedRows != 0 ||
		second.MembershipsCleared != 0 || second.ClaimedRows != 0 {
		t.Fatalf("repeat clear counts = %+v, want all zeros", second)
	}
	// 第二次请求同样写一条审计（一次请求一条），detail 计数为 0。
	if rows := f.clearAudits(); len(rows) != 2 {
		t.Fatalf("admin.roster.clear rows = %d, want 2 (one per request)", len(rows))
	}
}

// TestQARosterClearRejectsBadScopes covers the 400/404/409/422 preconditions.
func TestQARosterClearRejectsBadScopes(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()
	actor := testAdminActor()

	cases := []struct {
		name string
		in   ClearInput
		code string
	}{
		{"unknown kind", ClearInput{Kind: "ALL", Mode: "DETACH"}, domain.CodeInvalidArgument},
		{"unknown mode", ClearInput{Kind: "ADMIN", Mode: "REPLACE"}, domain.CodeInvalidArgument},
		{"blank keyword", ClearInput{Kind: "ADMIN", Mode: "DETACH", Keyword: "   "}, domain.CodeInvalidArgument},
		{"missing class", ClearInput{Kind: "ADMIN", Mode: "DETACH", ClassID: uuid.NewString()}, domain.CodeNotFound},
		{"kind/class mismatch", ClearInput{Kind: "ADMIN", Mode: "DETACH", ClassID: electiveE}, domain.CodeUnprocessable},
	}
	for _, testCase := range cases {
		if _, err := f.svc.Clear(ctx, actor, testCase.in); err == nil {
			t.Fatalf("%s: clear accepted", testCase.name)
		} else {
			requireRosterCode(t, err, testCase.code)
		}
	}
	// 归档班：409 FAILED_PRECONDITION（归档班必为 0 引用，清空无意义）。
	f.archiveClass(t, adminA)
	if _, err := f.svc.Clear(ctx, actor, ClearInput{Kind: "ADMIN", Mode: "DETACH", ClassID: adminA}); err == nil {
		t.Fatal("archived class accepted")
	} else {
		requireRosterCode(t, err, domain.CodeFailedPrecondition)
	}
	// 被拒绝的请求零副作用、零审计。
	if len(f.students.items) != 3 {
		t.Fatalf("students after rejected clears = %d, want 3", len(f.students.items))
	}
	if rows := f.auditor.snapshot(); len(rows) != 0 {
		t.Fatalf("rejected clears wrote %d audit rows, want 0", len(rows))
	}
}

// TestQARosterClearKeywordScopesMemberships covers「带 keyword 时只清命中学生」.
func TestQARosterClearKeywordScopesMemberships(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程252")
	f.addStudent(t, domain.Student{StudentID: "2205900011", Name: "张三", AdminClassID: adminA})
	f.addStudent(t, domain.Student{StudentID: "2205900012", Name: "李四", AdminClassID: adminA})
	f.claim(t, "2205900011", "0192f0c4-7a3b-7c4d-8e9f-0000000000v1", adminA, "")
	f.claim(t, "2205900012", "0192f0c4-7a3b-7c4d-8e9f-0000000000v2", adminA, "")

	result, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{
		Kind: "ADMIN", Mode: "DETACH", ClassID: adminA, Keyword: "张三",
	})
	if err != nil {
		t.Fatalf("keyword clear: %v", err)
	}
	if result.MatchedRows != 1 || result.DeletedRows != 1 || result.DetachedRows != 0 {
		t.Fatalf("counts = %+v, want one matched row deleted (it had no other class)", result)
	}
	if result.MembershipsCleared != 1 {
		t.Fatalf("memberships_cleared = %d, want 1 (only the matched student)", result.MembershipsCleared)
	}
	// 同班其他成员不得被误伤（08 §2.4：keyword 只清命中学生）。
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000v2"); m.AdminClassID != adminA {
		t.Fatalf("unmatched classmate membership = %+v, want admin class kept", m)
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000v1"); m.AdminClassID != "" {
		t.Fatalf("matched account membership = %+v, want admin cleared", m)
	}

	// keyword 也接受 10 位学号前缀（08 §2.4：学号前缀或姓名包含）。
	f.addStudent(t, domain.Student{StudentID: "2205900111", Name: "赵六", AdminClassID: adminA})
	f.claim(t, "2205900111", "0192f0c4-7a3b-7c4d-8e9f-0000000000v3", adminA, "")
	byPrefix, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{
		Kind: "ADMIN", Mode: "DELETE_ROWS", ClassID: adminA, Keyword: "2205900111",
	})
	if err != nil {
		t.Fatalf("prefix clear: %v", err)
	}
	if byPrefix.MatchedRows != 1 || byPrefix.DeletedRows != 1 {
		t.Fatalf("prefix counts = %+v, want 1/1", byPrefix)
	}
	if f.hasStudent("2205900012") == false {
		t.Fatal("a prefix keyword must not delete the untouched classmate")
	}
}

// TestQARosterClearClassScopeDetachesVanishedMembers covers「class 作用域且无 keyword
// 时连名单行已不存在的成员一起清（否则该班无法归档）」.
func TestQARosterClearClassScopeDetachesVanishedMembers(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程253")
	// u9 是该班成员，但名单行已经被单行删除（历史遗留）。
	if err := f.members.Create(ctx, "0192f0c4-7a3b-7c4d-8e9f-0000000000w9", adminA, ""); err != nil {
		t.Fatalf("seed vanished member: %v", err)
	}
	result, err := f.svc.Clear(ctx, testAdminActor(), ClearInput{Kind: "ADMIN", Mode: "DETACH", ClassID: adminA})
	if err != nil {
		t.Fatalf("class clear: %v", err)
	}
	if result.MatchedRows != 0 {
		t.Fatalf("matched_rows = %d, want 0 (no roster row left)", result.MatchedRows)
	}
	if result.MembershipsCleared != 1 {
		t.Fatalf("memberships_cleared = %d, want 1 (the vanished member)", result.MembershipsCleared)
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000w9"); m.AdminClassID != "" {
		t.Fatalf("vanished member membership = %+v, want admin cleared so the class can be archived", m)
	}
	if rows := f.clearAudits(); len(rows) != 1 || rows[0].TargetID != adminA {
		t.Fatalf("audit target = %+v, want roster/%s", rows, adminA)
	}
}

// TestQARosterListStudentsScopeSemantics covers the browse filter (08 §2.4).
func TestQARosterListStudentsScopeSemantics(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()

	// kind = 当前归属列：两班都有的学生两种筛选各出现一次。
	adminPage, err := f.svc.ListStudents(ctx, RosterStudentFilter{Kind: "ADMIN"})
	if err != nil {
		t.Fatalf("list kind=ADMIN: %v", err)
	}
	if len(adminPage) != 2 || adminPage[0].Student.StudentID != "2205900001" || adminPage[1].Student.StudentID != "2205900002" {
		t.Fatalf("kind=ADMIN page = %+v, want s1+s2 in student_id order", adminPage)
	}
	electivePage, err := f.svc.ListStudents(ctx, RosterStudentFilter{Kind: "ELECTIVE"})
	if err != nil {
		t.Fatalf("list kind=ELECTIVE: %v", err)
	}
	if len(electivePage) != 2 || electivePage[1].Student.StudentID != "2205900003" {
		t.Fatalf("kind=ELECTIVE page = %+v, want s1+s3", electivePage)
	}
	if len(adminPage[0].Student.StudentID) != 10 {
		t.Fatalf("unexpected student id %q", adminPage[0].Student.StudentID)
	}

	// class_id 单独给出时按该班所在列过滤；两列各一份投影。
	byClass, err := f.svc.ListStudents(ctx, RosterStudentFilter{ClassID: adminA})
	if err != nil {
		t.Fatalf("list class_id: %v", err)
	}
	if len(byClass) != 2 {
		t.Fatalf("class filter = %+v, want the two students of the ADMIN class", byClass)
	}
	byElective, err := f.svc.ListStudents(ctx, RosterStudentFilter{ClassID: electiveE})
	if err != nil {
		t.Fatalf("list elective class: %v", err)
	}
	if len(byElective) != 2 || byElective[0].Student.StudentID != "2205900001" {
		t.Fatalf("elective class filter = %+v, want s1+s3", byElective)
	}

	// keyword：学号前缀或姓名包含。
	byName, err := f.svc.ListStudents(ctx, RosterStudentFilter{Keyword: "李四"})
	if err != nil || len(byName) != 1 || byName[0].Student.StudentID != "2205900002" {
		t.Fatalf("name keyword = %+v, %v", byName, err)
	}
	byID, err := f.svc.ListStudents(ctx, RosterStudentFilter{Keyword: "2205900003"})
	if err != nil || len(byID) != 1 || byID[0].Student.StudentID != "2205900003" {
		t.Fatalf("student-id keyword = %+v, %v", byID, err)
	}

	// 已认领投影：claimed 来自 IAM，账号摘要由 UserReader 提供（未接线时为 nil）。
	if !adminPage[0].Claimed || adminPage[0].Account != nil {
		t.Fatalf("s1 projection = %+v, want claimed=true and nil account summary without a UserReader", adminPage[0])
	}
	if adminPage[1].Claimed != true {
		t.Fatalf("s2 must be claimed (u2 exists): %+v", adminPage[1])
	}

	// 错误边界：班级缺失 404；kind 与班级类型不一致 422。
	if _, err := f.svc.ListStudents(ctx, RosterStudentFilter{ClassID: uuid.NewString()}); err == nil {
		t.Fatal("unknown class accepted")
	} else {
		requireRosterCode(t, err, domain.CodeNotFound)
	}
	if _, err := f.svc.ListStudents(ctx, RosterStudentFilter{Kind: "ADMIN", ClassID: electiveE}); err == nil {
		t.Fatal("kind/class mismatch accepted")
	} else {
		requireRosterCode(t, err, domain.CodeUnprocessable)
	}
	if _, err := f.svc.ListStudents(ctx, RosterStudentFilter{Kind: "BOTH"}); err == nil {
		t.Fatal("unknown kind accepted")
	} else {
		requireRosterCode(t, err, domain.CodeInvalidArgument)
	}
	if _, err := f.svc.ListStudents(ctx, RosterStudentFilter{Keyword: "   "}); err == nil {
		t.Fatal("blank keyword accepted (it would silently match everything)")
	} else {
		requireRosterCode(t, err, domain.CodeInvalidArgument)
	}
}

// TestQARosterStudentUpdateReplaceAndNameSync covers 08 §2.4「单行编辑」.
func TestQARosterStudentUpdateReplaceAndNameSync(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()
	actor := testAdminActor()

	updated, err := f.svc.UpdateStudent(ctx, actor, StudentEdit{
		StudentID: "2205900001", Name: "张三丰", College: "信息学院", Major: "软件工程",
		AdminClassID: adminA, ElectiveClassID: electiveE,
	})
	if err != nil {
		t.Fatalf("update student: %v", err)
	}
	if updated.Student.Name != "张三丰" || updated.Student.College != "信息学院" || updated.Student.Major != "软件工程" {
		t.Fatalf("returned row = %+v", updated.Student)
	}
	stored := f.student(t, "2205900001")
	if stored.AdminClassID != adminA || stored.ElectiveClassID != electiveE || stored.Name != "张三丰" {
		t.Fatalf("stored row = %+v", stored)
	}
	// 已认领账号：memberships 两列按新值重写；姓名变化才同事务同步 iam.users.name。
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u1"); m.AdminClassID != adminA || m.ElectiveClassID != electiveE {
		t.Fatalf("membership after update = %+v", m)
	}
	syncs := f.names.snapshot()
	if len(syncs) != 1 || syncs[0]["0192f0c4-7a3b-7c4d-8e9f-0000000000u1"] != "张三丰" {
		t.Fatalf("name sync calls = %+v, want one projection to 张三丰", syncs)
	}
	var entries int
	for _, entry := range f.auditor.snapshot() {
		if entry.Action != "admin.roster.student.update" {
			continue
		}
		entries++
		if entry.TargetID != "2205900001" || entry.TargetType != "roster" {
			t.Fatalf("audit target = %s/%s", entry.TargetType, entry.TargetID)
		}
		var detail struct {
			Changed    []string `json:"changed"`
			Claimed    bool     `json:"claimed"`
			NameSynced bool     `json:"name_synced"`
		}
		if err := json.Unmarshal(entry.Detail, &detail); err != nil {
			t.Fatalf("audit detail: %v", err)
		}
		if !detail.Claimed || !detail.NameSynced {
			t.Fatalf("audit detail = %s, want claimed and name_synced true", entry.Detail)
		}
		for _, field := range []string{"name", "college", "major"} {
			if !containsString(detail.Changed, field) {
				t.Fatalf("audit changed = %v, want %q (the edited field names)", detail.Changed, field)
			}
		}
	}
	if entries != 1 {
		t.Fatalf("admin.roster.student.update rows = %d, want 1", entries)
	}

	// 同一请求体重复提交：结果不变，姓名不变 → 不再同步、不再产生新同步调用。
	if _, err := f.svc.UpdateStudent(ctx, actor, StudentEdit{
		StudentID: "2205900001", Name: "张三丰", College: "信息学院", Major: "软件工程",
		AdminClassID: adminA, ElectiveClassID: electiveE,
	}); err != nil {
		t.Fatalf("repeat update: %v", err)
	}
	if got := len(f.names.snapshot()); got != 1 {
		t.Fatalf("name sync calls after the identical repeat = %d, want 1 (only a real name change syncs)", got)
	}
}

// containsString reports whether the slice holds want.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestQARosterStudentUpdateValidation covers the 400/404/422 boundary of 08 §2.4.
func TestQARosterStudentUpdateValidation(t *testing.T) {
	f, adminA, electiveE := qaClearFixture(t)
	ctx := context.Background()
	actor := testAdminActor()

	valid := StudentEdit{StudentID: "2205900001", Name: "张三", College: "信息学院",
		Major: "软件工程", AdminClassID: adminA, ElectiveClassID: electiveE}
	cases := []struct {
		name string
		edit func(StudentEdit) StudentEdit
		code string
	}{
		{"unknown student", func(in StudentEdit) StudentEdit { in.StudentID = "2205909999"; return in }, domain.CodeNotFound},
		{"both classes null", func(in StudentEdit) StudentEdit { in.AdminClassID = ""; in.ElectiveClassID = ""; return in }, domain.CodeUnprocessable},
		{"missing class", func(in StudentEdit) StudentEdit { in.ElectiveClassID = uuid.NewString(); return in }, domain.CodeUnprocessable},
		{"kind mismatch", func(in StudentEdit) StudentEdit { in.AdminClassID = electiveE; return in }, domain.CodeUnprocessable},
		{"empty name", func(in StudentEdit) StudentEdit { in.Name = "   "; return in }, domain.CodeInvalidArgument},
		{"bad student id", func(in StudentEdit) StudentEdit { in.StudentID = "12345"; return in }, domain.CodeInvalidArgument},
	}
	for _, testCase := range cases {
		if _, err := f.svc.UpdateStudent(ctx, actor, testCase.edit(valid)); err == nil {
			t.Fatalf("%s: update accepted", testCase.name)
		} else {
			requireRosterCode(t, err, testCase.code)
		}
	}
	// 归档班不能写入名单（422，08 §2.4）。
	f.archiveClass(t, electiveE)
	if _, err := f.svc.UpdateStudent(ctx, actor, valid); err == nil {
		t.Fatal("archived class accepted")
	} else {
		requireRosterCode(t, err, domain.CodeUnprocessable)
	}
	// 失败的编辑不半写：姓名与两个班级列保持原值。
	stored := f.student(t, "2205900001")
	if stored.Name != "张三" || stored.AdminClassID != adminA || stored.ElectiveClassID != electiveE {
		t.Fatalf("failed edits wrote a partial row: %+v", stored)
	}
}

// TestQARosterStudentDeleteKeepsAccount covers 08 §2.4「单行删除」.
func TestQARosterStudentDeleteKeepsAccount(t *testing.T) {
	f, _, electiveE := qaClearFixture(t)
	ctx := context.Background()
	actor := testAdminActor()

	// 已认领：删名单行，账号与 memberships 行保留，两列清空。
	if err := f.svc.DeleteStudent(ctx, actor, "2205900001"); err != nil {
		t.Fatalf("delete claimed student: %v", err)
	}
	if f.hasStudent("2205900001") {
		t.Fatal("roster row not deleted")
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u1"); m.AdminClassID != "" || m.ElectiveClassID != "" {
		t.Fatalf("claimed account membership = %+v, want both columns cleared and the row kept", m)
	}
	var deleteAudits []audit.Entry
	for _, entry := range f.auditor.snapshot() {
		if entry.Action == "admin.roster.student.delete" {
			deleteAudits = append(deleteAudits, entry)
		}
	}
	if len(deleteAudits) != 1 || deleteAudits[0].TargetID != "2205900001" || deleteAudits[0].TargetType != "roster" {
		t.Fatalf("delete audit = %+v, want roster/2205900001", deleteAudits)
	}
	var detail struct {
		Claimed            bool  `json:"claimed"`
		MembershipsCleared int64 `json:"memberships_cleared"`
	}
	if err := json.Unmarshal(deleteAudits[0].Detail, &detail); err != nil {
		t.Fatalf("delete audit detail: %v", err)
	}
	if !detail.Claimed || detail.MembershipsCleared != 2 {
		t.Fatalf("delete detail = %s, want claimed=true and memberships_cleared=2", deleteAudits[0].Detail)
	}

	// 重复删除（含不存在）：404 NOT_FOUND，且不再写审计。
	if err := f.svc.DeleteStudent(ctx, actor, "2205900001"); err == nil {
		t.Fatal("repeat delete accepted")
	} else {
		requireRosterCode(t, err, domain.CodeNotFound)
	}
	if err := f.svc.DeleteStudent(ctx, actor, "2205909999"); err == nil {
		t.Fatal("unknown student delete accepted")
	} else {
		requireRosterCode(t, err, domain.CodeNotFound)
	}
	var stillOne int
	for _, entry := range f.auditor.snapshot() {
		if entry.Action == "admin.roster.student.delete" {
			stillOne++
		}
	}
	if stillOne != 1 {
		t.Fatalf("admin.roster.student.delete rows = %d, want 1 (404 writes no audit)", stillOne)
	}

	// 未认领：删行即可，不动 memberships、也不产生同步。
	if err := f.svc.DeleteStudent(ctx, actor, "2205900003"); err != nil {
		t.Fatalf("delete unclaimed student: %v", err)
	}
	if f.hasStudent("2205900003") {
		t.Fatal("unclaimed roster row not deleted")
	}
	if m := f.membership(t, "0192f0c4-7a3b-7c4d-8e9f-0000000000u3"); m.ElectiveClassID != electiveE {
		t.Fatalf("u3 membership = %+v, want untouched (no account for s3)", m)
	}
}
