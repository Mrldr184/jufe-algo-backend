package service

// 异步导出任务存储单测（不连 Redis/PG）：jobId/键/JSON 快照纯函数 + EXPORT_DIR 文件生命周期。
// Redis hash/zset 的真实行为由演练库/联调验证（本机无 Redis 容器，PR 已注明）。

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/event"
)

func exportJobFixedNow() time.Time {
	return time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
}

func TestNewExportJobID(t *testing.T) {
	seen := make(map[string]struct{}, 16)
	for i := 0; i < 16; i++ {
		jobID, err := NewExportJobID()
		if err != nil {
			t.Fatalf("NewExportJobID() error = %v", err)
		}
		if !event.IsExportJobID(jobID) {
			t.Fatalf("jobId %q 不是 32 位小写 hex", jobID)
		}
		if _, exists := seen[jobID]; exists {
			t.Fatalf("jobId 重复: %s", jobID)
		}
		seen[jobID] = struct{}{}
	}
}

func TestExportJobHashRoundtrip(t *testing.T) {
	job := &ExportJob{
		JobID:        "0123456789abcdef0123456789abcdef",
		OperatorID:   7,
		OperatorRole: 1,
		Scope:        "class",
		TargetID:     12,
		TargetName:   "软件工程 231 班",
		Format:       "csv",
		Status:       ExportJobStatusQueued,
		Rows:         137,
		Students:     3,
		Bytes:        2048,
		CreatedAt:    1765000000,
		StartedAt:    1765000001,
		FinishedAt:   1765000002,
		ExpiresAt:    1765086400,
		ErrorCode:    "",
		ErrorMessage: "",
		FileName:     "软件工程 231 班-历史做题记录-20261206.zip",
	}
	restored := exportJobFromHash(job.JobID, toStringMap(job.hashFields()))
	if *restored != *job {
		t.Fatalf("hash 往返 = %+v, want %+v", restored, job)
	}
	// 缺字段/脏字段按零值处理，不 panic。
	partial := exportJobFromHash(job.JobID, map[string]string{"operatorId": "oops", "status": ExportJobStatusFailed})
	if partial.OperatorID != 0 || partial.Status != ExportJobStatusFailed {
		t.Fatalf("脏 hash 解析 = %+v", partial)
	}
}

// toStringMap 把 hash 字段值转为字符串（Redis hash 的实际存储形态）。
func toStringMap(fields map[string]any) map[string]string {
	result := make(map[string]string, len(fields))
	for key, value := range fields {
		switch typed := value.(type) {
		case string:
			result[key] = typed
		case int:
			result[key] = strconv.Itoa(typed)
		case int64:
			result[key] = strconv.FormatInt(typed, 10)
		default:
			result[key] = ""
		}
	}
	return result
}

func TestBuildAsyncZipFilename(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	name, ascii := buildAsyncZipFilename("class", "软件工程 231 班", 12, now)
	if name != "软件工程 231 班-历史做题记录-20261207.zip" {
		t.Fatalf("ZIP 文件名 = %q", name)
	}
	if ascii != "export-class-12-20261207.zip" {
		t.Fatalf("ASCII 兜底 = %q", ascii)
	}
	// 队名/班级名为空时回退 scope-id；非法字符被清洗。
	emptyName, _ := buildAsyncZipFilename("team", "", 30, now)
	if !strings.HasPrefix(emptyName, "team-历史做题记录-") {
		t.Fatalf("空名称回退 = %q", emptyName)
	}
	cleanName, _ := buildAsyncZipFilename("class", "软/件:231*班", 12, now)
	if strings.ContainsAny(cleanName, "/\\:*?\"<>|") {
		t.Fatalf("文件名未清洗: %q", cleanName)
	}
}

func TestUniqueExportEntryName(t *testing.T) {
	used := make(map[string]struct{})
	first := uniqueExportEntryName("2023001234-张三.csv", used, 1, ExportFormatCSV)
	if first != "2023001234-张三.csv" {
		t.Fatalf("首个条目 = %q", first)
	}
	second := uniqueExportEntryName("2023001234-张三.csv", used, 2, ExportFormatCSV)
	if second != "2023001234-张三-2.csv" {
		t.Fatalf("重名条目 = %q", second)
	}
	third := uniqueExportEntryName("2023001234-张三.csv", used, 2, ExportFormatCSV)
	if third != "2023001234-张三-2-2.csv" {
		t.Fatalf("三重条目 = %q", third)
	}
}

