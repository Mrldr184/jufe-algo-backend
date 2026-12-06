package service

// 异步导出任务存储（03 §7.4-§7.6）：Redis hash + 用户 zset + active 闸门 + EXPORT_DIR 文件。
//
// 硬约束（04 §2 / 05 §2）：
//   - 零 schema 迁移：任务状态只在 Redis（每任务 <1KB，24h TTL 自然过期），文件只落磁盘；
//   - 文件绝不进 Redis（512MB noeviction 红线）；文件名白名单 export:job:v1:<32hex>.zip；
//   - jobId = crypto/rand 16 字节 → 32 位小写 hex（不可猜测，无需数据库序列）；
//   - 文件 0600、目录 0750，先写 .tmp 再 fsync + rename 原子完成；
//   - 24h 后 Redis 键过期 + 文件按 mtime 由 cron 清理，下载前同时校验二者。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/common/event"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
)

// 任务状态机（03 §7.6）：queued → running → success；running → failed。
const (
	ExportJobStatusQueued  = "queued"
	ExportJobStatusRunning = "running"
	ExportJobStatusSuccess = "success"
	ExportJobStatusFailed  = "failed"
)

const (
	exportJobKeyPrefix     = "export:job:v1:"
	exportUserKeyPrefix    = "export:user:v1:"
	exportActiveKeySuffix  = ":active"
	exportJobDefaultDir    = "./data/exports"
	exportUserKeepRecent   = 50
	ExportJobTTL           = 24 * time.Hour
	exportActiveTTL        = 10 * time.Minute
	exportFileRetention    = 24 * time.Hour
	exportJobRunningStale  = 10 * time.Minute // running 超过该时长视为上一轮进程被杀，允许重跑
	exportJobCleanupSuffix = ".zip"
	exportJobTmpSuffix     = ".tmp"
)

// 导出任务存储错误（服务层映射为 409/404/503）。
var (
	// ErrExportJobActive 表示该用户已有进行中的导出任务（GET jobs 列表可见）。
	ErrExportJobActive = errors.New("export job: 已有进行中的导出任务")
	// ErrExportFileNotFound 表示任务文件不存在或已过期。
	ErrExportFileNotFound = errors.New("export job: 导出文件不存在或已过期")
	// ErrExportDisabled 表示 EXPORT_ENABLED=false，异步导出整体关闭。
	ErrExportDisabled = errors.New("export job: 异步导出未启用")
)

// ExportJob 是导出任务的内存快照（Redis hash 的唯一真相映射）。
type ExportJob struct {
	JobID        string
	OperatorID   int64
	OperatorRole int
	Scope        string
	TargetID     int64
	TargetName   string
	Format       string
	Status       string
	Rows         int64
	Students     int
	Bytes        int64
	CreatedAt    int64
	StartedAt    int64
	FinishedAt   int64
	ExpiresAt    int64
	ErrorCode    string
	ErrorMessage string
	FileName     string // ZIP 下载文件名（UTF-8；创建时按班级/队名快照）
}

// ExportFileHandle 是一次下载所需的文件句柄与元信息。
type ExportFileHandle struct {
	File    *os.File
	Size    int64
	ModTime time.Time
}

