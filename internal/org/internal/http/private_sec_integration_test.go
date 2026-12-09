package http_test

// ORG P0 security integration tests (real PostgreSQL, JUFE_TEST_POSTGRES_DSN).
//
// Covers the project owner ruling for W5 ORG: the six management writes must reject every
// non-ADMIN role with 403 (problem+json PERMISSION_DENIED) and leave no side
// effect, while an ADMIN write must succeed and persist a truthful audit row
// (real actor id / name snapshot / role / request id, PII-free detail) plus the
// real operator as roster_batches.uploaded_by.
//
// Without JUFE_TEST_POSTGRES_DSN the stack helper skips (PR tier has no DB).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/adm"
	"jufe-algo/internal/org"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

// fakeSession is a controllable SessionReader (the real one is *session.Manager).
type fakeSession struct{ userID string }

func (f *fakeSession) UserID(context.Context) string { return f.userID }

func newSecModule(t *testing.T, st *testutil.OrgStack, session *fakeSession) *org.Module {
	t.Helper()
	return org.New(org.Deps{
		Database:   st.DB,
		Clock:      clock.System{},
		Audit:      adm.NewAuditWriter(st.DB.Pool(), st.Log),
		Logger:     st.Log,
		IAMReader:  st.IAM.Reader,
		UserReader: st.IAM.Reader,
		Registrar:  st.IAM.Registration,
		Sessions:   session,
	})
}

