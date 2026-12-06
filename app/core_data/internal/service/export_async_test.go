package service

// 异步导出 service 层单测（不连 Redis/PG）：创建/状态/列表/下载/worker 幂等与双预检。
//
// 用 fakeExportJobRepo 模拟 Redis 任务存储 + EXPORT_DIR 文件，fakeExportQueue 模拟 asynq 投递；
// 真实 Redis/asynq 生命周期由演练库与联调覆盖（本机无 Redis 容器，PR 已注明）。

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data/model"

	"github.com/hibiken/asynq"
)

// ---------------------------------------------------------------- 测试替身

type fakeExportJobRepo struct {
	enabledErr error
	jobs       map[string]*ExportJob
	active     map[int64]string
	files      map[string][]byte
	dir        string
	now        func() time.Time

	listErr     error
	openFileErr error
	writeZipErr error

	createdCalls       int
	updateRunningCalls int
	finishCalls        int
	failCalls          int
	clearActiveCalls   int
	writeZipCalls      int
	cleanupCalls       int
}

func newFakeExportJobRepo(t *testing.T) *fakeExportJobRepo {
	t.Helper()
	return &fakeExportJobRepo{
		jobs:   make(map[string]*ExportJob),
		active: make(map[int64]string),
		files:  make(map[string][]byte),
		dir:    t.TempDir(),
		now:    exportJobFixedNow,
	}
}

var _ ExportJobRepository = (*fakeExportJobRepo)(nil)

func copyExportJob(job *ExportJob) *ExportJob {
	copied := *job
	return &copied
}

func (f *fakeExportJobRepo) Enabled() error { return f.enabledErr }

func (f *fakeExportJobRepo) Create(_ context.Context, job *ExportJob) error {
	if _, exists := f.active[job.OperatorID]; exists {
		return ErrExportJobActive
	}
	f.createdCalls++
	f.active[job.OperatorID] = job.JobID
	f.jobs[job.JobID] = copyExportJob(job)
	return nil
}

func (f *fakeExportJobRepo) Get(_ context.Context, jobID string) (*ExportJob, error) {
	job, exists := f.jobs[jobID]
	if !exists {
		return nil, nil
	}
	return copyExportJob(job), nil
}

func (f *fakeExportJobRepo) UpdateRunning(_ context.Context, job *ExportJob, startedAt int64) error {
	f.updateRunningCalls++
	job.Status = ExportJobStatusRunning
	job.StartedAt = startedAt
	f.jobs[job.JobID] = copyExportJob(job)
	return nil
}

func (f *fakeExportJobRepo) Finish(_ context.Context, job *ExportJob) error {
	f.finishCalls++
	job.Status = ExportJobStatusSuccess
	f.jobs[job.JobID] = copyExportJob(job)
	return nil
}

func (f *fakeExportJobRepo) Fail(_ context.Context, job *ExportJob) error {
	f.failCalls++
	job.Status = ExportJobStatusFailed
	f.jobs[job.JobID] = copyExportJob(job)
	return nil
}

func (f *fakeExportJobRepo) DeleteOnCreateFailure(_ context.Context, job *ExportJob) error {
	delete(f.jobs, job.JobID)
	if f.active[job.OperatorID] == job.JobID {
		delete(f.active, job.OperatorID)
	}
	return nil
}

func (f *fakeExportJobRepo) ClearActive(_ context.Context, operatorID int64, jobID string) error {
	f.clearActiveCalls++
	if f.active[operatorID] == jobID {
		delete(f.active, operatorID)
	}
	return nil
}

func (f *fakeExportJobRepo) ListByUser(_ context.Context, operatorID int64, limit int) ([]*ExportJob, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	jobs := make([]*ExportJob, 0)
	for _, job := range f.jobs {
		if job.OperatorID == operatorID {
			jobs = append(jobs, copyExportJob(job))
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].CreatedAt > jobs[j].CreatedAt })
	if len(jobs) > limit {
		jobs = jobs[:limit]
	}
	return jobs, nil
}

func (f *fakeExportJobRepo) FileExists(jobID string) bool {
	_, exists := f.files[jobID]
	return exists
}