// ExportJobRepository 是任务状态 + 文件的抽象（生产实现 *ExportJobStore；单测注入内存 fake）。
type ExportJobRepository interface {
	// Enabled 返回异步导出是否可用（EXPORT_ENABLED=false 或目录不可写时返回错误 → 接口 503）。
	Enabled() error
	// Create 写入 hash/zset 并抢占 active 闸门；已有进行中任务返回 ErrExportJobActive。
	Create(ctx context.Context, job *ExportJob) error
	// Get 读取任务快照；不存在返回 (nil, nil)。
	Get(ctx context.Context, jobID string) (*ExportJob, error)
	// UpdateRunning 置 status=running 并刷新 startedAt（同时清空上一次失败信息）。
	UpdateRunning(ctx context.Context, job *ExportJob, startedAt int64) error
	// Finish 置 status=success 并写入 rows/students/bytes/finishedAt/expiresAt。
	Finish(ctx context.Context, job *ExportJob) error
	// Fail 置 status=failed 并写入 errorCode/errorMessage/finishedAt。
	Fail(ctx context.Context, job *ExportJob) error
	// DeleteOnCreateFailure 在入队失败时删除 hash/zset 并释放 active 闸门（不留僵尸任务）。
	DeleteOnCreateFailure(ctx context.Context, job *ExportJob) error
	// ClearActive 释放 active 闸门（仅当值仍是该 jobId）。
	ClearActive(ctx context.Context, operatorID int64, jobID string) error
	// ListByUser 返回该用户最近的任务（zset 倒序），过滤 Redis 已过期/文件已丢失的条目。
	ListByUser(ctx context.Context, operatorID int64, limit int) ([]*ExportJob, error)
	// FileExists 判断任务 ZIP 是否还在磁盘上。
	FileExists(jobID string) bool
	// WriteZip 创建 <jobId>.zip.tmp，调用 build 写入后 fsync + rename 为 <jobId>.zip，返回文件字节数。
	WriteZip(jobID string, build func(w io.Writer) error) (int64, error)
	// OpenFile 打开任务 ZIP（不存在返回 ErrExportFileNotFound）。
	OpenFile(jobID string) (ExportFileHandle, error)
	// CleanupFiles 删除 mtime 超过 24h 的 *.zip/*.tmp，返回删除数量。
	CleanupFiles() (int, error)
	// Dir 返回 EXPORT_DIR（自检/测试用）。
	Dir() string
}

// ExportJobStore 是 ExportJobRepository 的 Redis + 磁盘实现。
type ExportJobStore struct {
	rdb     *redis.Client
	dir     string
	enabled bool
	now     func() time.Time
	initErr error
}

// NewExportJobStore 构造任务存储：EXPORT_DIR 默认 ./data/exports，EXPORT_ENABLED 默认 true；
// 目录在构造期尽力创建（0750），失败只记录 initErr 并让异步接口降级 503，不影响主站启动。
func NewExportJobStore(rdb *redis.Client) *ExportJobStore {
	dir := strings.TrimSpace(os.Getenv("EXPORT_DIR"))
	if dir == "" {
		dir = exportJobDefaultDir
	}
	enabled := true
	if raw := strings.TrimSpace(os.Getenv("EXPORT_ENABLED")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			log.Warnf("export job: EXPORT_ENABLED=%q 不是合法布尔值，按默认 true 处理", raw)
		} else {
			enabled = parsed
		}
	}
	return newExportJobStore(rdb, dir, enabled, time.Now)
}

// newExportJobStore 是内部构造函数（测试可注入目录/开关/时钟）。
func newExportJobStore(rdb *redis.Client, dir string, enabled bool, clock func() time.Time) *ExportJobStore {
	if clock == nil {
		clock = time.Now
	}
	store := &ExportJobStore{rdb: rdb, dir: dir, enabled: enabled, now: clock}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		store.initErr = fmt.Errorf("export job: 创建 EXPORT_DIR 失败: %w", err)
		log.Errorf("export job: 创建 EXPORT_DIR(%s) 失败，异步导出将降级 503: %v", dir, err)
	}
	return store
}

