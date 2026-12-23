package app_test

// ORG P0 集成测试：只靠真实 PostgreSQL 才能证明的迁移/事务/并发语义。
//
// 位置说明：放在 internal/org/app 旁边（外部测试包 app_test），因为需要
// internal/org/internal/domain.CodeOf 做错误码断言，而 test/** 受 Go internal 规则
// 限制无法 import 该包。装配仍走导出的组合根 iam.New / org.New（testutil.NewOrgStack），
// 未设 JUFE_TEST_POSTGRES_DSN 时整体 skip（PR 档无 DB）。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"jufe-algo/internal/org"
	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/test/testutil"
)

const adminActorID = "0192f0c4-7a3b-7c4d-8e9f-000000000001"

func adminActor() app.Actor {
	return app.Actor{ID: adminActorID, Name: "管理员", Role: "ADMIN"}
}

// emptySession satisfies ORG's required session port for stack assemblies that
// never call the private HTTP handlers (use-case tests pass their actor directly).
type emptySession struct{}

func (emptySession) UserID(context.Context) string { return "" }

// rosterCSV builds an ADMIN roster file (UTF-8 BOM + header + data rows).
func rosterCSV(lines ...string) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xEF, 0xBB, 0xBF})
	b.WriteString("学号,姓名,学院,专业,班级\n")
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.Bytes()
}

// importRoster imports one ADMIN file and returns its log.
func importRoster(t *testing.T, st *testutil.OrgStack, payload []byte, fileName string) app.RosterImport {
	t.Helper()
	result, err := st.Org.Roster.Import(context.Background(), adminActor(), app.ImportInput{
		Kind: "ADMIN", FileName: fileName, Data: payload,
	})
	if err != nil {
		t.Fatalf("import %s: %v", fileName, err)
	}
	if result.Import.ID == "" {
		t.Fatalf("import returned an empty log id")
	}
	return result.Import
}

// requireCode asserts the domain problem code.
func requireCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", want)
	}
	code, ok := domain.CodeOf(err)
	if !ok {
		t.Fatalf("error is not a coded domain error: %v", err)
	}
	if code != want {
		t.Fatalf("code = %q, want %q (err=%v)", code, want, err)
	}
}

// errorCodeAny extracts a problem code from either an ORG domain error
// (domain.CodeOf) or an IAM-layer problem error, whose message carries the shape
// "ALREADY_EXISTS (409): ...". Cross-domain calls may return either kind, so the
// tests must not care which layer produced the rejection.
func errorCodeAny(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	if code, ok := domain.CodeOf(err); ok {
		return code, true
	}
	msg := err.Error()
	if idx := strings.Index(msg, " ("); idx > 0 {
		candidate := msg[:idx]
		if candidate == strings.ToUpper(candidate) && !strings.ContainsAny(candidate, " ") {
			return candidate, true
		}
	}
	return "", false
}

