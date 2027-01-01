package export

// DSN-gated end-to-end evidence for the EXP slice:
// create -> River worker body -> artifact -> HTTP download, plus idempotency,
// in-flight/rate limits, cleanup retention and the account-deletion hooks.
//
// Run with:
//   $env:JUFE_TEST_POSTGRES_DSN='postgres://postgres:dev@127.0.0.1:15433/algo?sslmode=disable'
//   go test ./internal/export/ -run TestExport -count=1

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/internal/domain"
	exporterhttp "jufe-algo/internal/export/internal/http"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

const utf8BOM = "\xef\xbb\xbf"

func TestExportUserJobEndToEnd(t *testing.T) {
	stack := newExportStack(t)
	ctx := context.Background()
	student := stackUser{ID: uuid.New(), StudentID: "2202500001", Name: "张三", Username: "zhangsan", Role: "STUDENT"}
	stack.seedUser(t, student)
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	stack.seedSubmission(t, student.ID, "CODEFORCES", "1679-B", "Theatre Square", "AC", base)
	stack.seedSubmission(t, student.ID, "ATCODER", "abc372_c", "ABC372 C", "WRONG_ANSWER", base.Add(time.Minute))

	stack.caller.set(student.ID)
	actor, err := stack.service.Identify(ctx, student.ID.String())
	if err != nil {
		t.Fatalf("identify: %v", err)
	}
	view, err := stack.service.Create(ctx, actor, domain.CreateInput{
		TargetType: domain.TargetUser, Format: domain.FormatCSV,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if view.Status != domain.StatusQueued || view.Students != 0 {
		t.Fatalf("new job = %+v, want QUEUED with students 0", view.Job)
	}
	if err := stack.module.Runner.Run(ctx, view.ID.String()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	done, err := stack.service.Get(ctx, actor, view.ID)
	if err != nil {
		t.Fatalf("get after worker: %v", err)
	}
	if done.Status != domain.StatusSucceeded || done.Rows != 2 || done.Students != 1 || done.Bytes == 0 || !done.Downloadable {
		t.Fatalf("finished job = %+v", done.Job)
	}
	if !containsAction(stack.audit.actions(), "export.job.create") || !containsAction(stack.audit.actions(), "export.job.succeed") {
		t.Fatalf("audit actions = %v", stack.audit.actions())
	}

	download, err := stack.service.Download(ctx, actor.ID, view.ID)
	if err != nil {
		t.Fatalf("download metadata: %v", err)
	}
	if !strings.Contains(download.Filename, "2202500001-张三.csv") {
		t.Fatalf("filename = %q", download.Filename)
	}
	content := readArtifact(t, stack, download.Path)
	if !bytes.HasPrefix(content, []byte(utf8BOM)) {
		t.Fatal("missing UTF-8 BOM")
	}
	text := string(content)
	if !strings.Contains(text, "提交时间,平台,题号,题名,题目链接,状态") {
		t.Fatalf("missing header: %q", text)
	}
	if !strings.Contains(text, "https://codeforces.com/problemset/problem/1679/B") {
		t.Fatalf("missing generated problem link: %q", text)
	}
	if strings.Contains(text, "张三") || strings.Contains(text, "2202500001") {
		t.Fatal("privacy red line: student number/name must never enter the file body")
	}

	handler := newExportHandler(stack)
	fileResponse, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{Id: openapi_types.UUID(view.ID)})
	if err != nil {
		t.Fatalf("file handler: %v", err)
	}
	recorder := httptest.NewRecorder()
	if err := fileResponse.VisitGetExportJobFileResponse(recorder); err != nil {
		t.Fatalf("visit: %v", err)
	}
	if recorder.Code != 200 {
		t.Fatalf("download status = %d", recorder.Code)
	}
	headers := recorder.Header()
	if !strings.HasPrefix(headers.Get("Content-Disposition"), "attachment; filename=") ||
		!strings.Contains(headers.Get("Content-Disposition"), "filename*=UTF-8''") {
		t.Fatalf("content-disposition = %q", headers.Get("Content-Disposition"))
	}
	if headers.Get("Cache-Control") != "no-store" || headers.Get("X-Content-Type-Options") != "nosniff" ||
		headers.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("security headers = %v", headers)
	}
	if etag := headers.Get("ETag"); !strings.HasPrefix(etag, "\"") || !strings.HasSuffix(etag, "\"") {
		t.Fatalf("etag = %q", etag)
	}
	if !bytes.Equal(recorder.Body.Bytes(), content) {
		t.Fatal("served body differs from the stored artifact")
	}

	// 条件请求（W5-R10(b)）：命中 → 304 且无 body；不匹配 → 200 + 同一 ETag。
	etag := headers.Get("ETag")
	notModified, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{
		Id: openapi_types.UUID(view.ID), Params: privateapi.GetExportJobFileParams{IfNoneMatch: &etag},
	})
	if err != nil {
		t.Fatalf("conditional file handler: %v", err)
	}
	notModifiedRecorder := httptest.NewRecorder()
	if err := notModified.VisitGetExportJobFileResponse(notModifiedRecorder); err != nil {
		t.Fatalf("conditional visit: %v", err)
	}
	if notModifiedRecorder.Code != 304 || notModifiedRecorder.Body.Len() != 0 {
		t.Fatalf("conditional status/body = %d/%d, want 304/0", notModifiedRecorder.Code, notModifiedRecorder.Body.Len())
	}
	staleETag := `"sha256-0000000000000000"`
	stale, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{
		Id: openapi_types.UUID(view.ID), Params: privateapi.GetExportJobFileParams{IfNoneMatch: &staleETag},
	})
	if err != nil {
		t.Fatalf("stale conditional handler: %v", err)
	}
	staleRecorder := httptest.NewRecorder()
	if err := stale.VisitGetExportJobFileResponse(staleRecorder); err != nil {
		t.Fatalf("stale visit: %v", err)
	}
	if staleRecorder.Code != 200 || staleRecorder.Header().Get("ETag") != etag || !bytes.Equal(staleRecorder.Body.Bytes(), content) {
		t.Fatalf("stale conditional status/etag = %d/%q, want 200 + %q + full body",
			staleRecorder.Code, staleRecorder.Header().Get("ETag"), etag)
	}

	full := download.Size
	rangeHeader := "bytes=0-9"
	ranged, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{
		Id: openapi_types.UUID(view.ID), Params: privateapi.GetExportJobFileParams{Range: &rangeHeader},
	})
	if err != nil {
		t.Fatalf("range handler: %v", err)
	}
	rangeRecorder := httptest.NewRecorder()
	if err := ranged.VisitGetExportJobFileResponse(rangeRecorder); err != nil {
		t.Fatalf("range visit: %v", err)
	}
	if rangeRecorder.Code != 206 {
		t.Fatalf("range status = %d", rangeRecorder.Code)
	}
	if got := rangeRecorder.Header().Get("Content-Range"); got != "bytes 0-9/"+itoa64(full) {
		t.Fatalf("content-range = %q", got)
	}
	if !bytes.Equal(rangeRecorder.Body.Bytes(), content[:10]) {
		t.Fatal("range body mismatch")
	}

	badRange := "bytes=9-0"
	if _, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{
		Id: openapi_types.UUID(view.ID), Params: privateapi.GetExportJobFileParams{Range: &badRange},
	}); err == nil || problemStatus(err) != 400 {
		t.Fatalf("invalid range error = %v, want 400", err)
	}

	// Non-owner download is 404 (no existence leak).
	other := stackUser{ID: uuid.New(), StudentID: "2202500002", Name: "李四", Username: "lisi", Role: "STUDENT"}
	stack.seedUser(t, other)
	stack.caller.set(other.ID)
	if _, err := handler.GetExportJobFile(stack.callerCtx(t, ctx), privateapi.GetExportJobFileRequestObject{Id: openapi_types.UUID(view.ID)}); err == nil || problemStatus(err) != 404 {
		t.Fatalf("non-owner download error = %v, want 404", err)
	}
}