// seedUser inserts a real iam.users row so the handler can resolve the actor.
func seedUser(t *testing.T, st *testutil.OrgStack, username, name, role string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := st.DB.Pool().Exec(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES ($1::uuid, $2, $3, $4, 'ACTIVE', 'x')`,
		id, username, name, role); err != nil {
		t.Fatalf("seed user %q: %v", username, err)
	}
	return id
}

// rosterCSV builds an ADMIN roster file (UTF-8 BOM + header + one row).
func rosterCSV(studentID, name, className string) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xEF, 0xBB, 0xBF})
	b.WriteString("学号,姓名,学院,专业,班级\n")
	fmt.Fprintf(&b, "%s,%s,信息,计科,%s\n", studentID, name, className)
	return b.Bytes()
}

// rosterUpload builds the multipart body PostRosterImport expects.
func rosterUpload(t *testing.T, kind, fileName string, data []byte) *multipart.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("kind", kind); err != nil {
		t.Fatalf("write kind field: %v", err)
	}
	part, err := w.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return multipart.NewReader(&buf, w.Boundary())
}

// managementCalls enumerates the six contract management writes.
//
// Each entry invokes exactly one handler with a syntactically valid request, so a
// 403 can only come from authorization (never from body validation).
func managementCalls(t *testing.T) []struct {
	name   string
	invoke func(context.Context, *org.PrivateOrgHandler) error
} {
	t.Helper()
	randomID := func() openapi_types.UUID { return openapi_types.UUID(uuid.New()) }
	return []struct {
		name   string
		invoke func(context.Context, *org.PrivateOrgHandler) error
	}{
		{"POST /api/classes", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			_, err := h.PostClass(ctx, privateapi.PostClassRequestObject{
				Body: &privateapi.PostClassJSONRequestBody{Type: privateapi.ClassTypeADMIN, Name: "SE-SEC-DENIED"},
			})
			return err
		}},
		{"PATCH /api/classes/{id}", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			name := "SE-SEC-DENIED-2"
			_, err := h.PatchClass(ctx, privateapi.PatchClassRequestObject{
				Id: randomID(), Body: &privateapi.PatchClassJSONRequestBody{Name: &name},
			})
			return err
		}},
		{"DELETE /api/classes/{id}", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			_, err := h.DeleteClass(ctx, privateapi.DeleteClassRequestObject{Id: randomID()})
			return err
		}},
		{"POST /api/class-merges", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			_, err := h.PostClassMerge(ctx, privateapi.PostClassMergeRequestObject{
				Body: &privateapi.PostClassMergeJSONRequestBody{SourceClassId: randomID(), TargetClassId: randomID()},
			})
			return err
		}},
		{"POST /api/roster-imports", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			_, err := h.PostRosterImport(ctx, privateapi.PostRosterImportRequestObject{
				Body: rosterUpload(t, "ADMIN", "denied.csv", rosterCSV("2202506860", "李四", "SE-SEC-DENIED")),
			})
			return err
		}},
		{"PATCH /api/roster-imports/{id}", func(ctx context.Context, h *org.PrivateOrgHandler) error {
			_, err := h.PatchRosterImport(ctx, privateapi.PatchRosterImportRequestObject{
				Id:   randomID(),
				Body: &privateapi.PatchRosterImportJSONRequestBody{Status: privateapi.RosterImportCommitStatusCOMMITTED},
			})
			return err
		}},
	}
}

// requireProblem asserts the boundary problem status/code.
func requireProblem(t *testing.T, err error, status int, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem %d %s, got nil", status, code)
	}
	p := problem.AsError(err)
	if p == nil {
		t.Fatalf("error is not a problem error: %v", err)
	}
	if p.Status != status || p.Code != code {
		t.Fatalf("problem = %d/%s, want %d/%s (err=%v)", p.Status, p.Code, status, code, err)
	}
}

// countRows runs one scalar count.
func countRows(t *testing.T, st *testutil.OrgStack, query string, args ...any) int {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	var n int
	if err := conn.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// auditRecord is one ops.operation_logs row projection.
type auditRecord struct {
	actorID   *string
	actorName string
	actorRole *string
	requestID *string
	detail    string
}

func queryAudit(t *testing.T, st *testutil.OrgStack, action string) []auditRecord {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	rows, err := conn.Query(context.Background(), `
		SELECT actor_id::text, actor_name, actor_role, request_id, detail::text
		FROM ops.operation_logs
		WHERE action = $1
		ORDER BY created_at, id`, action)
	if err != nil {
		t.Fatalf("query audit %s: %v", action, err)
	}
	defer rows.Close()
	var out []auditRecord
	for rows.Next() {
		var rec auditRecord
		if err := rows.Scan(&rec.actorID, &rec.actorName, &rec.actorRole, &rec.requestID, &rec.detail); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit: %v", err)
	}
	return out
}

// detailKeys returns the normalized top-level keys of one audit detail object.
func detailKeys(t *testing.T, detail string) map[string]struct{} {
	t.Helper()
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal([]byte(detail), &decoded); err != nil {
		t.Fatalf("audit detail is not a JSON object: %v (%s)", err, detail)
	}
	keys := make(map[string]struct{}, len(decoded))
	for key := range decoded {
		keys[strings.ToLower(strings.ReplaceAll(key, "_", ""))] = struct{}{}
	}
	return keys
}

// requireNoStudentIDDetail asserts the detail has no student-id key and no exact
// test student id. The previous bare `[0-9]{10}` regex matched numeric chunks
// inside UUIDs and made the suite flaky (W5-07 §1.2); exact values + JSON keys
// are the stable assertion.
func requireNoStudentIDDetail(t *testing.T, detail string, studentIDs ...string) {
	t.Helper()
	if _, found := detailKeys(t, detail)["studentid"]; found {
		t.Fatalf("audit detail carries a studentId key: %s", detail)
	}
	if strings.Contains(detail, "@") {
		t.Fatalf("audit detail contains '@' (email/name leak): %s", detail)
	}
	for _, studentID := range studentIDs {
		if strings.Contains(detail, studentID) {
			t.Fatalf("audit detail contains the exact student id %q: %s", studentID, detail)
		}
	}
}

// requireAuditAttribution asserts every row names the real operator and carries
// no PII in detail (08 §2.15-9).
func requireAuditAttribution(t *testing.T, rows []auditRecord, wantCount int, wantActorID, wantActorName, wantRequestID string) {
	t.Helper()
	if len(rows) != wantCount {
		t.Fatalf("audit rows = %d, want %d", len(rows), wantCount)
	}
	for i, rec := range rows {
		if rec.actorID == nil || *rec.actorID != wantActorID {
			t.Fatalf("row %d actor_id = %v, want %q", i, rec.actorID, wantActorID)
		}
		if rec.actorName != wantActorName {
			t.Fatalf("row %d actor_name = %q, want %q", i, rec.actorName, wantActorName)
		}
		if rec.actorName == "admin" && wantActorName != "admin" {
			t.Fatalf("row %d actor_name is the forged placeholder %q", i, rec.actorName)
		}
		if rec.actorRole == nil || *rec.actorRole != "ADMIN" {
			t.Fatalf("row %d actor_role = %v, want ADMIN", i, rec.actorRole)
		}
		if rec.requestID == nil || *rec.requestID != wantRequestID {
			t.Fatalf("row %d request_id = %v, want %q", i, rec.requestID, wantRequestID)
		}
		requireNoStudentIDDetail(t, rec.detail)
	}
}

// TestManagementWritesRejectNonAdminWithoutSideEffects is the P0-2 gate: every
// non-ADMIN role is rejected on all six writes and nothing is persisted.
func TestManagementWritesRejectNonAdminWithoutSideEffects(t *testing.T) {
	st := testutil.NewOrgStack(t)
	session := &fakeSession{}
	module := newSecModule(t, st, session)
	calls := managementCalls(t)

	for _, role := range []string{"STUDENT", "ASSISTANT", "TEACHER"} {
		session.userID = seedUser(t, st, "sec_"+strings.ToLower(role), "越权者", role)
		ctx := problem.WithTraceID(context.Background(), "req-sec-denied-"+strings.ToLower(role))
		for _, call := range calls {
			err := call.invoke(ctx, module.Private)
			p := problem.AsError(err)
			if p == nil || p.Status != 403 || p.Code != problem.PermissionDenied {
				t.Fatalf("%s as %s: want 403 PERMISSION_DENIED, got %v", call.name, role, err)
			}
		}
	}

	// No side effects: no class, no roster batch, no audit row (failures are not audited).
	if n := countRows(t, st, "SELECT count(*) FROM org.classes"); n != 0 {
		t.Fatalf("classes after denied writes = %d, want 0", n)
	}
	if n := countRows(t, st, "SELECT count(*) FROM org.roster_batches"); n != 0 {
		t.Fatalf("roster batches after denied writes = %d, want 0", n)
	}
	if n := countRows(t, st, "SELECT count(*) FROM ops.operation_logs"); n != 0 {
		t.Fatalf("audit rows after denied writes = %d, want 0", n)
	}
}

// TestManagementWritesAuditRealAdmin runs the six writes as ADMIN and checks
// that each success persists a truthful audit row and the real uploader.
func TestManagementWritesAuditRealAdmin(t *testing.T) {
	st := testutil.NewOrgStack(t)
	adminID := seedUser(t, st, "sec_admin", "审计管理员", "ADMIN")
	session := &fakeSession{userID: adminID}
	module := newSecModule(t, st, session)
	h := module.Private
	const requestID = "req-org-sec-admin"
	ctx := problem.WithTraceID(context.Background(), requestID)

	classA, err := h.PostClass(ctx, privateapi.PostClassRequestObject{
		Body: &privateapi.PostClassJSONRequestBody{Type: privateapi.ClassTypeADMIN, Name: "SE-SEC-A"},
	})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	aID := classA.(privateapi.PostClass201JSONResponse).Body.Id.String()

	renamed := "SE-SEC-A2"
	if _, err := h.PatchClass(ctx, privateapi.PatchClassRequestObject{
		Id: openapi_types.UUID(uuid.MustParse(aID)), Body: &privateapi.PatchClassJSONRequestBody{Name: &renamed},
	}); err != nil {
		t.Fatalf("update A: %v", err)
	}

	classB, err := h.PostClass(ctx, privateapi.PostClassRequestObject{
		Body: &privateapi.PostClassJSONRequestBody{Type: privateapi.ClassTypeADMIN, Name: "SE-SEC-B"},
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	bID := classB.(privateapi.PostClass201JSONResponse).Body.Id.String()

	if _, err := h.PostClassMerge(ctx, privateapi.PostClassMergeRequestObject{
		Body: &privateapi.PostClassMergeJSONRequestBody{
			SourceClassId: openapi_types.UUID(uuid.MustParse(bID)),
			TargetClassId: openapi_types.UUID(uuid.MustParse(aID)),
		},
	}); err != nil {
		t.Fatalf("merge B->A: %v", err)
	}

	if _, err := h.DeleteClass(ctx, privateapi.DeleteClassRequestObject{Id: openapi_types.UUID(uuid.MustParse(aID))}); err != nil {
		t.Fatalf("archive A: %v", err)
	}

	upload, err := h.PostRosterImport(ctx, privateapi.PostRosterImportRequestObject{
		Body: rosterUpload(t, "ADMIN", "sec-admin.csv", rosterCSV("2202506860", "李四", "SE-SEC-ROSTER")),
	})
	if err != nil {
		t.Fatalf("roster preview: %v", err)
	}
	batch := upload.(privateapi.PostRosterImport201JSONResponse).Body
	if _, err := h.PatchRosterImport(ctx, privateapi.PatchRosterImportRequestObject{
		Id: batch.Id, Body: &privateapi.PatchRosterImportJSONRequestBody{Status: privateapi.RosterImportCommitStatusCOMMITTED},
	}); err != nil {
		t.Fatalf("roster commit: %v", err)
	}

	requireAuditAttribution(t, queryAudit(t, st, "admin.class.create"), 2, adminID, "审计管理员", requestID)
	requireAuditAttribution(t, queryAudit(t, st, "admin.class.update"), 1, adminID, "审计管理员", requestID)
	requireAuditAttribution(t, queryAudit(t, st, "admin.class.merge"), 1, adminID, "审计管理员", requestID)
	requireAuditAttribution(t, queryAudit(t, st, "admin.class.delete"), 1, adminID, "审计管理员", requestID)
	requireAuditAttribution(t, queryAudit(t, st, "admin.roster.preview"), 1, adminID, "审计管理员", requestID)
	requireAuditAttribution(t, queryAudit(t, st, "admin.roster.commit"), 1, adminID, "审计管理员", requestID)
	// The roster rows are the only six writes that see a real student id; assert
	// the exact test value is absent from their detail (the JSON key check runs in
	// requireAuditAttribution).
	for _, action := range []string{"admin.roster.preview", "admin.roster.commit"} {
		for _, rec := range queryAudit(t, st, action) {
			requireNoStudentIDDetail(t, rec.detail, "2202506860")
		}
	}

	// uploaded_by must be the operator, never a random placeholder UUID.
	conn := testutil.Connect(t, st.DSN)
	var uploadedBy string
	if err := conn.QueryRow(ctx, "SELECT uploaded_by::text FROM org.roster_batches WHERE id = $1::uuid", batch.Id.String()).Scan(&uploadedBy); err != nil {
		t.Fatalf("read uploaded_by: %v", err)
	}
	if uploadedBy != adminID {
		t.Fatalf("uploaded_by = %q, want the acting admin %q", uploadedBy, adminID)
	}
}

// TestClaimAuditDetailHasNoStudentID is the P1-1 gate: the claim-registration
// audit detail must not contain the student id, a name list or an email.
func TestClaimAuditDetailHasNoStudentID(t *testing.T) {
	st := testutil.NewOrgStack(t)
	adminID := seedUser(t, st, "sec_admin", "审计管理员", "ADMIN")
	session := &fakeSession{userID: adminID}
	module := newSecModule(t, st, session)
	h := module.Private
	ctx := problem.WithTraceID(context.Background(), "req-sec-claim")

	upload, err := h.PostRosterImport(ctx, privateapi.PostRosterImportRequestObject{
		Body: rosterUpload(t, "ADMIN", "claim.csv", rosterCSV("2202506865", "张三", "SE-SEC-CLAIM")),
	})
	if err != nil {
		t.Fatalf("roster preview: %v", err)
	}
	batch := upload.(privateapi.PostRosterImport201JSONResponse).Body
	if _, err := h.PatchRosterImport(ctx, privateapi.PatchRosterImportRequestObject{
		Id: batch.Id, Body: &privateapi.PatchRosterImportJSONRequestBody{Status: privateapi.RosterImportCommitStatusCOMMITTED},
	}); err != nil {
		t.Fatalf("roster commit: %v", err)
	}

	if _, err := module.Claims.Claim(ctx, orgapp.ClaimInput{
		StudentID: "2202506865", Name: "张三", Username: "sec_claim_user", Password: "claim-password-2026",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}

	rows := queryAudit(t, st, "auth.claim-register")
	if len(rows) != 1 {
		t.Fatalf("claim audit rows = %d, want 1", len(rows))
	}
	rec := rows[0]
	if rec.actorID == nil || *rec.actorID == "" {
		t.Fatalf("claim audit actor_id must be the new user's id, got %v", rec.actorID)
	}
	if rec.requestID == nil || *rec.requestID != "req-sec-claim" {
		t.Fatalf("claim audit request_id = %v, want context id", rec.requestID)
	}
	requireNoStudentIDDetail(t, rec.detail, "2202506865")

	// P0-10 dedupe: the claim is ONE audit action (auth.claim-register, written
	// by ORG after commit). IAM must not also write iam.student.register inside
	// the same transaction.
	if rows := queryAudit(t, st, "iam.student.register"); len(rows) != 0 {
		t.Fatalf("claim still double-writes iam.student.register: %d rows", len(rows))
	}
}