// countRows runs a single scalar count against the stack database.
func countRows(t *testing.T, st *testutil.OrgStack, query string, args ...any) int {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	var n int
	if err := conn.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

// TestP0ImportSerializedAndIdempotent covers the import lock and the
// repeated-file semantics: two imports never interleave, and the same file twice
// changes nothing (unchanged count, no error, no second student row).
func TestP0ImportSerializedAndIdempotent(t *testing.T) {
	st := testutil.NewOrgStack(t)
	payload := rosterCSV("2202506853,张三,信息,计科,SE-IMPORT")

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, results[idx] = st.Org.Roster.Import(context.Background(), adminActor(), app.ImportInput{
				Kind: "ADMIN", FileName: "import.csv", Data: payload,
			})
		}(i)
	}
	wg.Wait()
	for i, err := range results {
		if err != nil {
			t.Fatalf("concurrent import %d failed: %v", i, err)
		}
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE student_id='2202506853'"); got != 1 {
		t.Fatalf("students = %d, want 1", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_imports WHERE status='SUCCEEDED'"); got != 2 {
		t.Fatalf("succeeded import logs = %d, want 2", got)
	}
	if got := countRows(t, st, "SELECT coalesce(sum(unchanged_rows),0) FROM org.roster_imports WHERE status='SUCCEEDED'"); got != 1 {
		t.Fatalf("unchanged rows total = %d, want 1 (second import is a no-op)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE name='SE-IMPORT'"); got != 1 {
		t.Fatalf("class rows = %d, want 1", got)
	}
}

// failingIAMReader wraps the real reader and fails on demand (rollback probe).
type failingIAMReader struct {
	inner app.IAMReader
	err   error
}

func (f failingIAMReader) GetUsersByStudentIDs(ctx context.Context, ids []string) (map[string]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.inner.GetUsersByStudentIDs(ctx, ids)
}

// TestP0ImportRollsBackOnMidwayFailure covers the all-or-nothing rule: a failure
// after classes/students were written must leave nothing behind (real ROLLBACK).
func TestP0ImportRollsBackOnMidwayFailure(t *testing.T) {
	st := testutil.NewOrgStack(t)

	broken := org.New(org.Deps{
		Database:   st.DB,
		Clock:      clock.System{},
		Logger:     st.Log,
		IAMReader:  failingIAMReader{inner: st.IAM.Reader, err: errors.New("iam reader exploded")},
		UserReader: st.IAM.Reader,
		Registrar:  st.IAM.Registration,
		Sessions:   emptySession{},
	})
	_, err := broken.Roster.Import(context.Background(), adminActor(), app.ImportInput{
		Kind: "ADMIN", FileName: "rollback.csv", Data: rosterCSV("2202506853,张三,信息,计科,SE-ROLLBACK"),
	})
	if err == nil {
		t.Fatalf("import must fail when the IAM reader errors")
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE name='SE-ROLLBACK'"); got != 0 {
		t.Fatalf("class was created despite rollback (%d rows)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE student_id='2202506853'"); got != 0 {
		t.Fatalf("student was written despite rollback (%d rows)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_imports"); got != 0 {
		t.Fatalf("import log was written despite rollback (%d rows)", got)
	}
}

// TestP0FailedValidationLeavesOnlyLog covers 422 + FAILED log: no student is
// written, and the log keeps file+line for the admin.
func TestP0FailedValidationLeavesOnlyLog(t *testing.T) {
	st := testutil.NewOrgStack(t)
	_, err := st.Org.Roster.Import(context.Background(), adminActor(), app.ImportInput{
		Kind: "ADMIN", FileName: "dup.csv",
		Data: rosterCSV("2202506853,张三,信息,计科,SE-DUP", "2202506853,张三,信息,计科,SE-DUP2"),
	})
	requireCode(t, err, "UNPROCESSABLE")
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 0 {
		t.Fatalf("students = %d, want 0", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_imports WHERE status='FAILED' AND error_message LIKE '%dup.csv%第 3 行%'"); got != 1 {
		t.Fatalf("FAILED log with file+row = %d, want 1", got)
	}
}

// TestP0ArchivedClassRestoredWithSameID covers the revive rule (《班级与名单》 #1).
func TestP0ArchivedClassRestoredWithSameID(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	created, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{
		Type: "ADMIN", Name: "SE-REVIVE", College: "信息", Major: "计科",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := st.Org.Classes.Archive(ctx, adminActor(), created.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	revived, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{
		Type: "ADMIN", Name: "SE-REVIVE", College: "信息", Major: "计科",
	})
	if err != nil {
		t.Fatalf("re-create: %v", err)
	}
	if revived.ID != created.ID {
		t.Fatalf("revived id = %s, want the archived row %s", revived.ID, created.ID)
	}
	if !revived.IsActive() {
		t.Fatalf("revived status = %s, want ACTIVE", revived.Status)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE lower(name)=lower('SE-REVIVE')"); got != 1 {
		t.Fatalf("class rows = %d, want 1 (no duplicate ACTIVE rows)", got)
	}
}

// TestP0ImportAdminElectiveUnion covers the acceptance scenario: 300 ADMIN rows
// plus 200 ELECTIVE rows produce 400 students; the 100 overlaps carry both
// classes, the 100 elective-only rows have no administrative class, and a repeat
// import changes nothing.
func TestP0ImportAdminElectiveUnion(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	var admin, elective strings.Builder
	admin.WriteString("学号,姓名,学院,专业,班级\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&admin, "%s,学生%03d,信息,计科,SE-UNION-A\n", unionStudentID(i), i)
	}
	elective.WriteString("学号,姓名,班级\n")
	for i := 100; i < 200; i++ { // 100 行与行政班重合
		fmt.Fprintf(&elective, "%s,学生%03d,SE-UNION-E\n", unionStudentID(100+(i-100)), i)
	}
	for i := 300; i < 400; i++ { // 100 行只有选课班
		fmt.Fprintf(&elective, "%s,学生%03d,SE-UNION-E\n", unionStudentID(i), i)
	}

	adminLog, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ADMIN", FileName: "union-admin.csv", Data: []byte(admin.String()),
	})
	if err != nil {
		t.Fatalf("admin import: %v", err)
	}
	if adminLog.Import.InsertedRows != 300 || adminLog.Import.TotalRows != 300 {
		t.Fatalf("admin log = %+v, want 300 inserted", adminLog.Import)
	}
	electiveLog, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ELECTIVE", FileName: "union-elective.csv", Data: []byte(elective.String()),
	})
	if err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if electiveLog.Import.InsertedRows != 100 || electiveLog.Import.UpdatedRows != 100 ||
		electiveLog.Import.UnchangedRows != 0 || electiveLog.Import.TotalRows != 200 {
		t.Fatalf("elective log = %+v, want 100 inserted / 100 updated", electiveLog.Import)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 400 {
		t.Fatalf("students = %d, want the union 400", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM org.students WHERE admin_class_id IS NOT NULL`); got != 300 {
		t.Fatalf("students with an admin class = %d, want 300", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM org.students WHERE elective_class_id IS NOT NULL`); got != 200 {
		t.Fatalf("students with an elective class = %d, want 200", got)
	}
	if got := countRows(t, st, `SELECT count(*) FROM org.students WHERE admin_class_id IS NULL AND elective_class_id IS NOT NULL`); got != 100 {
		t.Fatalf("elective-only students = %d, want 100", got)
	}

	// 重复导入两份文件：结果不变（全部 unchanged），学生数仍是 400。
	again, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ADMIN", FileName: "union-admin.csv", Data: []byte(admin.String()),
	})
	if err != nil || again.Import.UnchangedRows != 300 {
		t.Fatalf("repeat admin import = %+v (%v), want 300 unchanged", again.Import, err)
	}
	again, err = st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ELECTIVE", FileName: "union-elective.csv", Data: []byte(elective.String()),
	})
	if err != nil || again.Import.UnchangedRows != 200 {
		t.Fatalf("repeat elective import = %+v (%v), want 200 unchanged", again.Import, err)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students"); got != 400 {
		t.Fatalf("students after repeat = %d, want 400", got)
	}
}