func (f *fakeExportJobRepo) WriteZip(jobID string, build func(w io.Writer) error) (int64, error) {
	f.writeZipCalls++
	if f.writeZipErr != nil {
		return 0, f.writeZipErr
	}
	var buffer bytes.Buffer
	if err := build(&buffer); err != nil {
		return 0, err
	}
	f.files[jobID] = append([]byte(nil), buffer.Bytes()...)
	return int64(buffer.Len()), nil
}

func (f *fakeExportJobRepo) OpenFile(jobID string) (ExportFileHandle, error) {
	if f.openFileErr != nil {
		return ExportFileHandle{}, f.openFileErr
	}
	data, exists := f.files[jobID]
	if !exists {
		return ExportFileHandle{}, ErrExportFileNotFound
	}
	zipPath := filepath.Join(f.dir, jobID+".zip")
	if err := os.WriteFile(zipPath, data, 0o600); err != nil {
		return ExportFileHandle{}, err
	}
	file, err := os.Open(zipPath)
	if err != nil {
		return ExportFileHandle{}, err
	}
	return ExportFileHandle{File: file, Size: int64(len(data)), ModTime: f.now()}, nil
}

func (f *fakeExportJobRepo) CleanupFiles() (int, error) {
	f.cleanupCalls++
	return 0, nil
}

func (f *fakeExportJobRepo) Dir() string { return f.dir }

// fakeExportQueue 记录投递的 asynq 任务（可注入投递失败）。
type fakeExportQueue struct {
	tasks []*asynq.Task
	err   error
}

func (f *fakeExportQueue) Enqueue(task *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.tasks = append(f.tasks, task)
	return &asynq.TaskInfo{ID: task.Type()}, nil
}

// ---------------------------------------------------------------- 夹具

func asyncExportFixture(t *testing.T) (*fakeExportReader, *fakeExportOrgBridge, *fakeExportJobRepo, *fakeExportQueue) {
	t.Helper()
	now := exportJobFixedNow()
	reader := &fakeExportReader{rows: []model.SubmitLog{
		{ID: 1, UserID: 1, Platform: "CodeForces", ProblemKey: "1850A", ProblemName: "A+B Problem", Verdict: "AC", Time: now.Add(-2 * time.Hour)},
		{ID: 2, UserID: 1, Platform: "LuoGu", ProblemKey: "P1001", ProblemName: "采药", Verdict: "WA", Time: now.Add(-1 * time.Hour)},
		{ID: 3, UserID: 2, Platform: "CodeForces", ProblemKey: "4A", ProblemName: "Watermelon", Verdict: "AC", Time: now.Add(-3 * time.Hour)},
	}}
	bridge := &fakeExportOrgBridge{
		users: map[int64]contracts.OrgUser{
			1: {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID10: "2023001234", ClassID: 10},
			2: {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "left", StudentID10: "2023001235", ClassID: 10},
			3: {UserID: 3, Username: "test", Name: "测试号", RoleID: 0, Status: "active", StudentID10: "2023001236", IsTest: true, ClassID: 10},
		},
		classes: map[int64]contracts.ClassBrief{
			10: {ClassID: 10, Type: "admin", Name: "软件工程 231 班", Status: "active"},
		},
		teams: map[int64]contracts.TeamBrief{
			30: {TeamID: 30, Name: "梦之队", LeaderID: 1, Status: "active"},
		},
	}
	return reader, bridge, newFakeExportJobRepo(t), &fakeExportQueue{}
}

func newAsyncExportTestService(reader exportSubmitLogReader, bridge contracts.OrgBridge, repo ExportJobRepository, queue ExportJobQueue, limits ExportLimits, now func() time.Time) *ExportService {
	if now == nil {
		now = exportJobFixedNow
	}
	return newExportService(nil, bridge, queue, repo, limits, now, reader)
}

func mustCreateJob(t *testing.T, service *ExportService, ctx context.Context, req *ExportCreateJobRequest) *ExportCreateJobReply {
	t.Helper()
	reply, err := service.CreateJob(ctx, req)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	return reply
}

func decodeEnqueuedPayload(t *testing.T, queue *fakeExportQueue, index int) event.ExportJobPayload {
	t.Helper()
	if len(queue.tasks) <= index {
		t.Fatalf("投递任务数 = %d, want > %d", len(queue.tasks), index)
	}
	payload, err := event.DecodeExportJobPayload(queue.tasks[index].Payload())
	if err != nil {
		t.Fatalf("解码投递 payload 失败: %v", err)
	}
	return payload
}