// NewExportJobID 生成 32 位小写 hex 的 jobId（crypto/rand 16 字节）。
func NewExportJobID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("export job: 生成 jobId 失败: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// Enabled 实现 ExportJobRepository。
func (s *ExportJobStore) Enabled() error {
	if s == nil {
		return fmt.Errorf("export job store: 未初始化")
	}
	if !s.enabled {
		return ErrExportDisabled
	}
	if s.initErr != nil {
		return s.initErr
	}
	if s.rdb == nil {
		return fmt.Errorf("export job store: Redis 未初始化")
	}
	return nil
}

// Dir 实现 ExportJobRepository。
func (s *ExportJobStore) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Create 实现 ExportJobRepository：先 SETNX active 闸门，再写 hash/zset。
func (s *ExportJobStore) Create(ctx context.Context, job *ExportJob) error {
	if err := s.Enabled(); err != nil {
		return err
	}
	if job == nil || !event.IsExportJobID(job.JobID) || job.OperatorID <= 0 {
		return fmt.Errorf("export job: 非法任务快照")
	}
	activeKey := exportActiveKey(job.OperatorID)
	acquired, err := s.rdb.SetNX(ctx, activeKey, job.JobID, exportActiveTTL).Result()
	if err != nil {
		return err
	}
	if !acquired {
		return ErrExportJobActive
	}
	jobKey := exportJobKey(job.JobID)
	userKey := exportUserKey(job.OperatorID)
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, jobKey, job.hashFields())
	pipe.Expire(ctx, jobKey, ExportJobTTL)
	pipe.ZAdd(ctx, userKey, redis.Z{Score: float64(job.CreatedAt), Member: job.JobID})
	// 只保留最近 50 条：有序集合 rank 0 为最早创建，删除 0..-(51)。
	pipe.ZRemRangeByRank(ctx, userKey, 0, int64(-(exportUserKeepRecent + 1)))
	pipe.Expire(ctx, userKey, ExportJobTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		_ = s.rdb.Del(ctx, jobKey).Err()
		_ = s.clearActive(ctx, job.OperatorID, job.JobID)
		return err
	}
	_ = s.rdb.Expire(ctx, activeKey, exportActiveTTL).Err()
	return nil
}

// Get 实现 ExportJobRepository。
func (s *ExportJobStore) Get(ctx context.Context, jobID string) (*ExportJob, error) {
	if s == nil || s.rdb == nil {
		return nil, fmt.Errorf("export job store: 未初始化")
	}
	if !event.IsExportJobID(jobID) {
		return nil, nil
	}
	values, err := s.rdb.HGetAll(ctx, exportJobKey(jobID)).Result()
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, nil
	}
	return exportJobFromHash(jobID, values), nil
}

// UpdateRunning 实现 ExportJobRepository。
func (s *ExportJobStore) UpdateRunning(ctx context.Context, job *ExportJob, startedAt int64) error {
	if job == nil {
		return fmt.Errorf("export job: 任务快照为 nil")
	}
	job.Status = ExportJobStatusRunning
	job.StartedAt = startedAt
	job.FinishedAt = 0
	job.ErrorCode = ""
	job.ErrorMessage = ""
	return s.save(ctx, job)
}

// Finish 实现 ExportJobRepository：成功终态 + 续期 hash/zset 24h（与文件 mtime 对齐）。
func (s *ExportJobStore) Finish(ctx context.Context, job *ExportJob) error {
	if job == nil {
		return fmt.Errorf("export job: 任务快照为 nil")
	}
	job.Status = ExportJobStatusSuccess
	job.ErrorCode = ""
	job.ErrorMessage = ""
	if err := s.save(ctx, job); err != nil {
		return err
	}
	_, err := s.rdb.Expire(ctx, exportUserKey(job.OperatorID), ExportJobTTL).Result()
	return err
}

// Fail 实现 ExportJobRepository。
func (s *ExportJobStore) Fail(ctx context.Context, job *ExportJob) error {
	if job == nil {
		return fmt.Errorf("export job: 任务快照为 nil")
	}
	job.Status = ExportJobStatusFailed
	return s.save(ctx, job)
}

