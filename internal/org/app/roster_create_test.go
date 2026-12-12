package app

// 独立验证（t6）· 名单单条新增（POST /api/roster-students，08 §2.4）。
//
// 期望只来自契约与规则：
//   - private.yaml#postRosterStudent：roster.write（ADMIN）→ 403；201 返回与 PUT 相同的
//     RosterStudent；400 请求体/学号格式；409 学号已在名单；422 班级缺失/归档/类型不符、
//     两个班级列同时为 null；
//   - 08 §2.4：只写名单行，不建账号、不建班、不写导入日志；已认领学号同事务恢复
//     org.memberships 两列并同步 iam.users.name（ADR-024：名单是姓名唯一来源）；
//   - 审计 admin.roster.student.create，detail 只记布尔/班级列存在性（不含姓名）。
//
// 复用 t5 建立的名单内存端口（service_test.go/qa_roster_admin_test.go），只从导出的
// app API 观察行为；真 PG 的原子性/唯一键语义在 test/w5 的集成用例里。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/org/internal/domain"
)

// rosterCreateAudits returns the admin.roster.student.create rows.
func rosterCreateAudits(f *qaRosterAdminFixture) []struct {
	TargetType string
	TargetID   string
	Detail     json.RawMessage
} {
	out := make([]struct {
		TargetType string
		TargetID   string
		Detail     json.RawMessage
	}, 0)
	for _, entry := range f.auditor.snapshot() {
		if entry.Action != "admin.roster.student.create" {
			continue
		}
		out = append(out, struct {
			TargetType string
			TargetID   string
			Detail     json.RawMessage
		}{entry.TargetType, entry.TargetID, entry.Detail})
	}
	return out
}

// requireCreateDetail asserts exactly the four documented audit members.
func requireCreateDetail(t *testing.T, raw json.RawMessage, want map[string]any) {
	t.Helper()
	var detail map[string]any
	if err := json.Unmarshal(raw, &detail); err != nil {
		t.Fatalf("audit detail is not JSON: %v (%s)", err, raw)
	}
	if len(detail) != len(want) {
		t.Fatalf("audit detail = %v, want exactly %d keys %v", detail, len(want), want)
	}
	for key, value := range want {
		got, ok := detail[key]
		if !ok {
			t.Fatalf("audit detail missing %q: %v", key, detail)
		}
		if got != value {
			t.Fatalf("audit detail[%q] = %#v, want %#v", key, got, value)
		}
	}
}

// requireNoCreateSideEffects asserts a rejected request wrote nothing at all.
func requireNoCreateSideEffects(t *testing.T, f *qaRosterAdminFixture, wantRows int) {
	t.Helper()
	if len(f.students.items) != wantRows {
		t.Fatalf("roster rows = %d, want %d (no write on a rejected request)", len(f.students.items), wantRows)
	}
	if audits := f.auditor.snapshot(); len(audits) != 0 {
		t.Fatalf("rejected create wrote %d audit rows, want 0: %+v", len(audits), audits)
	}
	if syncs := f.names.snapshot(); len(syncs) != 0 {
		t.Fatalf("rejected create synced names, want 0: %+v", syncs)
	}
}

// ── L2：未认领分支（只写名单行）────────────────────────────────────────────

func TestRosterCreateUnclaimedWritesOnlyTheRow(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程251")
	electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班A")

	view, err := f.svc.CreateStudent(ctx, testAdminActor(), StudentEdit{
		StudentID: "2205900021", Name: " 张三 ", College: " 信息学院 ", Major: " 软件工程 ",
		AdminClassID: adminA, ElectiveClassID: electiveE,
	})
	if err != nil {
		t.Fatalf("CreateStudent = %v, want nil", err)
	}
	// 返回的是新增后的整行（201 body = RosterStudent）。
	if view.Student.StudentID != "2205900021" || view.Student.Name != "张三" ||
		view.Student.College != "信息学院" || view.Student.Major != "软件工程" {
		t.Fatalf("returned row = %+v, want trimmed fields", view.Student)
	}
	if view.Student.AdminClassID != adminA || view.Student.ElectiveClassID != electiveE {
		t.Fatalf("returned classes = %q/%q, want %q/%q",
			view.Student.AdminClassID, view.Student.ElectiveClassID, adminA, electiveE)
	}
	if view.Claimed {
		t.Fatal("claimed = true for a student number without an account")
	}

	stored := f.student(t, "2205900021")
	if stored.AdminClassID != adminA || stored.ElectiveClassID != electiveE {
		t.Fatalf("stored row = %+v", stored)
	}
	// 不建账号、不建班、不写导入日志、不动 memberships。
	if len(f.members.rows) != 0 {
		t.Fatalf("memberships written for an unclaimed student: %+v", f.members.rows)
	}
	if len(f.classes.items) != 2 {
		t.Fatalf("classes = %d, want 2 (create never mints a class)", len(f.classes.items))
	}
	if len(f.imports.items) != 0 {
		t.Fatalf("import logs = %d, want 0 (only a file import logs)", len(f.imports.items))
	}
	if syncs := f.names.snapshot(); len(syncs) != 0 {
		t.Fatalf("name syncs = %+v, want none without an account", syncs)
	}

	// 一次请求一条审计：target 是 roster/学号，detail 只有四个布尔/存在性成员。
	audits := rosterCreateAudits(f)
	if len(audits) != 1 {
		t.Fatalf("admin.roster.student.create rows = %d, want exactly 1", len(audits))
	}
	if audits[0].TargetType != "roster" || audits[0].TargetID != "2205900021" {
		t.Fatalf("audit target = %s/%s, want roster/2205900021", audits[0].TargetType, audits[0].TargetID)
	}
	requireCreateDetail(t, audits[0].Detail, map[string]any{
		"claimed": false, "name_synced": false,
		"has_admin_class": true, "has_elective_class": true,
	})
	if strings.Contains(string(audits[0].Detail), "张三") {
		t.Fatalf("audit detail leaks the roster name: %s", audits[0].Detail)
	}
}

