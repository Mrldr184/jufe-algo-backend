package task

import (
	"strings"
	"testing"

	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// newDryRunDB 构造离线 GORM（DryRun + 禁止自动 Ping）：只生成 SQL、不连数据库，
// 用来断言任务状态机写入的列与条件不会被后续改动弱化。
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

// TestSpiderRefreshJobColumns 锁死 v1 任务表列名（不允许回退到旧的 needAll/allowShrink/targetPlatform 等列）。
func TestSpiderRefreshJobColumns(t *testing.T) {
	db := newDryRunDB(t)
	job := model.SpiderRefreshJob{
		UserID:   7,
		Platform: "AtCoder",
		Kind:     model.SpiderJobKindManual,
		Source:   "manual",
		Status:   model.SpiderJobStatusQueued,
	}
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return tx.Create(&job)
	})
	for _, want := range []string{
		`INSERT INTO "spider_refresh_jobs"`,
		`"platform"`, `"kind"`, `"source"`, `"requested_by"`, `"status"`, `"attempts"`, `"error_code"`, `"error_message"`,
		"'AtCoder'", "'manual'", "'queued'",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("create SQL = %q, want 含 %q", sql, want)
		}
	}
	for _, banned := range []string{"need_all", "allow_shrink", "target_platform", "current_platform", "requester_id", "updated_at"} { // 旧列名黑名单
		if strings.Contains(sql, banned) {
			t.Fatalf("create SQL = %q, 不允许旧列 %q", sql, banned)
		}
	}
}

// TestSpiderSyncStatusColumns 锁死 v1 同步状态机列名（绑定与同步解耦）。
func TestSpiderSyncStatusColumns(t *testing.T) {
	db := newDryRunDB(t)
	row := model.SpiderSyncStatus{
		UserID:   7,
		Platform: "CodeForces",
		Mode:     model.SpiderSyncModeServer,
		Status:   model.SpiderSyncStatusIdle,
	}
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return tx.Create(&row)
	})
	for _, want := range []string{
		`INSERT INTO "spider_sync_statuses"`,
		`"mode"`, `"status"`, `"last_started_at"`, `"last_finished_at"`, `"last_success_at"`,
		`"last_error"`, `"last_fetched_count"`, `"consecutive_failure"`, `"head_submit_id"`, `"pending_full_sync"`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("create SQL = %q, want 含 %q", sql, want)
		}
	}
	for _, banned := range []string{"username", "last_skipped_count", "created_at"} {
		if strings.Contains(sql, banned) {
			t.Fatalf("create SQL = %q, 不允许旧列 %q", sql, banned)
		}
	}
}

// TestBuildRefreshJobKinds 锁死任务类型/平台约束：bind 必须合并为全平台任务。
func TestBuildRefreshJobKinds(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		platform string
		wantErr  bool
	}{
		{name: "cron", kind: model.SpiderJobKindCron, wantErr: false},
		{name: "manual all", kind: model.SpiderJobKindManual, wantErr: false},
		{name: "manual one", kind: model.SpiderJobKindManual, platform: "AtCoder", wantErr: false},
		{name: "rebuild", kind: model.SpiderJobKindRebuild, wantErr: false},
		{name: "bind merged", kind: model.SpiderJobKindBind, wantErr: false},
		{name: "bind with platform rejected", kind: model.SpiderJobKindBind, platform: "AtCoder", wantErr: true},
		{name: "unknown kind", kind: "wat", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildRefreshJob(7, tc.kind, tc.platform, "manual", 3)
			if tc.wantErr && err == nil {
				t.Fatalf("buildRefreshJob(%q,%q) error = nil, want err", tc.kind, tc.platform)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("buildRefreshJob(%q,%q) error = %v", tc.kind, tc.platform, err)
			}
		})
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
