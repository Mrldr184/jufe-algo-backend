//go:build integration

package task

// C2 单一任务状态机集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（v1 基线）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -tags=integration -run TestSpiderJobLifecycleIntegration ./app/core_data/task
//
// 覆盖：活跃任务范围冲突（advisory lock + SQL 语义）、卡死任务 expired 清理后同 (user,platform,kind)
// 可再建、单平台 queued→idle 回滚、pending_full_sync 只认服务端平台、合并 bind 任务查询。
// 必须 -p 1 串行：本文件会 DROP/CREATE public schema 后重跑 v1 基线迁移。

import (
	"context"
	"net/url"
	"os"
	"testing"

	"jufe-algo/app/common/data/migrate"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/migrations"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const lifecycleTestHost = "127.0.0.1"
const lifecycleTestPort = "15433"

// openLifecycleIntegrationDB 连接一次性测试库、重建 public schema 并跑 v1 基线迁移。
func openLifecycleIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过任务状态机集成测试")
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("JUFE_TEST_POSTGRES_DSN 不是合法 URL: %v", err)
	}
	host, port := parsed.Hostname(), parsed.Port()
	if (host != lifecycleTestHost && host != "localhost") || port != lifecycleTestPort {
		t.Fatalf("拒绝执行 DROP SCHEMA：DSN 必须指向一次性测试容器 %s:%s，实际 host=%q port=%q",
			lifecycleTestHost, lifecycleTestPort, host, port)
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := sqlDB.Exec("DROP SCHEMA IF EXISTS public CASCADE; CREATE SCHEMA public;"); err != nil {
		t.Fatalf("重建测试库 schema 失败: %v", err)
	}
	if err := migrate.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		t.Fatalf("测试库迁移失败: %v", err)
	}
	return gdb
}

// mustSeedPlatform 写入绑定行（spider_sync_statuses 的复合外键要求 platforms 先存在）。
func mustSeedPlatform(t *testing.T, gdb *gorm.DB, userID int64, platform, username string) {
	t.Helper()
	if err := gdb.Exec(
		"INSERT INTO platforms (user_id, platform, username, binding_version, bound_at) VALUES (?, ?, ?, 1, NOW())",
		userID, platform, username,
	).Error; err != nil {
		t.Fatalf("写入 platforms 失败: %v", err)
	}
}

func mustJobStatus(t *testing.T, gdb *gorm.DB, jobID int64) model.SpiderRefreshJob {
	t.Helper()
	var job model.SpiderRefreshJob
	if err := gdb.Where("id = ?", jobID).First(&job).Error; err != nil {
		t.Fatalf("读取 job %d 失败: %v", jobID, err)
	}
	return job
}