// unionStudentID builds a canonical 10-digit id for the 300+200 fixture.
func unionStudentID(i int) string { return fmt.Sprintf("22025%05d", i) }

// TestP0AdminImportSyncsClaimedUserName covers 《班级与名单》: an ADMIN import updates
// claimed users' display names in the same transaction; ELECTIVE does not; a
// soft-deleted user is skipped (re-claiming takes the name from the roster again).
func TestP0AdminImportSyncsClaimedUserName(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	importRoster(t, st, rosterCSV("2202506853,张三,信息,计科,SE-NAME"), "name-a.csv")
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: "2202506853", Name: "张三", Username: "name_sync_user", Password: "name-sync-password-2026",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	conn := testutil.Connect(t, st.DSN)
	var userID string
	if err := conn.QueryRow(ctx, "SELECT id::text FROM iam.users WHERE username='name_sync_user'").Scan(&userID); err != nil {
		t.Fatalf("load user: %v", err)
	}
	// ADMIN 重导改名 → users.name 同步。
	importRoster(t, st, rosterCSV("2202506853,张三丰,信息,计科,SE-NAME"), "name-b.csv")
	if got := queryName(t, st, userID); got != "张三丰" {
		t.Fatalf("name after ADMIN import = %q, want 张三丰", got)
	}
	// ELECTIVE 导入不改姓名。
	elective := []byte("学号,姓名,班级\n2202506853,别的名字,SE-NAME-E\n")
	if _, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ELECTIVE", FileName: "name-e.csv", Data: elective,
	}); err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if got := queryName(t, st, userID); got != "张三丰" {
		t.Fatalf("name after ELECTIVE import = %q, want 张三丰", got)
	}
	// 软删后再次 ADMIN 导入：已删用户不参与同步，行内旧名保留。
	if err := st.IAM.Deletion.DeleteUser(ctx, authz.Principal{UserID: adminActorID, Role: authz.RoleAdmin}, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	importRoster(t, st, rosterCSV("2202506853,王五,信息,计科,SE-NAME"), "name-c.csv")
	if got := queryName(t, st, userID); got != "张三丰" {
		t.Fatalf("soft-deleted user name = %q, want 张三丰 (同步跳过软删用户)", got)
	}
}

// queryName reads iam.users.name for one id (including soft-deleted rows).
func queryName(t *testing.T, st *testutil.OrgStack, userID string) string {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	var name string
	if err := conn.QueryRow(context.Background(), "SELECT name FROM iam.users WHERE id=$1", userID).Scan(&name); err != nil {
		t.Fatalf("query user name: %v", err)
	}
	return name
}

