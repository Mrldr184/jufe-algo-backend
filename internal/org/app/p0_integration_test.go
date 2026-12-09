package app_test

// ORG P0 集成测试（task-37 第二批）：只靠真实 PostgreSQL 才能证明的约束/事务/并发语义。
// 输入清单：.tmp/w2/ORG-INTEGRATION-CHECKLIST.md（task-42 交付）。
//
// 位置说明：放在 internal/org/app 旁边（外部测试包 app_test），因为需要
// internal/org/internal/domain.CodeOf 做错误码断言，而 test/** 受 Go internal 规则
// 限制无法 import 该包。装配仍走导出的组合根 iam.New / org.New（testutil.NewOrgStack），
// 未设 JUFE_TEST_POSTGRES_DSN 时整体 skip（PR 档无 DB）。

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"jufe-algo/internal/org"
	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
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

// preview creates a PREVIEWED batch and returns its id.
func preview(t *testing.T, st *testutil.OrgStack, payload []byte, fileName string) string {
	t.Helper()
	result, err := st.Org.Roster.Preview(context.Background(), adminActor(), app.PreviewInput{
		Kind: "ADMIN", FileName: fileName, Data: payload,
	})
	if err != nil {
		t.Fatalf("preview %s: %v", fileName, err)
	}
	if result.Batch.ID == "" {
		t.Fatalf("preview returned an empty batch id")
	}
	return result.Batch.ID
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

// TestP0CommitConcurrentCASOnlyOneWins covers checklist §1.1 + §1.3.
func TestP0CommitConcurrentCASOnlyOneWins(t *testing.T) {
	st := testutil.NewOrgStack(t)
	batchID := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-221"), "concurrent.csv")

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, results[idx] = st.Org.Roster.Commit(context.Background(), adminActor(), batchID)
		}(i)
	}
	wg.Wait()

	success, conflicts := 0, 0
	for _, err := range results {
		if err == nil {
			success++
			continue
		}
		// 并发 CAS 未命中是状态冲突，按 08 §0 / private.yaml#patchRosterImport
		// 返回 FAILED_PRECONDITION（不是重复资源 ALREADY_EXISTS）。
		code, ok := domain.CodeOf(err)
		if !ok || code != "FAILED_PRECONDITION" {
			t.Fatalf("unexpected commit error: %v", err)
		}
		conflicts++
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflicts=%d, want exactly one winner and one 409 (checklist 1)", success, conflicts)
	}

	// 状态只能置一次；committed_at 与 entries.committed_at 均非空。
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_batches WHERE id=$1 AND status='COMMITTED' AND committed_at IS NOT NULL", batchID); got != 1 {
		t.Fatalf("batch status/committed_at wrong (%d matching rows)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_entries WHERE batch_id=$1 AND committed_at IS NULL", batchID); got != 0 {
		t.Fatalf("%d entries still have committed_at NULL after commit", got)
	}

	// 提交后再 commit 一次 → 409 FAILED_PRECONDITION，且不产生第二套 memberships/classes。
	_, err := st.Org.Roster.Commit(context.Background(), adminActor(), batchID)
	requireCode(t, err, "FAILED_PRECONDITION")
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE name='SE-221'"); got != 1 {
		t.Fatalf("class rows = %d after repeated commit, want 1", got)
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