func TestExportClassZipAndAssistantScope(t *testing.T) {
	stack := newExportStack(t)
	ctx := context.Background()
	first := stackUser{ID: uuid.New(), StudentID: "2202500011", Name: "张三", Username: "zhangsan", Role: "STUDENT"}
	second := stackUser{ID: uuid.New(), StudentID: "2202500012", Name: "李四", Username: "lisi", Role: "STUDENT"}
	assistant := stackUser{ID: uuid.New(), StudentID: "2202500013", Name: "助教甲", Username: "zhujiao", Role: "ASSISTANT"}
	admin := stackUser{ID: uuid.New(), StudentID: "2202500014", Name: "管理员", Username: "guanliyuan", Role: "ADMIN"}
	for _, user := range []stackUser{first, second, assistant, admin} {
		stack.seedUser(t, user)
	}
	classID := uuid.New()
	stack.seedClass(t, classID, "软件2201", "ELECTIVE", first.ID, second.ID, assistant.ID)
	adminClassID := uuid.New()
	stack.seedClass(t, adminClassID, "软件2201行政班", "ADMIN", first.ID, second.ID, assistant.ID)
	base := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	stack.seedSubmission(t, first.ID, "CODEFORCES", "1-A", "Theatre Square", "AC", base)

	stack.caller.set(assistant.ID)
	actor, err := stack.service.Identify(ctx, assistant.ID.String())
	if err != nil {
		t.Fatalf("identify assistant: %v", err)
	}
	targetID := classID
	view, err := stack.service.Create(ctx, actor, domain.CreateInput{
		TargetType: domain.TargetClass, TargetID: &targetID, Format: domain.FormatTXT,
	})
	if err != nil {
		t.Fatalf("create class export: %v", err)
	}
	if err := stack.module.Runner.Run(ctx, view.ID.String()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	done, err := stack.service.Get(ctx, actor, view.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if done.Status != domain.StatusSucceeded || done.Students != 3 || done.Rows != 1 {
		t.Fatalf("class job = %+v", done.Job)
	}
	if string(done.PackageFormat) != string(domain.PackageZip) {
		t.Fatalf("package format = %s", done.PackageFormat)
	}
	download, err := stack.service.Download(ctx, actor.ID, view.ID)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !strings.Contains(download.Filename, "软件2201-历史做题记录-") {
		t.Fatalf("zip name = %q", download.Filename)
	}
	archive := readArtifact(t, stack, download.Path)
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	if len(reader.File) != 3 {
		t.Fatalf("zip entries = %d, want 3", len(reader.File))
	}
	names := map[string]string{}
	for _, entry := range reader.File {
		if strings.Contains(entry.Name, "/") {
			t.Fatalf("zip must not contain directories: %q", entry.Name)
		}
		file, err := entry.Open()
		if err != nil {
			t.Fatalf("open entry: %v", err)
		}
		raw, err := io.ReadAll(file)
		_ = file.Close()
		if err != nil {
			t.Fatalf("read entry: %v", err)
		}
		names[entry.Name] = string(raw)
	}
	zhang := names["2202500011-张三.txt"]
	if !strings.HasPrefix(zhang, utf8BOM) || !strings.Contains(zhang, "提交时间\t平台\t题号\t题名\t题目链接\t状态") {
		t.Fatalf("member file malformed: %q", zhang)
	}
	if !strings.Contains(zhang, "1-A") {
		t.Fatalf("member rows missing: %q", zhang)
	}
	li := names["2202500012-李四.txt"]
	if !strings.HasPrefix(li, utf8BOM) || strings.Count(li, "\n") != 1 {
		t.Fatalf("zero-record member must be BOM+header only: %q", li)
	}

	// The administrative class is out of scope even though the assistant belongs
	// to it: 《权限与可见性》 scopes this action to the assistant's own ELECTIVE class.
	if _, err := stack.service.Create(ctx, actor, domain.CreateInput{
		TargetType: domain.TargetClass, TargetID: &adminClassID, Format: domain.FormatCSV,
	}); err == nil || problemStatus(err) != 403 {
		t.Fatalf("assistant administrative-class error = %v, want 403", err)
	}

	// An assistant without an elective class has no exportable class at all.
	noElective := stackUser{ID: uuid.New(), StudentID: "2202500015", Name: "助教乙", Username: "zhujiao2", Role: "ASSISTANT"}
	stack.seedUser(t, noElective)
	noElectiveActor, err := stack.service.Identify(ctx, noElective.ID.String())
	if err != nil {
		t.Fatalf("identify assistant without elective class: %v", err)
	}
	if _, err := stack.service.Create(ctx, noElectiveActor, domain.CreateInput{
		TargetType: domain.TargetClass, TargetID: &adminClassID, Format: domain.FormatCSV,
	}); err == nil || problemStatus(err) != 403 {
		t.Fatalf("assistant without elective class error = %v, want 403", err)
	}

	outOfScope := uuid.New()
	stack.seedClass(t, outOfScope, "外班", "ADMIN")
	if _, err := stack.service.Create(ctx, actor, domain.CreateInput{
		TargetType: domain.TargetClass, TargetID: &outOfScope, Format: domain.FormatCSV,
	}); err == nil || problemStatus(err) != 403 {
		t.Fatalf("assistant out-of-scope error = %v, want 403", err)
	}

	// ADMIN/TEACHER are not scope-restricted: any existing class is exportable.
	stack.caller.set(admin.ID)
	adminActor, err := stack.service.Identify(ctx, admin.ID.String())
	if err != nil {
		t.Fatalf("identify admin: %v", err)
	}
	adminView, err := stack.service.Create(ctx, adminActor, domain.CreateInput{
		TargetType: domain.TargetClass, TargetID: &adminClassID, Format: domain.FormatCSV,
	})
	if err != nil {
		t.Fatalf("admin class export: %v", err)
	}
	if adminView.TargetType != domain.TargetClass {
		t.Fatalf("admin job target = %s, want CLASS", adminView.TargetType)
	}
}

func TestExportIdempotencyAndLimits(t *testing.T) {
	stack := newExportStack(t)
	ctx := context.Background()
	student := stackUser{ID: uuid.New(), StudentID: "2202500021", Name: "王五", Username: "wangwu", Role: "STUDENT"}
	stack.seedUser(t, student)
	stack.caller.set(student.ID)
	handler := newExportHandler(stack)

	body := func(format privateapi.ExportFormat) *privateapi.ExportJobCreateRequest {
		return &privateapi.ExportJobCreateRequest{TargetType: privateapi.ExportTargetTypeUSER, Format: format}
	}
	request := func(key string, format privateapi.ExportFormat) privateapi.PostExportJobRequestObject {
		return privateapi.PostExportJobRequestObject{
			Params: privateapi.PostExportJobParams{IdempotencyKey: key},
			Body:   body(format),
		}
	}

	first, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0001", privateapi.CSV))
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	created, ok := first.(privateapi.PostExportJob202JSONResponse)
	if !ok {
		t.Fatalf("first response type = %T", first)
	}
	if created.Headers.Location == nil || !strings.HasSuffix(*created.Headers.Location, created.Body.Id.String()) {
		t.Fatalf("location = %v", created.Headers.Location)
	}
	jobID := created.Body.Id

	replay, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0001", privateapi.CSV))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	replayed, ok := replay.(privateapi.PostExportJob202JSONResponse)
	if !ok || replayed.Body.Id != jobID {
		t.Fatalf("replay returned %T id=%v, want %v", replay, replayed.Body.Id, jobID)
	}

	if _, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0001", privateapi.TXT)); err == nil ||
		problem.AsError(err).Code != problem.IdempotencyKeyReused {
		t.Fatalf("key reuse error = %v", err)
	}
	if _, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("short", privateapi.CSV)); err == nil ||
		problemStatus(err) != 400 {
		t.Fatalf("short key error = %v", err)
	}
	if _, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0002", privateapi.CSV)); err == nil ||
		problemStatus(err) != 409 || problem.AsError(err).Code != problem.FailedPrecondition {
		t.Fatalf("in-flight error = %v", err)
	}

	// Finish the first job, then the same key 0002 succeeds.
	if err := stack.module.Runner.Run(ctx, jobID.String()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	second, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0002", privateapi.CSV))
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if _, ok := second.(privateapi.PostExportJob202JSONResponse); !ok {
		t.Fatalf("second response = %T", second)
	}

	// 10 jobs in the rolling hour -> 429 with Retry-After (fresh user).
	heavy := stackUser{ID: uuid.New(), StudentID: "2202500022", Name: "赵六", Username: "zhaoliu", Role: "STUDENT"}
	stack.seedUser(t, heavy)
	for i := 0; i < domain.RateLimit; i++ {
		if _, err := stack.pool.Exec(ctx,
			`INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status)
			 VALUES ($1, $2, 'USER', 'CSV', 'SINGLE_FILE', 'SUCCEEDED')`,
			uuid.New(), heavy.ID); err != nil {
			t.Fatalf("seed rate-limit job: %v", err)
		}
	}
	stack.caller.set(heavy.ID)
	limited, err := handler.PostExportJob(stack.callerCtx(t, ctx), request("idem-key-0003", privateapi.CSV))
	if err != nil {
		t.Fatalf("rate-limited create: %v", err)
	}
	limitedResponse, ok := limited.(privateapi.PostExportJob429ApplicationProblemPlusJSONResponse)
	if !ok {
		t.Fatalf("rate-limited response = %T", limited)
	}
	if limitedResponse.Headers.RetryAfter == nil || *limitedResponse.Headers.RetryAfter < 1 {
		t.Fatalf("retry-after = %v", limitedResponse.Headers.RetryAfter)
	}
}

func TestExportCleanupRetentionAndPurge(t *testing.T) {
	stack := newExportStack(t)
	ctx := context.Background()
	student := stackUser{ID: uuid.New(), StudentID: "2202500031", Name: "孙七", Username: "sunqi", Role: "STUDENT"}
	stack.seedUser(t, student)
	stack.seedSubmission(t, student.ID, "QOJ", "1001", "A+B", "AC", time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC))
	stack.caller.set(student.ID)
	actor, err := stack.service.Identify(ctx, student.ID.String())
	if err != nil {
		t.Fatalf("identify: %v", err)
	}
	view, err := stack.service.Create(ctx, actor, domain.CreateInput{TargetType: domain.TargetUser, Format: domain.FormatCSV})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := stack.module.Runner.Run(ctx, view.ID.String()); err != nil {
		t.Fatalf("worker: %v", err)
	}
	download, err := stack.service.Download(ctx, actor.ID, view.ID)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	// First sweep at +24h: file removed, job row retained (30-day rule).
	if _, err := stack.pool.Exec(ctx,
		`UPDATE export.export_jobs SET expires_at = now() - interval '1 day' WHERE id = $1`, view.ID); err != nil {
		t.Fatalf("expire job: %v", err)
	}
	if err := stack.module.Cleanup.Run(ctx); err != nil {
		t.Fatalf("cleanup run: %v", err)
	}
	if _, err := stack.service.Download(ctx, actor.ID, view.ID); err == nil || problemStatus(err) != 410 {
		t.Fatalf("expired download error = %v, want 410", err)
	}
	if _, err := os.Stat(stack.artifactPath(t, download.Path)); !os.IsNotExist(err) {
		t.Fatalf("artifact still present after cleanup: %v", err)
	}
	if _, err := stack.service.Get(ctx, actor, view.ID); err != nil {
		t.Fatalf("job row must be retained 30 days: %v", err)
	}

	// Second sweep at +31 days: job row removed.
	if _, err := stack.pool.Exec(ctx,
		`UPDATE export.export_jobs SET expires_at = now() - interval '31 days' WHERE id = $1`, view.ID); err != nil {
		t.Fatalf("expire job 31d: %v", err)
	}
	if err := stack.module.Cleanup.Run(ctx); err != nil {
		t.Fatalf("cleanup run 2: %v", err)
	}
	if _, err := stack.service.Get(ctx, actor, view.ID); err == nil || problemStatus(err) != 404 {
		t.Fatalf("retention job row still present: %v", err)
	}

	// Account deletion: DB-only purger then after-commit file purge.
	second := domain.CreateInput{TargetType: domain.TargetUser, Format: domain.FormatCSV}
	purged, err := stack.service.Create(ctx, actor, second)
	if err != nil {
		t.Fatalf("create for purge: %v", err)
	}
	if err := stack.module.Runner.Run(ctx, purged.ID.String()); err != nil {
		t.Fatalf("worker for purge: %v", err)
	}
	purgedDownload, err := stack.service.Download(ctx, actor.ID, purged.ID)
	if err != nil {
		t.Fatalf("download for purge: %v", err)
	}
	purgePath := stack.artifactPath(t, purgedDownload.Path)
	if _, err := os.Stat(purgePath); err != nil {
		t.Fatalf("artifact before purge: %v", err)
	}
	if err := stack.module.Purger.DeleteUserData(ctx, student.ID.String()); err != nil {
		t.Fatalf("db purger: %v", err)
	}
	if err := stack.module.FilePurger.DeleteUserFiles(ctx, student.ID.String()); err != nil {
		t.Fatalf("file purger: %v", err)
	}
	if _, err := os.Stat(purgePath); !os.IsNotExist(err) {
		t.Fatalf("artifact survived file purge: %v", err)
	}
	if err := stack.module.FilePurger.DeleteUserFiles(ctx, student.ID.String()); err != nil {
		t.Fatalf("file purger must be idempotent: %v", err)
	}
	if _, err := stack.service.Get(ctx, actor, purged.ID); err == nil || problemStatus(err) != 404 {
		t.Fatalf("job row survived db purge: %v", err)
	}
}

// ── helpers ─────────────────────────────────────────────────────────────

func newExportHandler(stack *exportStack) *exporterhttp.PrivateHandler {
	store := httpapi.NewIdempotencyStore(stack.pool, clock.System{})
	return exporterhttp.NewPrivateHandler(stack.service, store, clock.System{}, testLogger())
}

func readArtifact(t *testing.T, stack *exportStack, rel string) []byte {
	t.Helper()
	file, err := stack.service.OpenArtifact(rel)
	if err != nil {
		t.Fatalf("open artifact: %v", err)
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	return raw
}

func (s *exportStack) artifactPath(t *testing.T, rel string) string {
	t.Helper()
	abs, err := s.service.ArtifactPath(rel)
	if err != nil {
		t.Fatalf("resolve artifact path: %v", err)
	}
	return abs
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// problemStatus renders the boundary status (0 when err is not a problem).
func problemStatus(err error) int {
	if boundary := problem.AsError(err); boundary != nil {
		return boundary.Status
	}
	return 0
}

func containsAction(actions []string, want string) bool {
	for _, action := range actions {
		if action == want {
			return true
		}
	}
	return false
}

func itoa64(value int64) string { return strconv.FormatInt(value, 10) }