// TestRosterCreateElectiveOnly pins “两个班级列可各自为 null，但不能同时为 null”.
func TestRosterCreateElectiveOnly(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班B")

	view, err := f.svc.CreateStudent(ctx, testAdminActor(), StudentEdit{
		StudentID: "2205900022", Name: "李四", ElectiveClassID: electiveE,
	})
	if err != nil {
		t.Fatalf("CreateStudent(elective only) = %v, want nil", err)
	}
	if view.Student.AdminClassID != "" || view.Student.ElectiveClassID != electiveE {
		t.Fatalf("returned classes = %q/%q, want empty admin + %q", view.Student.AdminClassID, view.Student.ElectiveClassID, electiveE)
	}
	audits := rosterCreateAudits(f)
	if len(audits) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(audits))
	}
	requireCreateDetail(t, audits[0].Detail, map[string]any{
		"claimed": false, "name_synced": false,
		"has_admin_class": false, "has_elective_class": true,
	})
}

// ── L2：已认领分支（同事务恢复归属 + 同步姓名）────────────────────────────

func TestRosterCreateClaimedRestoresPlacementAndName(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程252")
	electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班C")
	userID := "0192f0c4-7a3b-7c4d-8e9f-0000000000k1"
	// 账号还在，名单行已被删：历史 memberships 可能是空行或旧班级。
	f.iam.link("2205900023", userID)
	if err := f.members.Create(ctx, userID, "", ""); err != nil {
		t.Fatalf("seed stale membership: %v", err)
	}

	view, err := f.svc.CreateStudent(ctx, testAdminActor(), StudentEdit{
		StudentID: "2205900023", Name: "王五", College: "信息学院", Major: "计算机科学",
		AdminClassID: adminA, ElectiveClassID: electiveE,
	})
	if err != nil {
		t.Fatalf("CreateStudent(claimed) = %v, want nil", err)
	}
	if !view.Claimed {
		t.Fatal("claimed = false for a student number that already has an account")
	}
	if f.hasStudent("2205900023") == false {
		t.Fatal("roster row not written")
	}
	// memberships 两列被重写（不是插入账号、不是只补一列）。
	if m := f.membership(t, userID); m.AdminClassID != adminA || m.ElectiveClassID != electiveE {
		t.Fatalf("membership = %+v, want %q/%q", m, adminA, electiveE)
	}
	// iam.users.name 同步一次，值是名单姓名（ADR-024）。
	syncs := f.names.snapshot()
	if len(syncs) != 1 || syncs[0][userID] != "王五" {
		t.Fatalf("name syncs = %+v, want one projection of 王五", syncs)
	}
	audits := rosterCreateAudits(f)
	if len(audits) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(audits))
	}
	requireCreateDetail(t, audits[0].Detail, map[string]any{
		"claimed": true, "name_synced": true,
		"has_admin_class": true, "has_elective_class": true,
	})
}

// TestRosterCreateNameSyncFailureIsAnError pins that a broken name projection is
// not silently swallowed (the roster row is restored for the account; the call
// fails so the operator can retry). 事务原子性由真 PG 的集成用例验证。
func TestRosterCreateNameSyncFailureIsAnError(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程253")
	userID := "0192f0c4-7a3b-7c4d-8e9f-0000000000k2"
	f.iam.link("2205900024", userID)
	f.names.err = context.DeadlineExceeded

	if _, err := f.svc.CreateStudent(ctx, testAdminActor(), StudentEdit{
		StudentID: "2205900024", Name: "赵六", AdminClassID: adminA,
	}); err == nil {
		t.Fatal("CreateStudent swallowed a failed name sync")
	}
	if audits := f.auditor.snapshot(); len(audits) != 0 {
		t.Fatalf("failed create wrote %d audit rows, want 0", len(audits))
	}
}

