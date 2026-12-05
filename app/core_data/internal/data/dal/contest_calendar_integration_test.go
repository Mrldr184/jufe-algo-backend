//go:build integration

package dal

// C3 赛历 DAL 集成测试（默认不参与 CI）：需要真实 PostgreSQL 16（v1 基线，contest_calendar 已在迁移中）。
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -count=1 -tags=integration -run TestContestCalendar ./app/core_data/internal/data/dal
//
// 覆盖：upsert 幂等（行数不变、first_seen_at 不变、last_seen_at 刷新）、raw 合法 JSONB、
// 过滤/phase/排序/分页/lastSyncedAt（真实 SQL 行为）。本文件会 DROP/CREATE public schema 后重跑迁移，必须 -p 1 串行。

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"jufe-algo/app/common/data/migrate"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/migrations"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const contestCalendarTestHost = "127.0.0.1"
const contestCalendarTestPort = "15433"

func openContestCalendarIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN 未设置，跳过赛历集成测试")
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("JUFE_TEST_POSTGRES_DSN 不是合法 URL: %v", err)
	}
	host, port := parsed.Hostname(), parsed.Port()
	if (host != contestCalendarTestHost && host != "localhost") || port != contestCalendarTestPort {
		t.Fatalf("拒绝执行 DROP SCHEMA：DSN 必须指向一次性测试容器 %s:%s，实际 host=%q port=%q",
			contestCalendarTestHost, contestCalendarTestPort, host, port)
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

func mustUpsertCalendarEvents(t *testing.T, dal *ContestCalendarDal, events []model.ContestEvent, now time.Time) {
	t.Helper()
	if _, err := dal.UpsertEvents(context.Background(), events, now); err != nil {
		t.Fatalf("UpsertEvents(%v) error = %v", now, err)
	}
}

func mustReadCalendarEvents(t *testing.T, gdb *gorm.DB) map[string]model.ContestEvent {
	t.Helper()
	var rows []model.ContestEvent
	if err := gdb.Order("platform, platform_contest_id").Find(&rows).Error; err != nil {
		t.Fatalf("读取 contest_calendar 失败: %v", err)
	}
	result := make(map[string]model.ContestEvent, len(rows))
	for _, row := range rows {
		result[row.Platform+"/"+row.PlatformContestID] = row
	}
	return result
}

func contestEvent(platform, contestID, title string, startAt time.Time, durationSeconds int) model.ContestEvent {
	return model.ContestEvent{
		Platform:          platform,
		PlatformContestID: contestID,
		Title:             title,
		URL:               "https://example.com/" + contestID,
		StartAt:           startAt.UTC(),
		DurationSeconds:   durationSeconds,
		EndAt:             startAt.UTC().Add(time.Duration(durationSeconds) * time.Second),
		RuleType:          "CF",
		Kind:              "other",
		Source:            "api",
		Raw:               json.RawMessage(`{"id":"` + contestID + `"}`),
	}
}

// TestContestCalendarUpsertIdempotent upsert 幂等：同 (platform,id) 二次写入行数不变，
// first_seen_at 保持首次值、last_seen_at 刷新、业务字段被更新、raw 为合法 JSONB。
func TestContestCalendarUpsertIdempotent(t *testing.T) {
	gdb := openContestCalendarIntegrationDB(t)
	calendarDal := NewContestCalendarDal(&data.Data{DB: gdb})
	first := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	startAt := first.Add(24 * time.Hour)

	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{
		contestEvent("CodeForces", "2294", "Codeforces Round 1139", startAt, 7200),
		contestEvent("AtCoder", "abc488", "ABC 488", startAt.Add(time.Hour), 6000),
	}, first)

	// 第二轮：同一平台同一 external id，标题/时长/raw 变化 → 只更新不新增。
	updated := contestEvent("CodeForces", "2294", "Codeforces Round 1139 (Div. 2)", startAt, 5400)
	updated.Raw = json.RawMessage(`{"id":"2294","updated":true}`)
	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{updated}, second)

	rows := mustReadCalendarEvents(t, gdb)
	if len(rows) != 2 {
		t.Fatalf("行数 = %d, want 2（同 (platform,platform_contest_id) 只一行）", len(rows))
	}
	cf, ok := rows["CodeForces/2294"]
	if !ok {
		t.Fatal("缺少 CodeForces/2294")
	}
	if !cf.FirstSeenAt.Equal(first) {
		t.Fatalf("first_seen_at = %v, want %v（upsert 不得覆盖首次时间）", cf.FirstSeenAt, first)
	}
	if !cf.LastSeenAt.Equal(second) {
		t.Fatalf("last_seen_at = %v, want %v（每轮刷新）", cf.LastSeenAt, second)
	}
	if cf.Title != "Codeforces Round 1139 (Div. 2)" || cf.DurationSeconds != 5400 {
		t.Fatalf("业务字段未更新: %+v", cf)
	}
	var rawUpdated string
	if err := gdb.Raw("SELECT raw->>'updated' FROM contest_calendar WHERE platform = 'CodeForces' AND platform_contest_id = '2294'").Scan(&rawUpdated).Error; err != nil {
		t.Fatalf("读取 raw JSONB 失败: %v", err)
	}
	if strings.TrimSpace(rawUpdated) != "true" {
		t.Fatalf("raw JSONB 内容 = %q, want true", rawUpdated)
	}
}

