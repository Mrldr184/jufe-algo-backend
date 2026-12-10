package app_test

// 独立验证（t9）：真 PostgreSQL 才能证明的语义（迁移后的约束、并集、幂等、
// 归档/合并、并发与行锁）。期望来自 07 §3.3/§4、08 §2.2/§2.4/§2.5 与绑定口径
// （Q2/Q6/Q7/Q12/Q14）；通过 testutil.NewOrgStack 走导出组合根。
// 未设 JUFE_TEST_POSTGRES_DSN 时 NewOrgStack 会 skip（PR 档无 DB）。

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/test/testutil"
)

func qaStudentID(n int) string { return fmt.Sprintf("22026%05d", n) }

func qaClassID(t *testing.T, st *testutil.OrgStack, classType, name string) string {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	var id string
	if err := conn.QueryRow(context.Background(),
		"SELECT id::text FROM org.classes WHERE type=$1 AND lower(name)=lower($2) AND status='ACTIVE'",
		classType, name).Scan(&id); err != nil {
		t.Fatalf("class %s/%s not found: %v", classType, name, err)
	}
	return id
}

// qaElectiveCSV builds the ELECTIVE template (08 §2.4-6: 学号、姓名、班级).
func qaElectiveCSV(lines ...string) []byte {
	body := "学号,姓名,班级\n"
	for _, line := range lines {
		body += line + "\n"
	}
	return []byte(body)
}

