package service

import (
	"context"
	"testing"
	"time"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// fakeContestCalendarStore 是 contestCalendarStore 的内存实现。
type fakeContestCalendarStore struct {
	rows      []model.ContestEvent
	total     int64
	listErr   error
	lastSeen  *time.Time
	lastErr   error
	gotFilter dal.ContestCalendarListFilter
	gotPlats  []string
	listCalls int
	lastCalls int
}

func (f *fakeContestCalendarStore) List(_ context.Context, filter dal.ContestCalendarListFilter) ([]model.ContestEvent, int64, error) {
	f.listCalls++
	f.gotFilter = filter
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.rows, f.total, nil
}

func (f *fakeContestCalendarStore) LastSyncedAt(_ context.Context, platforms []string) (*time.Time, error) {
	f.lastCalls++
	f.gotPlats = platforms
	if f.lastErr != nil {
		return nil, f.lastErr
	}
	return f.lastSeen, nil
}

func newAuthenticatedContext() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 1, RoleID: 0})
}

func fixedNow() time.Time {
	return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
}

// TestNormalizeContestCalendarQueryDefaults 缺省值：from=now-7d、to=now+30d、phase=all、limit=50、offset=0。
func TestNormalizeContestCalendarQueryDefaults(t *testing.T) {
	now := fixedNow()
	normalized, err := NormalizeContestCalendarQuery(ContestCalendarQuery{}, now)
	if err != nil {
		t.Fatalf("NormalizeContestCalendarQuery() error = %v", err)
	}
	if !normalized.From.Equal(now.Add(-7 * 24 * time.Hour)) {
		t.Fatalf("from = %v, want now-7d", normalized.From)
	}
	if !normalized.To.Equal(now.Add(30 * 24 * time.Hour)) {
		t.Fatalf("to = %v, want now+30d", normalized.To)
	}
	if normalized.Phase != "all" || normalized.Limit != 50 || normalized.Offset != 0 || len(normalized.Platforms) != 0 {
		t.Fatalf("normalized = %+v", normalized)
	}
}

// TestNormalizeContestCalendarQueryRejects 参数校验：负时间戳 / from>to / 非法 phase / 非法平台 / limit 越界 / 负 offset → 400。
func TestNormalizeContestCalendarQueryRejects(t *testing.T) {
	now := fixedNow()
	cases := []struct {
		name  string
		query ContestCalendarQuery
	}{
		{name: "negative from", query: ContestCalendarQuery{From: -1}},
		{name: "negative to", query: ContestCalendarQuery{To: -1}},
		{name: "from after to", query: ContestCalendarQuery{From: now.Unix(), To: now.Add(-time.Hour).Unix()}},
		{name: "invalid phase", query: ContestCalendarQuery{Phase: "past"}},
		{name: "invalid platform", query: ContestCalendarQuery{PlatformCSV: "CodeForces,CodeChef"}},
		{name: "limit too large", query: ContestCalendarQuery{Limit: 201}},
		{name: "limit negative", query: ContestCalendarQuery{Limit: -1}},
		{name: "offset negative", query: ContestCalendarQuery{Offset: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NormalizeContestCalendarQuery(tc.query, now); err == nil || kerrors.Code(err) != 400 {
				t.Fatalf("NormalizeContestCalendarQuery(%+v) error = %v, want 400", tc.query, err)
			}
		})
	}
}

// TestNormalizeContestCalendarQueryPlatforms 平台 CSV：大小写归一、去重、跳过空段。
func TestNormalizeContestCalendarQueryPlatforms(t *testing.T) {
	normalized, err := NormalizeContestCalendarQuery(ContestCalendarQuery{PlatformCSV: " codeforces , AtCoder,CodeForces,, "}, fixedNow())
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	want := []string{"CodeForces", "AtCoder"}
	if len(normalized.Platforms) != len(want) {
		t.Fatalf("platforms = %v, want %v", normalized.Platforms, want)
	}
	for i := range want {
		if normalized.Platforms[i] != want[i] {
			t.Fatalf("platforms = %v, want %v", normalized.Platforms, want)
		}
	}
}

// TestContestCalendarPhaseBoundaries phase 边界：start 之前=upcoming；start<=now<end=ongoing；end<=now=finished。
func TestContestCalendarPhaseBoundaries(t *testing.T) {
	now := fixedNow()
	start := now.Add(-time.Hour)
	end := now.Add(time.Hour)
	cases := []struct {
		name      string
		startAt   time.Time
		endAt     time.Time
		wantPhase string
	}{
		{name: "before start", startAt: start, endAt: end, wantPhase: "ongoing"},
		{name: "exactly start", startAt: now, endAt: end, wantPhase: "ongoing"},
		{name: "exactly end", startAt: start, endAt: now, wantPhase: "finished"},
		{name: "future", startAt: now.Add(time.Hour), endAt: now.Add(2 * time.Hour), wantPhase: "upcoming"},
		{name: "past", startAt: now.Add(-2 * time.Hour), endAt: now.Add(-time.Hour), wantPhase: "finished"},
	}
	for _, tc := range cases {
		if got := contestCalendarPhase(tc.startAt, tc.endAt, now); got != tc.wantPhase {
			t.Fatalf("%s: phase = %q, want %q", tc.name, got, tc.wantPhase)
		}
	}
}

