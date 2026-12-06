package task

// cron 注册单测（P2-6）：导出文件清理条目必须注册到 cron，并可直接执行验证调用链。

import (
	"testing"

	"github.com/robfig/cron/v3"
)

type fakeExportFileCleaner struct {
	calls   int
	removed int
	err     error
}

func (f *fakeExportFileCleaner) CleanupExportFiles() (int, error) {
	f.calls++
	return f.removed, f.err
}

func TestRegisterExportCleanup(t *testing.T) {
	cleaner := &fakeExportFileCleaner{removed: 2}
	task := &CronTask{exportCleaner: cleaner, cron: cron.New()}
	if err := task.registerExportCleanup(); err != nil {
		t.Fatalf("registerExportCleanup() error = %v", err)
	}
	entries := task.cron.Entries()
	if len(entries) != 1 {
		t.Fatalf("cron 条目数 = %d, want 1", len(entries))
	}
	// 直接执行注册的 Job，断言清理函数被调用（不等真实 10 分钟）。
	entries[0].Job.Run()
	if cleaner.calls != 1 {
		t.Fatalf("CleanupExportFiles 调用次数 = %d, want 1", cleaner.calls)
	}

	// 没有 cleaner 的旧装配（或未初始化 cron）必须幂等返回 nil，不 panic。
	if err := (&CronTask{cron: cron.New()}).registerExportCleanup(); err != nil {
		t.Fatalf("无 cleaner 时 registerExportCleanup() error = %v", err)
	}
	var nilTask *CronTask
	if err := nilTask.registerExportCleanup(); err != nil {
		t.Fatalf("nil CronTask registerExportCleanup() error = %v", err)
	}
}