// ── L2：409 学号已在名单（不做 upsert）─────────────────────────────────────

func TestRosterCreateDuplicateIs409(t *testing.T) {
	f := newQARosterAdminFixture()
	ctx := context.Background()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程254")
	electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班D")
	f.addStudent(t, domain.Student{StudentID: "2205900025", Name: "原姓名", AdminClassID: adminA})

	_, err := f.svc.CreateStudent(ctx, testAdminActor(), StudentEdit{
		StudentID: "2205900025", Name: "新姓名", College: "别的学院", Major: "别的专业",
		AdminClassID: adminA, ElectiveClassID: electiveE,
	})
	requireRosterCode(t, err, domain.CodeAlreadyExists)

	// 既有行一字不改：本接口不做 upsert（整行替换是 PUT 的职责）。
	stored := f.student(t, "2205900025")
	if stored.Name != "原姓名" || stored.ElectiveClassID != "" || stored.College != "" {
		t.Fatalf("duplicate create modified the existing row: %+v", stored)
	}
	if len(f.auditor.snapshot()) != 0 {
		t.Fatal("a 409 wrote an audit row")
	}
	if len(f.names.snapshot()) != 0 {
		t.Fatal("a 409 synced names")
	}
}

// ── L1：学号/姓名/班级列/类型校验 ─────────────────────────────────────────

func TestRosterCreateValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(adminA, electiveE string) StudentEdit
		code string
	}{
		{"student-id-too-short", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "220590002", Name: "甲", AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"student-id-too-long", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "22059000261", Name: "甲", AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"student-id-not-numeric", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "220590002a", Name: "甲", AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"blank-name", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900031", Name: "   ", AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"name-too-long", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900032", Name: strings.Repeat("名", 65), AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"college-too-long", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900033", Name: "甲", College: strings.Repeat("院", 129), AdminClassID: adminA}
		}, domain.CodeInvalidArgument},
		{"both-classes-null", func(_, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900034", Name: "甲"}
		}, domain.CodeUnprocessable},
		{"unknown-admin-class", func(_, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900035", Name: "甲", AdminClassID: uuid.NewString()}
		}, domain.CodeUnprocessable},
		{"unknown-elective-class", func(_, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900036", Name: "甲", ElectiveClassID: uuid.NewString()}
		}, domain.CodeUnprocessable},
		{"admin-column-holds-elective-class", func(_, electiveE string) StudentEdit {
			return StudentEdit{StudentID: "2205900037", Name: "甲", AdminClassID: electiveE}
		}, domain.CodeUnprocessable},
		{"elective-column-holds-admin-class", func(adminA, _ string) StudentEdit {
			return StudentEdit{StudentID: "2205900038", Name: "甲", ElectiveClassID: adminA}
		}, domain.CodeUnprocessable},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newQARosterAdminFixture()
			adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程255")
			electiveE := f.addClass(t, domain.ClassTypeElective, "算法选班E")

			_, err := f.svc.CreateStudent(context.Background(), testAdminActor(), testCase.edit(adminA, electiveE))
			if err == nil {
				t.Fatalf("CreateStudent accepted the invalid payload")
			}
			requireRosterCode(t, err, testCase.code)
			requireNoCreateSideEffects(t, f, 0)
		})
	}

	// 归档班不能写入名单：422（08 §2.4 口径：数据违背现状，不是 404）。
	t.Run("archived-class", func(t *testing.T) {
		f := newQARosterAdminFixture()
		adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程256")
		f.archiveClass(t, adminA)
		_, err := f.svc.CreateStudent(context.Background(), testAdminActor(),
			StudentEdit{StudentID: "2205900039", Name: "甲", AdminClassID: adminA})
		requireRosterCode(t, err, domain.CodeUnprocessable)
		requireNoCreateSideEffects(t, f, 0)
	})
}

// ── L1：正常化（trim）──────────────────────────────────────────────────────

func TestRosterCreateNormalizesInput(t *testing.T) {
	f := newQARosterAdminFixture()
	adminA := f.addClass(t, domain.ClassTypeAdmin, "软件工程257")

	view, err := f.svc.CreateStudent(context.Background(), testAdminActor(), StudentEdit{
		StudentID: " 2205900041 ", Name: " 孙七 ", College: " ", Major: " 网络工程 ",
		AdminClassID: adminA,
	})
	if err != nil {
		t.Fatalf("CreateStudent = %v, want nil", err)
	}
	if view.Student.StudentID != "2205900041" || view.Student.Name != "孙七" ||
		view.Student.College != "" || view.Student.Major != "网络工程" {
		t.Fatalf("normalized row = %+v", view.Student)
	}
}