func readZipEntries(t *testing.T, data []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("解析 ZIP 失败: %v", err)
	}
	entries := make(map[string]string, len(reader.File))
	for _, file := range reader.File {
		handle, err := file.Open()
		if err != nil {
			t.Fatalf("打开 ZIP 条目 %s 失败: %v", file.Name, err)
		}
		var buffer bytes.Buffer
		if _, err := buffer.ReadFrom(handle); err != nil {
			t.Fatalf("读取 ZIP 条目 %s 失败: %v", file.Name, err)
		}
		_ = handle.Close()
		entries[file.Name] = buffer.String()
	}
	return entries
}

func countExportCSVRows(t *testing.T, content string) int {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(content, "\xEF\xBB\xBF"), "\r\n"), "\r\n")
	return len(lines) - 1 // 去掉表头
}

// ---------------------------------------------------------------- CreateJob

func TestCreateExportJobSuccess(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")

	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{
		Scope:     "class",
		TargetID:  10,
		Platforms: []string{"CodeForces", "LuoGu"},
	})
	if reply.Status != ExportJobStatusQueued {
		t.Fatalf("reply.Status = %q", reply.Status)
	}
	if len(reply.JobID) != 32 {
		t.Fatalf("jobId = %q, want 32 位 hex", reply.JobID)
	}
	job, err := repo.Get(context.Background(), reply.JobID)
	if err != nil || job == nil {
		t.Fatalf("任务未落 Redis 仓库: %v", err)
	}
	if job.OperatorID != 300 || job.OperatorRole != 1 || job.Scope != "class" || job.TargetID != 10 {
		t.Fatalf("任务主体 = %+v", job)
	}
	if job.TargetName != "软件工程 231 班" {
		t.Fatalf("targetName 快照 = %q", job.TargetName)
	}
	if !strings.HasSuffix(job.FileName, "-历史做题记录-20261207.zip") {
		t.Fatalf("fileName = %q", job.FileName)
	}
	if job.Students != 0 || job.Status != ExportJobStatusQueued {
		t.Fatalf("新建任务行数/学生数/状态 = %+v", job)
	}
	if len(queue.tasks) != 1 {
		t.Fatalf("投递任务数 = %d, want 1", len(queue.tasks))
	}
	payload := decodeEnqueuedPayload(t, queue, 0)
	if payload.JobID != reply.JobID || payload.Scope != "class" || payload.TargetID != 10 ||
		payload.OperatorID != 300 || payload.To != exportJobFixedNow().Unix() || len(payload.Platforms) != 2 {
		t.Fatalf("投递 payload = %+v", payload)
	}
	// 任务 zset 只允许一个进行中任务：active 闸门占住。
	if repo.active[300] != reply.JobID {
		t.Fatalf("active 闸门 = %q", repo.active[300])
	}
}

func TestCreateExportJobAuthMatrix(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)

	// 学生不允许导班级。
	_, err := service.CreateJob(exportSessionCtx(1, 0, "stu1", "张三"),
		&ExportCreateJobRequest{Scope: "class", TargetID: 10})
	mustExportError(t, err, 403, "学生异步导出班级")

	// scope=self/user 在异步接口返回 400（提示用同步接口）。
	_, err = service.CreateJob(exportSessionCtx(300, 1, "coach", "助教"),
		&ExportCreateJobRequest{Scope: "user", TargetID: 1})
	exportErr := mustExportError(t, err, 400, "async scope=user")
	if exportErr.Code != ExportCodeInvalidParam || !strings.Contains(exportErr.Message, "同步接口") {
		t.Fatalf("scope=user 400 = %+v", exportErr)
	}

	// 未登录。
	_, err = service.CreateJob(context.Background(), &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	if err == nil || strings.TrimSpace(err.Error()) == "" {
		t.Fatalf("未登录应报错，实际 %v", err)
	}
}