// TestP0CommitRollsBackOnMidwayFailure covers checklist §2.4: a mid-transaction
// failure must roll everything back (real ROLLBACK, not an immediateTx fake).
func TestP0CommitRollsBackOnMidwayFailure(t *testing.T) {
	st := testutil.NewOrgStack(t)
	batchID := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-ROLLBACK"), "rollback.csv")

	broken := org.New(org.Deps{
		Database:   st.DB,
		Clock:      clock.System{},
		Logger:     st.Log,
		IAMReader:  failingIAMReader{inner: st.IAM.Reader, err: errors.New("iam reader exploded")},
		UserReader: st.IAM.Reader,
		Registrar:  st.IAM.Registration,
		Sessions:   emptySession{},
	})
	if _, err := broken.Roster.Commit(context.Background(), adminActor(), batchID); err == nil {
		t.Fatalf("commit must fail when the IAM reader errors")
	}

	if got := countRows(t, st, "SELECT count(*) FROM org.roster_batches WHERE id=$1 AND status='PREVIEWED'", batchID); got != 1 {
		t.Fatalf("batch must stay PREVIEWED after rollback (%d matching rows)", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.roster_entries WHERE batch_id=$1 AND committed_at IS NOT NULL", batchID); got != 0 {
		t.Fatalf("%d entries were stamped despite rollback", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE name='SE-ROLLBACK'"); got != 0 {
		t.Fatalf("class was created despite rollback (checklist 4)")
	}
}

// TestP0RosterSHADedup covers checklist §3.7.
func TestP0RosterSHADedup(t *testing.T) {
	st := testutil.NewOrgStack(t)
	payload := rosterCSV("2202506853,张三,信息,计科,SE-SHA")
	_ = preview(t, st, payload, "dup-a.csv")

	_, err := st.Org.Roster.Preview(context.Background(), adminActor(), app.PreviewInput{
		Kind: "ADMIN", FileName: "dup-b.csv", Data: payload,
	})
	requireCode(t, err, "ALREADY_EXISTS")

	if _, err := st.Org.Roster.Preview(context.Background(), adminActor(), app.PreviewInput{
		Kind: "ADMIN", FileName: "dup-c.csv",
		Data: rosterCSV("2202506854,李四,信息,计科,SE-SHA2"),
	}); err != nil {
		t.Fatalf("different content must be accepted: %v", err)
	}
}

// TestP0ArchivedClassRestoredWithSameID covers checklist §3.9.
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
		t.Fatalf("revived id = %s, want the archived row %s (checklist 9)", revived.ID, created.ID)
	}
	if !revived.IsActive() {
		t.Fatalf("revived status = %s, want ACTIVE", revived.Status)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.classes WHERE lower(name)=lower('SE-REVIVE')"); got != 1 {
		t.Fatalf("class rows = %d, want 1 (no duplicate ACTIVE rows)", got)
	}
}

// TestP0ClaimConcurrentOnlyOneWins covers checklist §3.12 / §5.18.
func TestP0ClaimConcurrentOnlyOneWins(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	batchID := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-CLAIM"), "claim.csv")
	if _, err := st.Org.Roster.Commit(ctx, adminActor(), batchID); err != nil {
		t.Fatalf("commit roster: %v", err)
	}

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
		if !ok || (code != "ALREADY_EXISTS" && code != "FAILED_PRECONDITION") {
			t.Fatalf("unexpected claim error (code=%q ok=%v): %v", code, ok, err)
		}
	}
	if success != 1 {
		t.Fatalf("successful claims = %d, want exactly 1 (checklist 12/18)", success)
	}
	if got := countRows(t, st, "SELECT count(*) FROM iam.users WHERE student_id='2202506853'"); got != 1 {
		t.Fatalf("user rows = %d, want 1", got)
	}
	if got := countRows(t, st, "SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id=m.user_id WHERE u.student_id='2202506853'"); got != 1 {
		t.Fatalf("membership rows = %d, want 1", got)
	}
}