// TestContestCalendarServiceListMapsRows 查询结果映射：unix 秒、phase 服务端计算、lastSyncedAt=MAX(last_seen_at)。
func TestContestCalendarServiceListMapsRows(t *testing.T) {
	now := fixedNow()
	lastSeen := now.Add(-5 * time.Minute)
	store := &fakeContestCalendarStore{
		rows: []model.ContestEvent{
			{ID: 1, Platform: "CodeForces", PlatformContestID: "2294", Title: "Round 1139", URL: "https://codeforces.com/contest/2294",
				StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour), DurationSeconds: 3600, RuleType: "CF", Kind: "other", Source: "api"},
			{ID: 2, Platform: "AtCoder", PlatformContestID: "abc488", Title: "ABC 488", StartAt: now.Add(-30 * time.Minute), EndAt: now.Add(30 * time.Minute),
				DurationSeconds: 3600, RuleType: "ABC", Kind: "other", Source: "html"},
		},
		total:    2,
		lastSeen: &lastSeen,
	}
	service := &ContestCalendarService{store: store, now: func() time.Time { return now }}

	response, err := service.List(newAuthenticatedContext(), ContestCalendarQuery{Phase: "all"})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if store.listCalls != 1 || store.lastCalls != 1 {
		t.Fatalf("store calls = %d/%d, want 1/1", store.listCalls, store.lastCalls)
	}
	if !store.gotFilter.Now.Equal(now) || store.gotFilter.Limit != 50 || store.gotFilter.Phase != "all" {
		t.Fatalf("filter = %+v", store.gotFilter)
	}
	if response.Data.Total != 2 || len(response.Data.Items) != 2 {
		t.Fatalf("data = %+v", response.Data)
	}
	first := response.Data.Items[0]
	if first.StartAt != now.Add(time.Hour).Unix() || first.EndAt != now.Add(2*time.Hour).Unix() || first.Phase != "upcoming" {
		t.Fatalf("item[0] = %+v", first)
	}
	if response.Data.Items[1].Phase != "ongoing" {
		t.Fatalf("item[1].phase = %q, want ongoing", response.Data.Items[1].Phase)
	}
	if response.Data.LastSyncedAt != lastSeen.Unix() {
		t.Fatalf("lastSyncedAt = %d, want %d", response.Data.LastSyncedAt, lastSeen.Unix())
	}
}

// TestContestCalendarServiceListEmptyLastSyncedAt 无数据时 lastSyncedAt=0、items 为空数组而不是 null。
func TestContestCalendarServiceListEmptyLastSyncedAt(t *testing.T) {
	now := fixedNow()
	store := &fakeContestCalendarStore{rows: []model.ContestEvent{}, total: 0, lastSeen: nil}
	service := &ContestCalendarService{store: store, now: func() time.Time { return now }}

	response, err := service.List(newAuthenticatedContext(), ContestCalendarQuery{})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if response.Data.LastSyncedAt != 0 || response.Data.Total != 0 || response.Data.Items == nil {
		t.Fatalf("data = %+v", response.Data)
	}
}

// TestContestCalendarServiceRequiresLogin 未登录 401（全局 session 中间件之外的 service 兜底）。
func TestContestCalendarServiceRequiresLogin(t *testing.T) {
	service := &ContestCalendarService{store: &fakeContestCalendarStore{}, now: func() time.Time { return fixedNow() }}
	_, err := service.List(context.Background(), ContestCalendarQuery{})
	if err == nil || kerrors.Code(err) != 401 {
		t.Fatalf("List() error = %v, want 401", err)
	}
}

// TestContestCalendarServiceStoreErrors 查询失败返回 500 通用文案（不泄露 DB 原文）。
func TestContestCalendarServiceStoreErrors(t *testing.T) {
	now := fixedNow()
	service := &ContestCalendarService{store: &fakeContestCalendarStore{listErr: context.DeadlineExceeded}, now: func() time.Time { return now }}
	_, err := service.List(newAuthenticatedContext(), ContestCalendarQuery{})
	if err == nil || kerrors.Code(err) != 500 {
		t.Fatalf("list error = %v, want 500", err)
	}
	service = &ContestCalendarService{store: &fakeContestCalendarStore{total: 1, lastErr: context.DeadlineExceeded}, now: func() time.Time { return now }}
	_, err = service.List(newAuthenticatedContext(), ContestCalendarQuery{})
	if err == nil || kerrors.Code(err) != 500 {
		t.Fatalf("lastSyncedAt error = %v, want 500", err)
	}
}