func TestExportJobStoreFileLifecycle(t *testing.T) {
	dir := t.TempDir()
	store := newExportJobStore(nil, dir, true, exportJobFixedNow)
	jobID := "0123456789abcdef0123456789abcdef"

	bytesWritten, err := store.WriteZip(jobID, func(w io.Writer) error {
		_, writeErr := w.Write([]byte("zip-bytes"))
		return writeErr
	})
	if err != nil {
		t.Fatalf("WriteZip() error = %v", err)
	}
	if bytesWritten != int64(len("zip-bytes")) {
		t.Fatalf("WriteZip() bytes = %d", bytesWritten)
	}
	if !store.FileExists(jobID) {
		t.Fatal("WriteZip 后 FileExists 应为 true")
	}
	if _, err := os.Stat(filepath.Join(dir, jobID+".zip.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("临时文件未清理: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, jobID+".zip"))
	if err != nil {
		t.Fatalf("ZIP 未落盘: %v", err)
	}
	// Windows 不支持 Unix 权限位（os.Chmod 只改只读位），CI/Linux 上断言 0600。
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("ZIP 权限 = %o, want 0600", info.Mode().Perm())
	}
	handle, err := store.OpenFile(jobID)
	if err != nil {
		t.Fatalf("OpenFile() error = %v", err)
	}
	defer handle.File.Close()
	if handle.Size != bytesWritten {
		t.Fatalf("OpenFile size = %d", handle.Size)
	}
	content := make([]byte, bytesWritten)
	if _, err := handle.File.Read(content); err != nil {
		t.Fatalf("读取 ZIP 失败: %v", err)
	}
	if string(content) != "zip-bytes" {
		t.Fatalf("ZIP 内容 = %q", string(content))
	}
	// 非法 jobId / 不存在文件都返回 ErrExportFileNotFound。
	if _, err := store.OpenFile("../etc/passwd"); !errors.Is(err, ErrExportFileNotFound) {
		t.Fatalf("非法 jobId 应返回 ErrExportFileNotFound: %v", err)
	}
	if _, err := store.OpenFile("ffffffffffffffffffffffffffffffff"); !errors.Is(err, ErrExportFileNotFound) {
		t.Fatalf("不存在文件应返回 ErrExportFileNotFound: %v", err)
	}
}

func TestExportJobStoreWriteZipFailureCleansTmp(t *testing.T) {
	dir := t.TempDir()
	store := newExportJobStore(nil, dir, true, exportJobFixedNow)
	jobID := "0123456789abcdef0123456789abcdef"
	sentinel := errors.New("build failed")
	if _, err := store.WriteZip(jobID, func(w io.Writer) error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("WriteZip() error = %v, want sentinel", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("失败后不应留下文件: %v", entries)
	}
	if store.FileExists(jobID) {
		t.Fatal("失败后 FileExists 应为 false")
	}
}

func TestExportJobStoreCleanupFiles(t *testing.T) {
	dir := t.TempDir()
	now := exportJobFixedNow()
	store := newExportJobStore(nil, dir, true, func() time.Time { return now })

	writeFile := func(name string, modTime time.Time) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatalf("写文件失败: %v", err)
		}
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatalf("设置 mtime 失败: %v", err)
		}
	}
	writeFile("old.zip", now.Add(-25*time.Hour))
	writeFile("old.tmp", now.Add(-25*time.Hour))
	writeFile("fresh.zip", now.Add(-1*time.Hour))
	writeFile("keep.txt", now.Add(-48*time.Hour))

	removed, err := store.CleanupFiles()
	if err != nil {
		t.Fatalf("CleanupFiles() error = %v", err)
	}
	if removed != 2 {
		t.Fatalf("CleanupFiles() = %d, want 2", removed)
	}
	for _, name := range []string{"old.zip", "old.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("过期文件 %s 未删除", name)
		}
	}
	for _, name := range []string{"fresh.zip", "keep.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("不该删除的文件 %s 被删: %v", name, err)
		}
	}
	// 目录不存在时幂等返回 0。
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("清理测试目录失败: %v", err)
	}
	if removed, err := store.CleanupFiles(); err != nil || removed != 0 {
		t.Fatalf("目录不存在时 CleanupFiles = %d, %v", removed, err)
	}
}

func TestExportJobStoreEnabled(t *testing.T) {
	dir := t.TempDir()
	enabled := newExportJobStore(nil, dir, true, exportJobFixedNow)
	if err := enabled.Enabled(); err == nil {
		t.Fatal("Redis 未初始化时 Enabled 应返回错误（异步接口 503）")
	}
	disabled := newExportJobStore(nil, dir, false, exportJobFixedNow)
	if err := disabled.Enabled(); !errors.Is(err, ErrExportDisabled) {
		t.Fatalf("EXPORT_ENABLED=false 时 Enabled = %v, want ErrExportDisabled", err)
	}
	// EXPORT_DIR 不可写（父路径是文件）时构造期记录 initErr，Enabled 返回错误。
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("写 blocker 失败: %v", err)
	}
	broken := newExportJobStore(nil, filepath.Join(blocker, "exports"), true, exportJobFixedNow)
	if err := broken.Enabled(); err == nil || errors.Is(err, ErrExportDisabled) {
		t.Fatalf("EXPORT_DIR 不可写时 Enabled = %v, want initErr", err)
	}
}