// save 覆盖式写回全部 hash 字段并续期 24h。
func (s *ExportJobStore) save(ctx context.Context, job *ExportJob) error {
	if s == nil || s.rdb == nil {
		return fmt.Errorf("export job store: 未初始化")
	}
	jobKey := exportJobKey(job.JobID)
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, jobKey, job.hashFields())
	pipe.Expire(ctx, jobKey, ExportJobTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// DeleteOnCreateFailure 实现 ExportJobRepository（入队失败清理，避免僵尸任务）。
func (s *ExportJobStore) DeleteOnCreateFailure(ctx context.Context, job *ExportJob) error {
	if job == nil || s == nil || s.rdb == nil {
		return nil
	}
	pipe := s.rdb.TxPipeline()
	pipe.Del(ctx, exportJobKey(job.JobID))
	pipe.ZRem(ctx, exportUserKey(job.OperatorID), job.JobID)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	return s.clearActive(ctx, job.OperatorID, job.JobID)
}

// ClearActive 实现 ExportJobRepository。
func (s *ExportJobStore) ClearActive(ctx context.Context, operatorID int64, jobID string) error {
	if s == nil || s.rdb == nil {
		return nil
	}
	return s.clearActive(ctx, operatorID, jobID)
}

// clearActive 仅当 active 值仍是该 jobId 时删除（Lua 原子，避免误删后一个任务）。
func (s *ExportJobStore) clearActive(ctx context.Context, operatorID int64, jobID string) error {
	return clearActiveScript.Run(ctx, s.rdb, []string{exportActiveKey(operatorID)}, jobID).Err()
}

var clearActiveScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// ListByUser 实现 ExportJobRepository：zset 倒序取最近 50 条，过滤过期/文件丢失条目。
func (s *ExportJobStore) ListByUser(ctx context.Context, operatorID int64, limit int) ([]*ExportJob, error) {
	if s == nil || s.rdb == nil {
		return nil, fmt.Errorf("export job store: 未初始化")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > exportUserKeepRecent {
		limit = exportUserKeepRecent
	}
	userKey := exportUserKey(operatorID)
	jobIDs, err := s.rdb.ZRevRange(ctx, userKey, 0, int64(exportUserKeepRecent-1)).Result()
	if err != nil {
		return nil, err
	}
	if len(jobIDs) == 0 {
		return []*ExportJob{}, nil
	}
	pipe := s.rdb.Pipeline()
	commands := make([]*redis.MapStringStringCmd, len(jobIDs))
	for i, jobID := range jobIDs {
		commands[i] = pipe.HGetAll(ctx, exportJobKey(jobID))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	now := s.now().Unix()
	jobs := make([]*ExportJob, 0, limit)
	stale := make([]any, 0)
	for i, jobID := range jobIDs {
		values, err := commands[i].Result()
		if err != nil || len(values) == 0 {
			stale = append(stale, jobID)
			continue
		}
		job := exportJobFromHash(jobID, values)
		if job.ExpiresAt > 0 && now > job.ExpiresAt {
			stale = append(stale, jobID)
			continue
		}
		// 「我的导出」过滤掉文件已不存在的成功任务（文件被手工清理/磁盘异常）。
		if job.Status == ExportJobStatusSuccess && !s.FileExists(jobID) {
			stale = append(stale, jobID)
			continue
		}
		jobs = append(jobs, job)
		if len(jobs) >= limit {
			break
		}
	}
	if len(stale) > 0 {
		_ = s.rdb.ZRem(ctx, userKey, stale...).Err()
	}
	return jobs, nil
}

// FileExists 实现 ExportJobRepository。
func (s *ExportJobStore) FileExists(jobID string) bool {
	if s == nil || s.dir == "" || !event.IsExportJobID(jobID) {
		return false
	}
	info, err := os.Stat(s.zipPath(jobID))
	return err == nil && !info.IsDir()
}

// WriteZip 实现 ExportJobRepository：先写 <jobId>.zip.tmp，fsync 后 rename 为 <jobId>.zip（0600）。
func (s *ExportJobStore) WriteZip(jobID string, build func(w io.Writer) error) (int64, error) {
	if s == nil || !event.IsExportJobID(jobID) {
		return 0, fmt.Errorf("export job: 非法 jobId")
	}
	if s.initErr != nil {
		return 0, s.initErr
	}
	tmpPath := s.zipPath(jobID) + exportJobTmpSuffix
	finalPath := s.zipPath(jobID)
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, fmt.Errorf("export job: 创建临时文件失败: %w", err)
	}
	buildErr := build(file)
	if buildErr == nil {
		buildErr = file.Sync()
	}
	if closeErr := file.Close(); buildErr == nil {
		buildErr = closeErr
	}
	if buildErr != nil {
		_ = os.Remove(tmpPath)
		return 0, buildErr
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, fmt.Errorf("export job: 提交 ZIP 文件失败: %w", err)
	}
	info, err := os.Stat(finalPath)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// OpenFile 实现 ExportJobRepository。
func (s *ExportJobStore) OpenFile(jobID string) (ExportFileHandle, error) {
	if s == nil || !event.IsExportJobID(jobID) {
		return ExportFileHandle{}, ErrExportFileNotFound
	}
	file, err := os.Open(s.zipPath(jobID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ExportFileHandle{}, ErrExportFileNotFound
		}
		return ExportFileHandle{}, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return ExportFileHandle{}, err
	}
	if info.IsDir() {
		_ = file.Close()
		return ExportFileHandle{}, ErrExportFileNotFound
	}
	return ExportFileHandle{File: file, Size: info.Size(), ModTime: info.ModTime()}, nil
}

// CleanupFiles 实现 ExportJobRepository：删除 mtime 超过 24h 的 *.zip/*.tmp（不 SCAN Redis）。
func (s *ExportJobStore) CleanupFiles() (int, error) {
	if s == nil || s.dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := s.now().Add(-exportFileRetention)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, exportJobCleanupSuffix) && !strings.HasSuffix(name, exportJobTmpSuffix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err == nil || errors.Is(err, os.ErrNotExist) {
			removed++
		}
	}
	return removed, nil
}

// zipPath 返回任务 ZIP 的绝对/相对路径（jobID 已通过白名单校验，禁止拼接用户输入）。
func (s *ExportJobStore) zipPath(jobID string) string {
	return filepath.Join(s.dir, jobID+exportJobCleanupSuffix)
}

// hashFields 把任务快照映射为 Redis hash 字段（03 §7.4 字段名）。
func (j *ExportJob) hashFields() map[string]any {
	return map[string]any{
		"operatorId":   j.OperatorID,
		"operatorRole": j.OperatorRole,
		"scope":        j.Scope,
		"targetId":     j.TargetID,
		"targetName":   j.TargetName,
		"format":       j.Format,
		"status":       j.Status,
		"rows":         j.Rows,
		"students":     j.Students,
		"bytes":        j.Bytes,
		"createdAt":    j.CreatedAt,
		"startedAt":    j.StartedAt,
		"finishedAt":   j.FinishedAt,
		"expiresAt":    j.ExpiresAt,
		"errorCode":    j.ErrorCode,
		"errorMessage": j.ErrorMessage,
		"fileName":     j.FileName,
	}
}

// exportJobFromHash 从 Redis hash 还原任务快照（缺字段按零值，解析失败不 panic）。
func exportJobFromHash(jobID string, values map[string]string) *ExportJob {
	return &ExportJob{
		JobID:        jobID,
		OperatorID:   parseExportJobInt(values["operatorId"]),
		OperatorRole: int(parseExportJobInt(values["operatorRole"])),
		Scope:        values["scope"],
		TargetID:     parseExportJobInt(values["targetId"]),
		TargetName:   values["targetName"],
		Format:       values["format"],
		Status:       values["status"],
		Rows:         parseExportJobInt(values["rows"]),
		Students:     int(parseExportJobInt(values["students"])),
		Bytes:        parseExportJobInt(values["bytes"]),
		CreatedAt:    parseExportJobInt(values["createdAt"]),
		StartedAt:    parseExportJobInt(values["startedAt"]),
		FinishedAt:   parseExportJobInt(values["finishedAt"]),
		ExpiresAt:    parseExportJobInt(values["expiresAt"]),
		ErrorCode:    values["errorCode"],
		ErrorMessage: values["errorMessage"],
		FileName:     values["fileName"],
	}
}

func parseExportJobInt(raw string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return value
}

func exportJobKey(jobID string) string {
	return exportJobKeyPrefix + jobID
}

func exportUserKey(operatorID int64) string {
	return exportUserKeyPrefix + strconv.FormatInt(operatorID, 10)
}

func exportActiveKey(operatorID int64) string {
	return exportUserKey(operatorID) + exportActiveKeySuffix
}