// TestContestCalendarListFiltersPhaseOrderPagination 真实 SQL 的过滤/phase/排序/分页。
func TestContestCalendarListFiltersPhaseOrderPagination(t *testing.T) {
	gdb := openContestCalendarIntegrationDB(t)
	calendarDal := NewContestCalendarDal(&data.Data{DB: gdb})
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	cfSeen := now.Add(-10 * time.Minute)
	atSeen := now.Add(-5 * time.Minute)
	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{
		contestEvent("CodeForces", "future-b", "Future B", now.Add(time.Hour), 3600),
		contestEvent("CodeForces", "future-a", "Future A", now.Add(2*time.Hour), 3600),
		contestEvent("CodeForces", "finished-c", "Finished C", now.Add(-3*time.Hour), 3600),
	}, cfSeen)
	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{
		contestEvent("AtCoder", "ongoing-a", "Ongoing A", now.Add(-30*time.Minute), 3600),
		contestEvent("AtCoder", "finished-old", "Finished Old", now.Add(-10*24*time.Hour), 3600),
	}, atSeen)

	from := now.Add(-7 * 24 * time.Hour)
	to := now.Add(7 * 24 * time.Hour)
	base := ContestCalendarListFilter{From: from, To: to, Now: now, Limit: 10, Offset: 0}

	upcoming, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "upcoming"
		return filter
	}())
	if err != nil {
		t.Fatalf("List(upcoming) error = %v", err)
	}
	if total != 2 || len(upcoming) != 2 {
		t.Fatalf("upcoming total/rows = %d/%d, want 2/2: %+v", total, len(upcoming), upcoming)
	}
	if upcoming[0].PlatformContestID != "future-b" || upcoming[1].PlatformContestID != "future-a" {
		t.Fatalf("upcoming 排序 = %s,%s, want future-b,future-a（start_at ASC）", upcoming[0].PlatformContestID, upcoming[1].PlatformContestID)
	}

	ongoing, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "ongoing"
		return filter
	}())
	if err != nil || total != 1 || len(ongoing) != 1 || ongoing[0].PlatformContestID != "ongoing-a" {
		t.Fatalf("ongoing = %+v total=%d err=%v, want ongoing-a", ongoing, total, err)
	}

	finished, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "finished"
		return filter
	}())
	if err != nil || total != 1 || len(finished) != 1 || finished[0].PlatformContestID != "finished-c" {
		t.Fatalf("finished = %+v total=%d err=%v, want finished-c（-10d 行在窗口外）", finished, total, err)
	}

	all, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "all"
		return filter
	}())
	if err != nil || total != 4 || len(all) != 4 {
		t.Fatalf("all total/rows = %d/%d err=%v, want 4/4", total, len(all), err)
	}
	wantOrder := []string{"finished-c", "ongoing-a", "future-b", "future-a"}
	for i, want := range wantOrder {
		if all[i].PlatformContestID != want {
			t.Fatalf("all 排序[%d] = %s, want %s（start_at ASC）", i, all[i].PlatformContestID, want)
		}
	}

	page, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "all"
		filter.Limit = 2
		filter.Offset = 1
		return filter
	}())
	if err != nil || total != 4 || len(page) != 2 || page[0].PlatformContestID != "ongoing-a" || page[1].PlatformContestID != "future-b" {
		t.Fatalf("分页 rows=%v total=%d err=%v, want [ongoing-a future-b]/4", pageIDList(page), total, err)
	}

	cfOnly, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.Phase = "all"
		filter.Platforms = []string{"CodeForces"}
		return filter
	}())
	if err != nil || total != 3 || len(cfOnly) != 3 {
		t.Fatalf("CodeForces 过滤 total/rows = %d/%d err=%v, want 3/3", total, len(cfOnly), err)
	}

	// from/to 窗口：To 截断未来场次。
	pastOnly, total, err := calendarDal.List(context.Background(), func() ContestCalendarListFilter {
		filter := base
		filter.To = now
		return filter
	}())
	if err != nil || total != 2 {
		t.Fatalf("To=now total = %d err=%v, want 2（两场已开始/结束）", total, err)
	}
	_ = pastOnly
}

func pageIDList(rows []model.ContestEvent) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.PlatformContestID)
	}
	return ids
}

// TestContestCalendarLastSyncedAt lastSyncedAt = 筛选平台集合 MAX(last_seen_at)：全平台取最大、单平台取该平台、无数据 0。
func TestContestCalendarLastSyncedAt(t *testing.T) {
	gdb := openContestCalendarIntegrationDB(t)
	calendarDal := NewContestCalendarDal(&data.Data{DB: gdb})
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cfSeen := now.Add(-10 * time.Minute)
	atSeen := now.Add(-5 * time.Minute)
	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{
		contestEvent("CodeForces", "2294", "CF", now.Add(time.Hour), 3600),
	}, cfSeen)
	mustUpsertCalendarEvents(t, calendarDal, []model.ContestEvent{
		contestEvent("AtCoder", "abc488", "ABC", now.Add(2*time.Hour), 3600),
	}, atSeen)

	all, err := calendarDal.LastSyncedAt(context.Background(), nil)
	if err != nil || all == nil || !all.Equal(atSeen) {
		t.Fatalf("LastSyncedAt(all) = %v err=%v, want %v", all, err, atSeen)
	}
	cfOnly, err := calendarDal.LastSyncedAt(context.Background(), []string{"CodeForces"})
	if err != nil || cfOnly == nil || !cfOnly.Equal(cfSeen) {
		t.Fatalf("LastSyncedAt(CodeForces) = %v err=%v, want %v", cfOnly, err, cfSeen)
	}
	qoj, err := calendarDal.LastSyncedAt(context.Background(), []string{"QOJ"})
	if err != nil || qoj != nil {
		t.Fatalf("LastSyncedAt(QOJ) = %v err=%v, want nil（无数据返回 0 由调用方映射）", qoj, err)
	}
}