func TestQAImportUnion300Plus200(t *testing.T) {
	st := testutil.NewOrgStack(t)
	adminLines := make([]string, 0, 300)
	for i := 1; i <= 300; i++ {
		adminLines = append(adminLines, fmt.Sprintf("%s,学生%03d,信息学院,软件工程,QA-A%02d", qaStudentID(i), i, (i-1)/10+1))
	}
	adminLog := importRoster(t, st, rosterCSV(adminLines...), "qa-admin.csv")
	if adminLog.TotalRows != 300 || adminLog.InsertedRows != 300 || adminLog.UpdatedRows != 0 || adminLog.UnchangedRows != 0 {
		t.Fatalf("ADMIN import log = %+v", adminLog)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 300 {
		t.Fatalf("students after ADMIN import = %d, want 300", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE type='ADMIN' AND name LIKE 'QA-A%'"); got != 30 {
		t.Fatalf("ADMIN classes = %d, want 30", got)
	}

	electiveLines := make([]string, 0, 200)
	for i := 1; i <= 200; i++ {
		id := qaStudentID(i) // 前 50 与 ADMIN 重合
		if i > 50 {
			id = qaStudentID(300 + i) // 301..450：elective-only
		}
		electiveLines = append(electiveLines, fmt.Sprintf("%s,选课%03d,QA-E%02d", id, i, (i-1)/20+1))
	}
	electiveLog, err := st.Org.Roster.Import(context.Background(), adminActor(), app.ImportInput{
		Kind: "ELECTIVE", FileName: "qa-elective.csv", Data: qaElectiveCSV(electiveLines...),
	})
	if err != nil {
		t.Fatalf("ELECTIVE import: %v", err)
	}
	l := electiveLog.Import
	if l.TotalRows != 200 || l.InsertedRows != 150 || l.UpdatedRows != 50 || l.UnchangedRows != 0 {
		t.Fatalf("ELECTIVE import log = %+v (want 150 inserted / 50 updated)", l)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 450 {
		t.Fatalf("students after union = %d, want 450 (300 + 200 - 50 overlap)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id IS NOT NULL AND elective_class_id IS NOT NULL"); got != 50 {
		t.Fatalf("students with both classes = %d, want 50 (overlap)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id IS NULL AND elective_class_id IS NOT NULL"); got != 150 {
		t.Fatalf("elective-only students = %d, want 150", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE name LIKE 'QA-%'"); got != 40 {
		t.Fatalf("classes = %d, want 30 ADMIN + 10 ELECTIVE", got)
	}
	// ELECTIVE 不覆盖 ADMIN 姓名（08 §2.4-2）。
	var name string
	conn := testutil.Connect(t, st.DSN)
	if err := conn.QueryRow(context.Background(),
		"SELECT name FROM org.students WHERE student_id=$1", qaStudentID(1)).Scan(&name); err != nil {
		t.Fatalf("read overlap name: %v", err)
	}
	if name != "学生001" {
		t.Fatalf("overlap student name = %q, want ADMIN name 学生001 (ELECTIVE must not overwrite)", name)
	}
}

func TestQAImportRepeatAndNoAutomaticRemoval(t *testing.T) {
	st := testutil.NewOrgStack(t)
	both := rosterCSV(
		"2202600001,甲,信息,计科,QA-KEEP",
		"2202600002,乙,信息,计科,QA-KEEP",
	)
	first := importRoster(t, st, both, "qa-both.csv")
	if first.InsertedRows != 2 {
		t.Fatalf("first import = %+v", first)
	}
	again := importRoster(t, st, both, "qa-both.csv")
	if again.InsertedRows != 0 || again.UpdatedRows != 0 || again.UnchangedRows != 2 || again.TotalRows != 2 {
		t.Fatalf("repeat import = %+v, want all unchanged", again)
	}
	// 文件里没出现的学生保持原状（08 §2.4-2/07 §3.3 名单口径）。
	onlyA := rosterCSV("2202600001,甲,信息,计科,QA-KEEP")
	subset := importRoster(t, st, onlyA, "qa-subset.csv")
	if subset.TotalRows != 1 || subset.InsertedRows != 0 || subset.UpdatedRows != 0 || subset.UnchangedRows != 1 {
		t.Fatalf("subset import = %+v", subset)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 2 {
		t.Fatalf("students = %d, want 2 (absent students are never removed)", got)
	}
}

func TestQAClassArchiveMergeAndClaim(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	actor := adminActor()
	importRoster(t, st, rosterCSV(
		"2202600001,甲,信息,计科,QA-SRC",
		"2202600002,乙,信息,计科,QA-SRC",
	), "qa-src.csv")
	src := qaClassID(t, st, "ADMIN", "QA-SRC")

	// 有未认领学生 → 409 FAILED_PRECONDITION（修复点）。
	if _, err := st.Org.Classes.Archive(ctx, actor, src); err == nil {
		t.Fatal("archive with unclaimed students accepted")
	} else if code, ok := errorCodeAny(err); !ok || code != "FAILED_PRECONDITION" {
		t.Fatalf("archive-with-students code = %q/%v, want FAILED_PRECONDITION", code, ok)
	}

	target, err := st.Org.Classes.Create(ctx, actor, app.CreateClassInput{Type: "ADMIN", Name: "QA-TARGET"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	moved, err := st.Org.Classes.Merge(ctx, actor, app.MergeInput{SourceID: src, TargetID: target.ID})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if moved != 0 {
		t.Fatalf("moved_members = %d, want 0 (no claimed members; Q14 counts memberships only)", moved)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id=$1::uuid", target.ID); got != 2 {
		t.Fatalf("students in target = %d, want 2 (merge must move unclaimed students)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id=$1::uuid", src); got != 0 {
		t.Fatalf("students left in source = %d, want 0", got)
	}
	if _, err := st.Org.Classes.Merge(ctx, actor, app.MergeInput{SourceID: src, TargetID: target.ID}); err == nil {
		t.Fatal("repeat merge accepted")
	} else if code, ok := errorCodeAny(err); !ok || code != "FAILED_PRECONDITION" {
		t.Fatalf("repeat merge code = %q/%v, want FAILED_PRECONDITION (Q6)", code, ok)
	}

	// 合并后未认领学生可认领到目标班（08 §2.5-3）。
	claim, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: "2202600001", Name: "甲", Username: "qa_merge_claim", Password: "password-2026",
	})
	if err != nil {
		t.Fatalf("claim after merge: %v", err)
	}
	if claim.AdminClassID != target.ID || claim.ElectiveClassID != "" {
		t.Fatalf("claim result = %+v, want target admin class", claim)
	}
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: "2202600001", Name: "甲", Username: "qa_merge_claim2", Password: "password-2026",
	}); err == nil {
		t.Fatal("duplicate claim accepted")
	} else if code, ok := errorCodeAny(err); !ok || code != "ALREADY_EXISTS" {
		t.Fatalf("duplicate claim code = %q/%v, want ALREADY_EXISTS (Q6)", code, ok)
	}

	// 空班归档成功；重复归档幂等成功（Q7）；同名重建恢复同一行。
	empty, err := st.Org.Classes.Create(ctx, actor, app.CreateClassInput{Type: "ADMIN", Name: "QA-EMPTY"})
	if err != nil {
		t.Fatalf("create empty class: %v", err)
	}
	if _, err := st.Org.Classes.Archive(ctx, actor, empty.ID); err != nil {
		t.Fatalf("archive empty: %v", err)
	}
	if _, err := st.Org.Classes.Archive(ctx, actor, empty.ID); err != nil {
		t.Fatalf("repeat archive must be idempotent success (Q7): %v", err)
	}
	restored, err := st.Org.Classes.Create(ctx, actor, app.CreateClassInput{Type: "ADMIN", Name: "QA-EMPTY"})
	if err != nil {
		t.Fatalf("restore same-name class: %v", err)
	}
	if restored.ID != empty.ID || restored.Status != domain.ClassStatusActive {
		t.Fatalf("restored = %+v, want same id %s ACTIVE", restored, empty.ID)
	}
}


func TestQAImportUpdatesClaimedMembership(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	actor := adminActor()
	importRoster(t, st, rosterCSV("2202600001,甲,信息,计科,QA-M1"), "qa-m1.csv")
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: "2202600001", Name: "甲", Username: "qa_member", Password: "password-2026",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}

	// 已认领用户的 memberships 随 ADMIN 导入更新（08 §2.4-1）。
	importRoster(t, st, rosterCSV("2202600001,甲,信息,计科,QA-M2"), "qa-m2.csv")
	var adminClass, electiveClass *string
	conn := testutil.Connect(t, st.DSN)
	if err := conn.QueryRow(ctx, `
		SELECT m.admin_class_id::text, m.elective_class_id::text
		FROM org.memberships m JOIN iam.users u ON u.id=m.user_id
		WHERE u.student_id='2202600001'`).Scan(&adminClass, &electiveClass); err != nil {
		t.Fatalf("read membership: %v", err)
	}
	if adminClass == nil || *adminClass != qaClassID(t, st, "ADMIN", "QA-M2") {
		t.Fatalf("membership admin class = %v, want QA-M2", adminClass)
	}
	if electiveClass != nil {
		t.Fatalf("membership elective class = %v, want NULL before any elective import", *electiveClass)
	}

	// ELECTIVE 导入只更新选课列，不动行政列。
	elective := qaElectiveCSV("2202600001,甲,QA-ME")
	if _, err := st.Org.Roster.Import(ctx, actor, app.ImportInput{Kind: "ELECTIVE", FileName: "qa-me.csv", Data: elective}); err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if err := conn.QueryRow(ctx, `
		SELECT m.admin_class_id::text, m.elective_class_id::text
		FROM org.memberships m JOIN iam.users u ON u.id=m.user_id
		WHERE u.student_id='2202600001'`).Scan(&adminClass, &electiveClass); err != nil {
		t.Fatalf("read membership after elective: %v", err)
	}
	if adminClass == nil || *adminClass != qaClassID(t, st, "ADMIN", "QA-M2") {
		t.Fatalf("elective import changed the admin membership: %v", adminClass)
	}
	if electiveClass == nil || *electiveClass != qaClassID(t, st, "ELECTIVE", "QA-ME") {
		t.Fatalf("membership elective class = %v, want QA-ME", electiveClass)
	}
}

func TestQADBConstraints(t *testing.T) {
	st := testutil.NewOrgStack(t)
	importRoster(t, st, rosterCSV("2202600001,甲,信息,计科,QA-DB"), "qa-db.csv")
	classID := qaClassID(t, st, "ADMIN", "QA-DB")
	conn := testutil.Connect(t, st.DSN)
	ctx := context.Background()

	// 主键/学号唯一：重复插入 → 23505。
	_, err := conn.Exec(ctx,
		"INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2202600001','重复',$1::uuid)", classID)
	if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
		t.Fatalf("duplicate student insert err = %v, want SQLSTATE 23505", err)
	}
	// 两个班级都空 → CHECK 违反（23514）。
	_, err = conn.Exec(ctx,
		"INSERT INTO org.students (student_id, name) VALUES ('2202600099','无班')")
	if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23514" {
		t.Fatalf("null-classes insert err = %v, want SQLSTATE 23514", err)
	}
	// students 班级外键 RESTRICT：有学生引用时物理删班级 → 23503。
	_, err = conn.Exec(ctx, "DELETE FROM org.classes WHERE id=$1::uuid", classID)
	if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23503" {
		t.Fatalf("delete referenced class err = %v, want SQLSTATE 23503", err)
	}
}

func TestQAConcurrentClaimsSameStudent(t *testing.T) {
	st := testutil.NewOrgStack(t)
	importRoster(t, st, rosterCSV("2202600001,甲,信息,计科,QA-CLAIM"), "qa-claim.csv")
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = st.Org.Claims.Claim(ctx, app.ClaimInput{
				StudentID: "2202600001", Name: "甲",
				Username: fmt.Sprintf("qa_race_%d", idx), Password: "password-2026",
			})
		}(i)
	}
	wg.Wait()
	success := 0
	for _, err := range errs {
		if err == nil {
			success++
			continue
		}
		if code, ok := errorCodeAny(err); !ok || code != "ALREADY_EXISTS" {
			t.Fatalf("losing claim err = %v, want ALREADY_EXISTS (Q6)", err)
		}
	}
	if success != 1 {
		t.Fatalf("successful claims = %d, want exactly 1", success)
	}
	if got := countRows(t, st, "SELECT count(*) FROM iam.users WHERE student_id='2202600001'"); got != 1 {
		t.Fatalf("users with the student id = %d, want 1", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id=m.user_id WHERE u.student_id='2202600001'"); got != 1 {
		t.Fatalf("memberships = %d, want 1", got)
	}
}

func TestQAClaimUsesForShare(t *testing.T) {
	st := testutil.NewOrgStack(t)
	importRoster(t, st, rosterCSV("2202600001,张三,信息,计科,QA-LOCK"), "qa-lock.csv")
	ctx := context.Background()
	conn := testutil.Connect(t, st.DSN)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// 未提交的写入持有行锁：认领必须先等它，再读到新姓名。
	if _, err := tx.Exec(ctx, "UPDATE org.students SET name='张三丰' WHERE student_id='2202600001'"); err != nil {
		t.Fatalf("lock update: %v", err)
	}

	type claimOutcome struct {
		result app.ClaimResult
		err    error
	}
	done := make(chan claimOutcome, 1)
	go func() {
		result, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
			StudentID: "2202600001", Name: "张三丰", Username: "qa_for_share", Password: "password-2026",
		})
		done <- claimOutcome{result: result, err: err}
	}()

	select {
	case out := <-done:
		t.Fatalf("claim returned before the writer committed (err=%v); a plain SELECT or missing FOR SHARE would do that", out.err)
	case <-time.After(300 * time.Millisecond):
		// 阻塞中：说明认领读用了共享行锁（FOR SHARE）。提交后必须读到新姓名并成功。
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("claim after commit: %v (must see the committed name 张三丰)", out.err)
		}
		if out.result.Name != "张三丰" {
			t.Fatalf("claim saw %q, want 张三丰", out.result.Name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("claim never completed after the writer committed")
	}
}

func TestQAConcurrentImportsSameNewClass(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	files := [][]byte{
		rosterCSV("2202600001,甲,信息,计科,QA-RACE-CLASS"),
		rosterCSV("2202600002,乙,信息,计科,QA-RACE-CLASS"),
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range files {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
				Kind: "ADMIN", FileName: fmt.Sprintf("qa-race-%d.csv", idx), Data: files[idx],
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent import %d: %v", i, err)
		}
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 2 {
		t.Fatalf("students = %d, want 2", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE type='ADMIN' AND name='QA-RACE-CLASS'"); got != 1 {
		t.Fatalf("same-name classes = %d, want exactly 1 (import lock + partial unique index)", got)
	}
}