func TestCreateExportJobUnavailableAndConflicts(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	managerCtx := exportSessionCtx(300, 1, "coach", "助教")
	request := &ExportCreateJobRequest{Scope: "class", TargetID: 10}

	// jobs 未注入 → 503。
	withoutJobs := newExportService(nil, bridge, queue, nil, DefaultExportLimits(), nil, reader)
	exportErr := mustExportError(t, mustCreateErr(withoutJobs.CreateJob(managerCtx, request)), 503, "jobs=nil")
	if exportErr.Code != ExportCodeInternal {
		t.Fatalf("503 = %+v", exportErr)
	}

	// EXPORT_ENABLED=false（仓库 Enabled 返回 ErrExportDisabled）→ 503。
	repo.enabledErr = ErrExportDisabled
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	mustExportError(t, mustCreateErr(service.CreateJob(managerCtx, request)), 503, "EXPORT_ENABLED=false")
	repo.enabledErr = nil

	// 已有进行中任务 → 409。
	repo.active[300] = "ffffffffffffffffffffffffffffffff"
	exportErr = mustExportError(t, mustCreateErr(service.CreateJob(managerCtx, request)), 409, "已有进行中任务")
	if exportErr.Code != ExportCodeConflict || !strings.Contains(exportErr.Message, "我的导出") {
		t.Fatalf("409 = %+v", exportErr)
	}
	delete(repo.active, 300)

	// 目标不存在 → 404。
	mustExportError(t, mustCreateErr(service.CreateJob(managerCtx,
		&ExportCreateJobRequest{Scope: "class", TargetID: 999})), 404, "班级不存在")
}

func TestCreateExportJobTooLarge(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	limits := DefaultExportLimits()
	limits.MaxRows = 2
	service := newAsyncExportTestService(reader, bridge, repo, queue, limits, nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")

	err := mustCreateErr(service.CreateJob(ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10}))
	exportErr := mustExportError(t, err, 413, "行数超上限")
	if exportErr.Code != ExportCodeTooLarge || !strings.Contains(exportErr.Message, "3 行") || !strings.Contains(exportErr.Message, "2 人") {
		t.Fatalf("413 = %+v", exportErr)
	}
	if repo.createdCalls != 0 || len(queue.tasks) != 0 {
		t.Fatalf("超限不应写任务/投递: created=%d tasks=%d", repo.createdCalls, len(queue.tasks))
	}
}

func TestCreateExportJobEnqueueFailureCleansUp(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	queue.err = errors.New("redis down")
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)

	_, err := service.CreateJob(exportSessionCtx(300, 1, "coach", "助教"),
		&ExportCreateJobRequest{Scope: "class", TargetID: 10})
	exportErr := mustExportError(t, err, 500, "投递失败")
	if exportErr.Code != ExportCodeInternal {
		t.Fatalf("500 = %+v", exportErr)
	}
	if len(repo.jobs) != 0 || len(repo.active) != 0 {
		t.Fatalf("投递失败应清理 Redis 任务: jobs=%d active=%d", len(repo.jobs), len(repo.active))
	}
}

func TestCreateExportJobRateLimited(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	limits := DefaultExportLimits()
	limits.AsyncPerHour = 1
	current := exportJobFixedNow()
	service := newAsyncExportTestService(reader, bridge, repo, queue, limits, func() time.Time { return current })
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})

	// P2-4：Retry-After 返回滑动窗口剩余秒数；第一次命中在 t0，推进 10 分钟后剩余 3000 秒。
	current = current.Add(10 * time.Minute)
	exportErr := mustExportError(t, mustCreateErr(service.CreateJob(ctx,
		&ExportCreateJobRequest{Scope: "class", TargetID: 10})), 429, "异步频率超限")
	if exportErr.Code != ExportCodeRateLimited || exportErr.RetryAfter != 3000 {
		t.Fatalf("429 = %+v, want RetryAfter 3000（滑动窗口剩余秒数）", exportErr)
	}
}

// mustCreateErr 把 (reply, err) 折叠为 err，便于断言各种失败分支。
func mustCreateErr(_ *ExportCreateJobReply, err error) error { return err }

// ---------------------------------------------------------------- 状态 / 列表 / 下载