// TestP0LatestCommittedBaseline covers checklist §4.13/§4.14: only COMMITTED
// entries feed the baseline; the newest commit wins.
func TestP0LatestCommittedBaseline(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	first := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-A"), "a.csv")
	if _, err := st.Org.Roster.Commit(ctx, adminActor(), first); err != nil {
		t.Fatalf("commit A: %v", err)
	}
	second := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-B"), "b.csv")
	if _, err := st.Org.Roster.Commit(ctx, adminActor(), second); err != nil {
		t.Fatalf("commit B: %v", err)
	}
	// 只预览、不提交的第三批不得改变基线。
	_ = preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-C"), "c.csv")

	// 学生尚未认领 → 先认领，再读 Reader 投影。
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: "2202506853", Name: "张三", Username: "baseline_user", Password: "baseline-password-2026",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	conn := testutil.Connect(t, st.DSN)
	var userID string
	if err := conn.QueryRow(ctx, "SELECT id::text FROM iam.users WHERE student_id='2202506853'").Scan(&userID); err != nil {
		t.Fatalf("read user id: %v", err)
	}
	orgView, err := st.Org.Reader.GetUserOrg(ctx, userID)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if orgView.AdminClass == nil {
		t.Fatalf("membership missing after claim")
	}
	if orgView.AdminClass.Name != "SE-B" {
		t.Fatalf("baseline class = %q, want SE-B (PREVIEWED 批次不参与基线)", orgView.AdminClass.Name)
	}
}

// TestP0ClaimErrorMapping covers checklist §5.18: 404 / 422 / 400 / 409.
func TestP0ClaimErrorMapping(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	// 404：名单里没有这个学号。
	_, err := st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202509999", Name: "无名", Username: "nobody", Password: "password-2026-ok"})
	requireCode(t, err, "NOT_FOUND")

	batchID := preview(t, st, rosterCSV("2202506853,张三,信息,计科,SE-ERR"), "err.csv")
	if _, err := st.Org.Roster.Commit(ctx, adminActor(), batchID); err != nil {
		t.Fatalf("commit: %v", err)
	}
	// 422：姓名不符。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506853", Name: "李四", Username: "wrongname", Password: "password-2026-ok"})
	requireCode(t, err, "UNPROCESSABLE")
	// 400：学号格式非法（7 位不以 0 开头）。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "1256853", Name: "张三", Username: "badfmt", Password: "password-2026-ok"})
	requireCode(t, err, "INVALID_ARGUMENT")
	// 首次认领成功（7 位输入归一）。
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "0256853", Name: "张三", Username: "ok_user", Password: "password-2026-ok"}); err != nil {
		t.Fatalf("first claim must succeed: %v", err)
	}
	// 409：重复认领。
	_, err = st.Org.Claims.Claim(ctx, app.ClaimInput{StudentID: "2202506853", Name: "张三", Username: "ok_user2", Password: "password-2026-ok"})
	if err == nil {
		t.Fatalf("duplicate claim must fail")
	}
	if code, ok := errorCodeAny(err); !ok || (code != "ALREADY_EXISTS" && code != "FAILED_PRECONDITION") {
		t.Fatalf("duplicate claim code = %q, want ALREADY_EXISTS (err=%v)", code, err)
	}
}

// TestP0MembershipsHideNothingButCountsMembers covers checklist §6.19: member counting
// per column (archive guard depends on it).
func TestP0MembershipsCountPerColumn(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()

	class, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ADMIN", Name: "SE-COUNT"})
	if err != nil {
		t.Fatalf("create class: %v", err)
	}
	// 无成员时可归档。
	if _, err := st.Org.Classes.Archive(ctx, adminActor(), class.ID); err != nil {
		t.Fatalf("archiving an empty class must succeed: %v", err)
	}
	// 有成员时禁归档：先恢复，再加一个成员。
	revived, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ADMIN", Name: "SE-COUNT"})
	if err != nil {
		t.Fatalf("re-create class: %v", err)
	}
	conn := testutil.Connect(t, st.DSN)
	var userID string
	if err := conn.QueryRow(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES (gen_random_uuid(), 'count_member', '成员', 'STUDENT', 'ACTIVE', '2202507777', 'x')
		RETURNING id::text`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1,$2)", userID, revived.ID); err != nil {
		t.Fatalf("insert membership: %v", err)
	}
	_, err = st.Org.Classes.Archive(ctx, adminActor(), revived.ID)
	requireCode(t, err, "FAILED_PRECONDITION")
}
