package task

import (
	"strings"
	"testing"

	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// newDryRunDB 构造离线 GORM（DryRun + 禁止自动 Ping）：只生成 SQL、不连数据库，
// 用来断言任务状态机条件不会被后续改动弱化。
func newDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "host=127.0.0.1 user=dryrun dbname=dryrun port=1 sslmode=disable"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("gorm.Open(DryRun) error = %v", err)
	}
	return db
}

func TestMarkJobFailedScopeKeepsStateMachineCondition(t *testing.T) {
	db := newDryRunDB(t)
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return markJobFailedScope(tx, 5).Updates(map[string]interface{}{
			"status": jobStatusFailed,
			"error":  "x",
		})
	})
	for _, want := range []string{`UPDATE "spider_refresh_jobs"`, "status IN ('queued','running')", "id = 5"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("markJobFailed SQL = %q, want 含 %q（必须带状态机条件）", sql, want)
		}
	}
}

func TestExpireStaleActiveJobsScopeKeepsConditions(t *testing.T) {
	db := newDryRunDB(t)
	fullSQL := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return expireStaleActiveJobsScope(tx, 7, "").Updates(map[string]interface{}{"status": jobStatusFailed})
	})
	for _, want := range []string{"user_id = 7", "status IN ('queued','running')", "updated_at < NOW() - (7200 * INTERVAL '1 second')", "(current_platform = '' OR total_platforms <> 1)"} {
		if !strings.Contains(fullSQL, want) {
			t.Fatalf("expire(full) SQL = %q, want 含 %q", fullSQL, want)
		}
	}

	platformSQL := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return expireStaleActiveJobsScope(tx, 7, "AtCoder").Updates(map[string]interface{}{"status": jobStatusFailed})
	})
	want := "(current_platform = 'AtCoder' OR current_platform = '' OR total_platforms <> 1)"
	if !strings.Contains(platformSQL, want) {
		t.Fatalf("expire(platform) SQL = %q, want 含 %q", platformSQL, want)
	}
}

func TestActiveRefreshJobScopeKeepsStateMachineCondition(t *testing.T) {
	db := newDryRunDB(t)
	var jobs []model.SpiderRefreshJob
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return activeRefreshJobScope(tx, 7, "AtCoder").Find(&jobs)
	})
	for _, want := range []string{"user_id = 7", "status IN ('queued','running')", "(current_platform = 'AtCoder' OR current_platform = '' OR total_platforms <> 1)"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("activeRefreshJob SQL = %q, want 含 %q", sql, want)
		}
	}
}

// TestPendingFullSyncPlatformsScope 锁死 B1 修复后的查询口径：
// 必须查出平台名列表（供 spider.IsServerSyncEnabled 过滤无服务端凭据平台），而不是只数个数。
func TestPendingFullSyncPlatformsScope(t *testing.T) {
	db := newDryRunDB(t)
	var platforms []string
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return pendingFullSyncScope(tx, 7).Pluck("platform", &platforms)
	})
	for _, want := range []string{`SELECT "platform" FROM "platforms"`, "user_id = 7", "pending_full_sync = true"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("pendingFullSync SQL = %q, want 含 %q", sql, want)
		}
	}
}

// TestCreateRefreshJobIsDirectInsert：Do 必须是直接 INSERT（不得先 SELECT 再插），
// 唯一活跃索引冲突由 uq_spider_jobs_active 在数据库层裁决。
func TestCreateRefreshJobIsDirectInsert(t *testing.T) {
	db := newDryRunDB(t)
	job := buildRefreshJob(7, true, SourceBindFollowup, 0, "", true)
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return tx.Create(&job)
	})
	if !strings.Contains(sql, `INSERT INTO "spider_refresh_jobs"`) {
		t.Fatalf("create SQL = %q, want INSERT INTO spider_refresh_jobs", sql)
	}
	if strings.Contains(strings.ToUpper(sql), "SELECT") {
		t.Fatalf("create SQL = %q, want 直接 INSERT（不得先查后插）", sql)
	}
	for _, want := range []string{"'queued'", "'bind_followup'", "true", "RETURNING"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("create SQL = %q, want 含 %q", sql, want)
		}
	}
}

// TestDistinctPlatformUserIdsScope：cron 必须直查 platforms（单进程单体后不再经 user 服务 RPC）。
func TestDistinctPlatformUserIdsScope(t *testing.T) {
	db := newDryRunDB(t)
	var ids []int64
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return distinctPlatformUserIdsScope(tx).Pluck("user_id", &ids)
	})
	for _, want := range []string{"SELECT DISTINCT", `"user_id"`, `FROM "platforms"`, "ORDER BY user_id ASC"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("cron SQL = %q, want 含 %q", sql, want)
		}
	}
}