func TestGetExportJobOwnerAndExpiry(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	reply := mustCreateJob(t, service, exportSessionCtx(300, 1, "coach", "助教"),
		&ExportCreateJobRequest{Scope: "class", TargetID: 10})

	view, err := service.GetJob(exportSessionCtx(300, 1, "coach", "助教"), reply.JobID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if view.JobID != reply.JobID || view.Status != ExportJobStatusQueued || view.TargetName != "软件工程 231 班" {
		t.Fatalf("GetJob view = %+v", view)
	}
	if view.CreatedAt <= 0 || view.ExpiresAt != view.CreatedAt+int64(ExportJobTTL/time.Second) {
		t.Fatalf("任务时间字段 = %+v", view)
	}

	// 非本人 / 非法 id / 已过期 统一 404。
	mustExportError(t, mustGetErr(service.GetJob(exportSessionCtx(200, 2, "admin", "管理员"), reply.JobID)), 404, "非本人")
	mustExportError(t, mustGetErr(service.GetJob(exportSessionCtx(300, 1, "coach", "助教"), "not-a-job-id")), 404, "非法 id")
	repo.jobs[reply.JobID].ExpiresAt = exportJobFixedNow().Add(-time.Minute).Unix()
	mustExportError(t, mustGetErr(service.GetJob(exportSessionCtx(300, 1, "coach", "助教"), reply.JobID)), 404, "已过期")
}

func mustGetErr(_ *ExportJobView, err error) error { return err }

func TestListExportJobs(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})

	list, err := service.ListJobs(ctx, 0)
	if err != nil {
		t.Fatalf("ListJobs() error = %v", err)
	}
	if list.Total != 1 || len(list.List) != 1 || list.List[0].JobID != reply.JobID {
		t.Fatalf("ListJobs = %+v", list)
	}
	// limit 非法 → 400；仓库错误 → 500。
	mustExportError(t, mustListErr(service.ListJobs(ctx, -1)), 400, "limit=-1")
	mustExportError(t, mustListErr(service.ListJobs(ctx, 51)), 400, "limit=51")
	repo.listErr = errors.New("redis down")
	mustExportError(t, mustListErr(service.ListJobs(ctx, 20)), 500, "list error")
}

func mustListErr(_ *ExportJobList, err error) error { return err }

func TestOpenExportJobFile(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 未完成 → 409。
	exportErr := mustExportError(t, mustDownloadErr(service.OpenJobFile(ctx, reply.JobID)), 409, "未完成下载")
	if exportErr.Code != ExportCodeConflict {
		t.Fatalf("409 = %+v", exportErr)
	}
	// 非本人 → 404。
	mustExportError(t, mustDownloadErr(service.OpenJobFile(exportSessionCtx(200, 2, "admin", "管理员"), reply.JobID)), 404, "非本人下载")

	// worker 生成成功后可以下载。
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("RunExportJob() error = %v", err)
	}
	download, err := service.OpenJobFile(ctx, reply.JobID)
	if err != nil {
		t.Fatalf("OpenJobFile() error = %v", err)
	}
	defer download.File.Close()
	if download.Size <= 0 || !strings.HasSuffix(download.Filename, ".zip") {
		t.Fatalf("download = %+v", download)
	}
	if !strings.Contains(download.ContentDisposition(), "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition = %q", download.ContentDisposition())
	}
	// 文件被清理后 → 404「已过期」。
	delete(repo.files, reply.JobID)
	mustExportError(t, mustDownloadErr(service.OpenJobFile(ctx, reply.JobID)), 404, "文件已清理")
}

func mustDownloadErr(_ *ExportDownload, err error) error { return err }

// ---------------------------------------------------------------- worker