// TestP0ClaimConcurrentOnlyOneWins covers concurrent claim serialization.
func TestP0ClaimConcurrentOnlyOneWins(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	importRoster(t, st, rosterCSV("2202506853,张三,信息,计科,SE-CLAIM"), "claim.csv")

	claim := app.ClaimInput{StudentID: "2202506853", Name: "张三", Username: "claim_user", Password: "claim-password-2026"}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = st.Org.Claims.Claim(ctx, claim)
		}(i)
	}
	wg.Wait()

	success := 0
	for _, err := range errs {
		if err == nil {
			success++
			continue
		}
		code, ok := errorCodeAny(err)
		if !ok || code != "ALREADY_EXISTS" {
			t.Fatalf("loser of a concurrent claim must get 409 ALREADY_EXISTS (code=%q ok=%v): %v", code, ok, err)
		}
	}
	if success != 1 {
		t.Fatalf("successful claims = %d, want exactly 1", success)
	}
	if got := countRows(t, st, "SELECT count(*) FROM iam.users WHERE student_id='2202506853'"); got != 1 {
		t.Fatalf("user rows = %d, want 1", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id=m.user_id WHERE u.student_id='2202506853'"); got != 1 {
		t.Fatalf("membership rows = %d, want 1", got)
	}
}

// TestP0ClaimErrorMapping covers 404 / 422 / 400 / 409.
func TestP0ClaimErrorMapping(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	// 404：名单里没有这个学号。
	_, err := st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202509999", Name: "无名", Username: "nobody", Password: "password-2026-ok"})
	requireCode(t, err, "NOT_FOUND")

	importRoster(t, st, rosterCSV("2202506853,张三,信息,计科,SE-ERR"), "err.csv")
	// 422：姓名不符。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506853", Name: "李四", Username: "wrongname", Password: "password-2026-ok"})
	requireCode(t, err, "UNPROCESSABLE")
	// 400：7 位学号不再归一，直接拒绝。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "0256853", Name: "张三", Username: "badfmt", Password: "password-2026-ok"})
	requireCode(t, err, "INVALID_ARGUMENT")
	// 首次认领成功。
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506853", Name: "张三", Username: "ok_user", Password: "password-2026-ok"}); err != nil {
		t.Fatalf("first claim must succeed: %v", err)
	}
	// 409：重复认领。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506853", Name: "张三", Username: "ok_user2", Password: "password-2026-ok"})
	if err == nil {
		t.Fatalf("duplicate claim must fail")
	}
	if code, ok := errorCodeAny(err); !ok || code != "ALREADY_EXISTS" {
		t.Fatalf("duplicate claim code = %q, want only ALREADY_EXISTS (err=%v)", code, err)
	}
}

// TestP0ArchiveBlockedByUnclaimedStudent covers the fixed defect: a class whose
// only references are unclaimed roster students must not archive.
func TestP0ArchiveBlockedByUnclaimedStudent(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	importRoster(t, st, rosterCSV("2202506853,张三,信息,计科,SE-ARCH"), "arch.csv")
	classPage, err := st.Org.Classes.List(ctx, app.ListQuery{Type: "ADMIN", Limit: 100})
	class := classPage.Items
	if err != nil || len(class) == 0 {
		t.Fatalf("list classes: %v (%d rows)", err, len(class))
	}
	var sourceID string
	for _, item := range class {
		if item.Name == "SE-ARCH" {
			sourceID = item.ID
		}
	}
	if sourceID == "" {
		t.Fatalf("imported class not found")
	}
	_, err = st.Org.Classes.Archive(ctx, adminActor(), sourceID)
	requireCode(t, err, "FAILED_PRECONDITION")
}

// TestP0MergeMovesUnclaimedStudents covers merge semantics: roster students and
// memberships move to the target, the source archives with zero references, and
// an unclaimed student can claim into the target class afterwards.
func TestP0MergeMovesUnclaimedStudents(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	importRoster(t, st, rosterCSV(
		"2202506853,张三,信息,计科,SE-SRC",
		"2202506854,李四,信息,计科,SE-SRC",
	), "merge.csv")
	classesPage, err := st.Org.Classes.List(ctx, app.ListQuery{Type: "ADMIN", Limit: 100})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	classes := classesPage.Items
	var sourceID string
	for _, item := range classes {
		if item.Name == "SE-SRC" {
			sourceID = item.ID
		}
	}
	if sourceID == "" {
		t.Fatalf("source class missing")
	}
	target, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ADMIN", Name: "SE-DST"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	if _, err := st.Org.Classes.Merge(ctx, adminActor(), app.MergeInput{SourceID: sourceID, TargetID: target.ID}); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id=$1", sourceID); got != 0 {
		t.Fatalf("source students = %d, want 0", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.students WHERE admin_class_id=$1", target.ID); got != 2 {
		t.Fatalf("target students = %d, want 2", got)
	}
	// 未认领学生合并后可认领到目标班。
	result, err := st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506854", Name: "李四", Username: "merge_user", Password: "merge-password-2026"})
	if err != nil {
		t.Fatalf("claim after merge: %v", err)
	}
	if result.AdminClassID != target.ID {
		t.Fatalf("claim admin class = %q, want target %q", result.AdminClassID, target.ID)
	}
}