// TestSpiderJobLifecycleIntegration 覆盖单一任务状态机的关键 DB 语义。
func TestSpiderJobLifecycleIntegration(t *testing.T) {
	gdb := openLifecycleIntegrationDB(t)
	store := &gormSpiderJobStore{db: gdb}
	spiderTask := NewSpiderTaskWithDB(nil, gdb)
	_ = spiderTask // 仅复用 store 构造函数语义，本测试不投递 asynq。

	// 1) 全平台任务活跃时，任何范围任务都冲突（advisory lock + 范围重叠语义）。
	full := &model.SpiderRefreshJob{UserID: 7, Platform: "", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(full); err != nil {
		t.Fatalf("创建全平台任务失败: %v", err)
	}
	otherFull := &model.SpiderRefreshJob{UserID: 7, Platform: "", Kind: model.SpiderJobKindCron, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(otherFull); err == nil {
		t.Fatal("全平台任务活跃时再建全平台任务应冲突")
	}
	scoped := &model.SpiderRefreshJob{UserID: 7, Platform: "AtCoder", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(scoped); err == nil {
		t.Fatal("全平台任务活跃时单平台任务应冲突")
	}
	// 全平台任务终态后，单平台任务可建；不同平台互不冲突。
	if err := gdb.Model(&model.SpiderRefreshJob{}).Where("id = ?", full.ID).Update("status", model.SpiderJobStatusSuccess).Error; err != nil {
		t.Fatalf("收尾全平台任务失败: %v", err)
	}
	atCoder := &model.SpiderRefreshJob{UserID: 7, Platform: "AtCoder", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(atCoder); err != nil {
		t.Fatalf("单平台任务应可建: %v", err)
	}
	codeforces := &model.SpiderRefreshJob{UserID: 7, Platform: "CodeForces", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(codeforces); err != nil {
		t.Fatalf("不同平台任务不应互相冲突: %v", err)
	}
	if err := gdb.Model(&model.SpiderRefreshJob{}).Where("id IN ?", []int64{atCoder.ID, codeforces.ID}).Update("status", model.SpiderJobStatusSuccess).Error; err != nil {
		t.Fatalf("收尾单平台任务失败: %v", err)
	}

	// 2) 卡死任务清理：queued/running 超阈值 → expired，释放活跃键后可再建同 (user,platform,kind)。
	stale := &model.SpiderRefreshJob{UserID: 8, Platform: "", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(stale); err != nil {
		t.Fatalf("创建卡死任务失败: %v", err)
	}
	if err := gdb.Exec(
		"UPDATE spider_refresh_jobs SET created_at = NOW() - INTERVAL '3 hours', started_at = NOW() - INTERVAL '3 hours' WHERE id = ?",
		stale.ID,
	).Error; err != nil {
		t.Fatalf("模拟卡死任务失败: %v", err)
	}
	if err := store.ExpireStaleActiveJobs(8, ""); err != nil {
		t.Fatalf("过期清理失败: %v", err)
	}
	expired := mustJobStatus(t, gdb, stale.ID)
	if expired.Status != model.SpiderJobStatusExpired {
		t.Fatalf("卡死任务 status = %q, want expired", expired.Status)
	}
	if expired.ErrorCode != "expired" || expired.FinishedAt == nil {
		t.Fatalf("expired 任务 error_code/finished_at = %q/%v, want expired/非空", expired.ErrorCode, expired.FinishedAt)
	}
	again := &model.SpiderRefreshJob{UserID: 8, Platform: "", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(again); err != nil {
		t.Fatalf("expired 后同 (user,platform,kind) 必须可再建: %v", err)
	}

	// 3) 单平台 queued → idle 回滚（入队失败兜底），不覆盖 running/success。
	mustSeedPlatform(t, gdb, 9, "AtCoder", "tourist")
	if err := gdb.Exec(
		"INSERT INTO spider_sync_statuses (user_id, platform, mode, status) VALUES (9, 'AtCoder', 'server', 'idle')",
	).Error; err != nil {
		t.Fatalf("写入同步状态失败: %v", err)
	}
	store.MarkPlatformQueued(9, "AtCoder")
	var queued model.SpiderSyncStatus
	if err := gdb.Where("user_id = ? AND platform = ?", 9, "AtCoder").First(&queued).Error; err != nil || queued.Status != model.SpiderSyncStatusQueued {
		t.Fatalf("MarkPlatformQueued status = %q err=%v, want queued", queued.Status, err)
	}
	store.MarkPlatformIdleIfQueued(9, "AtCoder")
	var idle model.SpiderSyncStatus
	if err := gdb.Where("user_id = ? AND platform = ?", 9, "AtCoder").First(&idle).Error; err != nil || idle.Status != model.SpiderSyncStatusIdle {
		t.Fatalf("MarkPlatformIdleIfQueued status = %q err=%v, want idle", idle.Status, err)
	}

	// 4) HasPendingFullSync 只认服务端可抓取平台（插件平台脏标不触发合并 bind 补跑）。
	registerTaskTestProviders()
	mustSeedPlatform(t, gdb, 10, "LuoGu", "12345")
	if err := gdb.Exec(
		"INSERT INTO spider_sync_statuses (user_id, platform, mode, status, pending_full_sync) VALUES (10, 'LuoGu', 'plugin', 'idle', TRUE)",
	).Error; err != nil {
		t.Fatalf("写入洛谷待补标记失败: %v", err)
	}
	if pending, err := store.HasPendingFullSync(10); err != nil || pending {
		t.Fatalf("HasPendingFullSync(仅洛谷) = (%v,%v), want (false,nil)", pending, err)
	}
	mustSeedPlatform(t, gdb, 10, "CodeForces", "tourist")
	if err := gdb.Exec(
		"INSERT INTO spider_sync_statuses (user_id, platform, mode, status, pending_full_sync) VALUES (10, 'CodeForces', 'server', 'idle', TRUE)",
	).Error; err != nil {
		t.Fatalf("写入 CodeForces 待补标记失败: %v", err)
	}
	if pending, err := store.HasPendingFullSync(10); err != nil || !pending {
		t.Fatalf("HasPendingFullSync(含 CodeForces) = (%v,%v), want (true,nil)", pending, err)
	}

	// 5) 合并 bind 任务查询：ActiveBindJobID / LastBindJobCreatedAt 只认 kind=bind/platform=''。
	if id, err := store.ActiveBindJobID(11); err != nil || id != 0 {
		t.Fatalf("无 bind 任务时 ActiveBindJobID = (%d,%v), want (0,nil)", id, err)
	}
	bindJob := &model.SpiderRefreshJob{UserID: 11, Platform: "", Kind: model.SpiderJobKindBind, Source: SourceBindFollowup, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(bindJob); err != nil {
		t.Fatalf("创建 bind 合并任务失败: %v", err)
	}
	if id, err := store.ActiveBindJobID(11); err != nil || id != bindJob.ID {
		t.Fatalf("ActiveBindJobID = (%d,%v), want (%d,nil)", id, err, bindJob.ID)
	}
	if last, err := store.LastBindJobCreatedAt(11); err != nil || last.IsZero() {
		t.Fatalf("LastBindJobCreatedAt = (%v,%v), want 非零", last, err)
	}
	if err := gdb.Model(&model.SpiderRefreshJob{}).Where("id = ?", bindJob.ID).Update("status", model.SpiderJobStatusSuccess).Error; err != nil {
		t.Fatalf("收尾 bind 任务失败: %v", err)
	}
	if id, err := store.ActiveBindJobID(11); err != nil || id != 0 {
		t.Fatalf("bind 任务终态后 ActiveBindJobID = (%d,%v), want (0,nil)", id, err)
	}
}

// TestExpireStaleActiveJobsAllIntegration 全局清理：所有用户的卡死任务都会被置 expired。
func TestExpireStaleActiveJobsAllIntegration(t *testing.T) {
	gdb := openLifecycleIntegrationDB(t)
	store := &gormSpiderJobStore{db: gdb}
	first := &model.SpiderRefreshJob{UserID: 21, Platform: "", Kind: model.SpiderJobKindCron, Status: model.SpiderJobStatusQueued}
	second := &model.SpiderRefreshJob{UserID: 22, Platform: "AtCoder", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusRunning}
	if err := store.CreateJob(first); err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := store.CreateJob(second); err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := gdb.Exec(
		"UPDATE spider_refresh_jobs SET created_at = NOW() - INTERVAL '3 hours', started_at = NOW() - INTERVAL '3 hours' WHERE id IN ?",
		[]int64{first.ID, second.ID},
	).Error; err != nil {
		t.Fatalf("模拟卡死任务失败: %v", err)
	}
	if err := store.ExpireAllStaleActiveJobs(); err != nil {
		t.Fatalf("全局过期清理失败: %v", err)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if got := mustJobStatus(t, gdb, id); got.Status != model.SpiderJobStatusExpired {
			t.Fatalf("job %d status = %q, want expired", id, got.Status)
		}
	}
	// 未卡死的活跃任务不受影响。
	fresh := &model.SpiderRefreshJob{UserID: 23, Platform: "", Kind: model.SpiderJobKindManual, Status: model.SpiderJobStatusQueued}
	if err := store.CreateJob(fresh); err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := store.ExpireAllStaleActiveJobs(); err != nil {
		t.Fatalf("全局过期清理失败: %v", err)
	}
	if got := mustJobStatus(t, gdb, fresh.ID); got.Status != model.SpiderJobStatusQueued {
		t.Fatalf("新鲜任务 status = %q, want queued（未被误 expire）", got.Status)
	}
}