func TestRunExportJobSuccessAndIdempotency(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 第一次执行：2 个成员（排除 is_test），3 行；零记录成员也要有 BOM+表头文件。
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("RunExportJob() error = %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusSuccess || job.Rows != 3 || job.Students != 2 || job.Bytes <= 0 {
		t.Fatalf("worker 成功结果 = %+v", job)
	}
	if job.FinishedAt <= 0 || job.ExpiresAt <= job.FinishedAt {
		t.Fatalf("worker 完成时间/过期时间 = %+v", job)
	}
	if repo.finishCalls != 1 || repo.writeZipCalls != 1 || repo.clearActiveCalls != 1 {
		t.Fatalf("仓库调用 = finish %d / zip %d / clear %d", repo.finishCalls, repo.writeZipCalls, repo.clearActiveCalls)
	}
	if _, exists := repo.active[300]; exists {
		t.Fatalf("成功后 active 闸门未释放")
	}
	entries := readZipEntries(t, repo.files[reply.JobID])
	if len(entries) != 2 {
		t.Fatalf("ZIP 条目数 = %d, want 2: %v", len(entries), entries)
	}
	zhang, ok := entries["2023001234-张三.csv"]
	if !ok {
		t.Fatalf("缺少张三条目: %v", entries)
	}
	if rows := countExportCSVRows(t, zhang); rows != 2 {
		t.Fatalf("张三 CSV 行数 = %d, want 2", rows)
	}
	li, ok := entries["2023001235-李四.csv"]
	if !ok {
		t.Fatalf("缺少李四条目: %v", entries)
	}
	if rows := countExportCSVRows(t, li); rows != 1 {
		t.Fatalf("李四 CSV 行数 = %d, want 1", rows)
	}

	// 幂等：success + 文件存在 → 重复投递直接返回，不重复生成。
	beforeZip := repo.writeZipCalls
	beforeFinish := repo.finishCalls
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("重复投递应幂等返回 nil: %v", err)
	}
	if repo.writeZipCalls != beforeZip || repo.finishCalls != beforeFinish {
		t.Fatalf("重复投递重新生成了 ZIP: zip %d→%d finish %d→%d",
			beforeZip, repo.writeZipCalls, beforeFinish, repo.finishCalls)
	}
}

func TestRunExportJobSkipsMissing(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	// 任务不存在（已过期/已清理）→ nil，不报错。
	payload := event.ExportJobPayload{
		JobID: "ffffffffffffffffffffffffffffffff", OperatorID: 300, Scope: "class", TargetID: 10,
		From: 0, To: exportJobFixedNow().Unix(), Format: "csv",
	}
	if err := service.RunExportJob(context.Background(), payload); err != nil {
		t.Fatalf("任务不存在应静默跳过: %v", err)
	}
}

// TestRunExportJobRequeueDoesNotStickRunning 覆盖 P1-B：asynq ShutdownTimeout 超时 requeue 不递增
// Retried，重启后首次投递 retryCount 仍为 0；此时必须返回可重试 error（让 asynq 计一次重试），
// 下一次 retryCount=1 的投递才继续执行，任务不能永久卡 running。
func TestRunExportJobRequeueDoesNotStickRunning(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 模拟进程被 ShutdownTimeout 强杀后任务被 requeue：job 停在 running，startedAt 很近。
	repo.jobs[reply.JobID].Status = ExportJobStatusRunning
	repo.jobs[reply.JobID].StartedAt = exportJobFixedNow().Add(-time.Second).Unix()
	service.retryCountFn = func(context.Context) int { return 0 }

	err := service.RunExportJob(ctx, payload)
	if err == nil {
		t.Fatal("requeue 后首次投递（retryCount=0）必须返回可重试 error，不能静默跳过")
	}
	if errors.Is(err, asynq.SkipRetry) {
		t.Fatal("requeue 首次投递不能返回 SkipRetry（否则 asynq 直接归档，任务永久卡 running）")
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusRunning {
		t.Fatalf("requeue 首次投递不应改状态，实际 %+v", job)
	}
	if repo.failCalls != 0 || repo.clearActiveCalls != 0 || repo.writeZipCalls != 0 {
		t.Fatalf("requeue 首次投递不应 Fail/审计/ClearActive/生成 ZIP: fail=%d clear=%d zip=%d",
			repo.failCalls, repo.clearActiveCalls, repo.writeZipCalls)
	}

	// asynq 计一次重试后再次投递（retryCount=1）→ 正常完成。
	service.retryCountFn = func(context.Context) int { return 1 }
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("retryCount=1 时应继续执行并成功: %v", err)
	}
	job, _ = repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusSuccess {
		t.Fatalf("重试后任务状态 = %+v, want success", job)
	}
}

func TestRunExportJobTooLargeAtWorker(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 创建后上限收紧（模拟队列积压期间数据增长）：worker 必须 fail(too_large) 且不重试。
	service.limits.MaxRows = 2
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("worker 超限应落 failed 返回 nil（不重试）: %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusFailed || job.ErrorCode != "too_large" {
		t.Fatalf("worker 超限结果 = %+v", job)
	}
	if repo.failCalls != 1 || repo.writeZipCalls != 0 || repo.clearActiveCalls != 1 {
		t.Fatalf("仓库调用 = fail %d / zip %d / clear %d", repo.failCalls, repo.writeZipCalls, repo.clearActiveCalls)
	}
}

func TestRunExportJobTransientFailureNonTerminalKeepsRunning(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// P2-1/2：非终态失败保持 running、不写失败审计、不清 active，返回 error 交给 asynq 重试。
	reader.countErr = errors.New("pg down")
	err := service.RunExportJob(ctx, payload)
	if err == nil {
		t.Fatal("非终态瞬态错误应返回 error 让 asynq 重试")
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusRunning {
		t.Fatalf("非终态失败应保持 running，实际 %+v", job)
	}
	if job.ErrorCode != "" {
		t.Fatalf("非终态失败不应写入 errorCode: %+v", job)
	}
	if repo.failCalls != 0 || repo.clearActiveCalls != 0 || repo.finishCalls != 0 {
		t.Fatalf("非终态失败不应 Fail/ClearActive/Finish: fail=%d clear=%d finish=%d",
			repo.failCalls, repo.clearActiveCalls, repo.finishCalls)
	}
	// active 闸门保留，防用户在上一次任务重试期间重复创建。
	if repo.active[300] != reply.JobID {
		t.Fatalf("非终态失败不应释放 active 闸门")
	}
}

func TestRunExportJobTransientFailureTerminalFails(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// retryCount == MaxRetry（1）即终态：落 failed + 失败审计 + 释放 active，且不再返回 error。
	service.retryCountFn = func(context.Context) int { return event.ExportJobMaxRetry }
	reader.countErr = errors.New("pg down")
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("终态失败应落 failed 后返回 nil（不再重试）: %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusFailed || job.ErrorCode != "internal" {
		t.Fatalf("终态失败状态 = %+v", job)
	}
	if repo.failCalls != 1 || repo.clearActiveCalls != 1 {
		t.Fatalf("终态失败应 Fail+ClearActive: fail=%d clear=%d", repo.failCalls, repo.clearActiveCalls)
	}
	if _, exists := repo.active[300]; exists {
		t.Fatalf("终态失败应释放 active 闸门")
	}
}

func TestRunExportJobTargetGoneFailsTerminal(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 排队期间班级被归档/删除（bridge 返回 404）。
	delete(bridge.classes, 10)
	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("目标不存在应落 failed 返回 nil: %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusFailed || job.ErrorCode != "not_found" {
		t.Fatalf("目标不存在结果 = %+v", job)
	}
	if repo.clearActiveCalls != 1 {
		t.Fatalf("终态失败应释放 active 闸门，实际 %d", repo.clearActiveCalls)
	}
}

func TestRunExportJobRunningRetryProceeds(t *testing.T) {
	reader, bridge, repo, queue := asyncExportFixture(t)
	service := newAsyncExportTestService(reader, bridge, repo, queue, DefaultExportLimits(), nil)
	ctx := exportSessionCtx(300, 1, "coach", "助教")
	reply := mustCreateJob(t, service, ctx, &ExportCreateJobRequest{Scope: "class", TargetID: 10})
	payload := decodeEnqueuedPayload(t, queue, 0)

	// 模拟上一轮 Finish 写失败：任务停在 running、startedAt 很近；但本次是 asynq 显式重试，
	// 必须继续执行，否则任务会永远卡在 running。
	repo.jobs[reply.JobID].Status = ExportJobStatusRunning
	repo.jobs[reply.JobID].StartedAt = exportJobFixedNow().Add(-time.Second).Unix()
	service.retryCountFn = func(context.Context) int { return 1 }

	if err := service.RunExportJob(ctx, payload); err != nil {
		t.Fatalf("running 任务在 asynq 重试时应继续执行: %v", err)
	}
	job, _ := repo.Get(context.Background(), reply.JobID)
	if job.Status != ExportJobStatusSuccess {
		t.Fatalf("重试后任务状态 = %+v, want success", job)
	}
}
