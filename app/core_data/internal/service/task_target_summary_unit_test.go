package service

// B7 目标任务汇总纯规则单测（不依赖数据库）：
// 参数归一化、缓存 key 收敛/失效清单、登录与参数校验。

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestNormalizeTargetSummaryTarget 只支持 class/team 且 targetId>0。
func TestNormalizeTargetSummaryTarget(t *testing.T) {
	tests := []struct {
		name     string
		inType   string
		inID     int64
		wantType string
		wantErr  bool
	}{
		{name: "class", inType: "class", inID: 7, wantType: "class"},
		{name: "team 大写去空格", inType: " Team ", inID: 9, wantType: "team"},
		{name: "user 不支持", inType: "user", inID: 1, wantErr: true},
		{name: "空类型", inType: "", inID: 1, wantErr: true},
		{name: "ID 为 0", inType: "class", inID: 0, wantErr: true},
		{name: "ID 为负", inType: "team", inID: -3, wantErr: true},
	}
	for _, tt := range tests {
		gotType, gotID, err := normalizeTargetSummaryTarget(tt.inType, tt.inID)
		if tt.wantErr {
			if kerrors.Code(err) != 400 {
				t.Fatalf("%s: err=%v, want 400", tt.name, err)
			}
			continue
		}
		if err != nil || gotType != tt.wantType || gotID != tt.inID {
			t.Fatalf("%s: (%q,%d,%v), want (%q,%d)", tt.name, gotType, gotID, err, tt.wantType, tt.inID)
		}
	}
}

// TestTaskTargetSummaryStatusKey 状态集合收敛为 active/archived/all，顺序无关。
func TestTaskTargetSummaryStatusKey(t *testing.T) {
	tests := []struct {
		statuses []string
		want     string
	}{
		{[]string{model.TaskStatusActive}, "active"},
		{[]string{model.TaskStatusArchived}, "archived"},
		{[]string{model.TaskStatusActive, model.TaskStatusArchived}, "all"},
		{[]string{model.TaskStatusArchived, model.TaskStatusActive}, "all"},
	}
	for _, tt := range tests {
		if got := taskTargetSummaryStatusKey(tt.statuses); got != tt.want {
			t.Fatalf("taskTargetSummaryStatusKey(%v) = %q, want %q", tt.statuses, got, tt.want)
		}
	}
}

// TestTaskTargetSummaryCacheKey 缓存 key 必须含 targetType/targetId/status，不同对象互不串数据。
func TestTaskTargetSummaryCacheKey(t *testing.T) {
	classKey := taskTargetSummaryCacheKey("class", 10, "active")
	if classKey != "task:target-summary:v1:class:10:active" {
		t.Fatalf("class key = %q", classKey)
	}
	teamKey := taskTargetSummaryCacheKey("team", 10, "active")
	archivedKey := taskTargetSummaryCacheKey("class", 10, "archived")
	if classKey == teamKey || classKey == archivedKey {
		t.Fatalf("对象/状态不同必须不同 key: class=%q team=%q archived=%q", classKey, teamKey, archivedKey)
	}
}

// TestTaskTargetSummaryCacheKeysForTargets 失效清单：class/team 各 3 种状态、去重、忽略 user 对象。
func TestTaskTargetSummaryCacheKeysForTargets(t *testing.T) {
	targets := []model.TaskTarget{
		{TargetType: model.TaskTargetTypeClass, TargetID: 10},
		{TargetType: model.TaskTargetTypeTeam, TargetID: 30},
		{TargetType: model.TaskTargetTypeUser, TargetID: 1},   // 不参与对象汇总缓存
		{TargetType: model.TaskTargetTypeClass, TargetID: 10}, // 重复
		{TargetType: model.TaskTargetTypeTeam, TargetID: 0},   // 非法 id 仍生成 key 但不会被本接口用到
	}
	keys := taskTargetSummaryCacheKeysForTargets(targets)
	// class:10 / team:30 → 各 3 个；team:0 也算 3 个（target 表不应出现，但函数不做业务校验）。
	if len(keys) != 9 {
		t.Fatalf("keys = %d, want 9: %v", len(keys), keys)
	}
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if !strings.HasPrefix(key, "task:target-summary:v1:") {
			t.Fatalf("key 前缀错误: %q", key)
		}
		if _, ok := seen[key]; ok {
			t.Fatalf("key 重复: %q", key)
		}
		seen[key] = struct{}{}
	}
	for _, want := range []string{
		"task:target-summary:v1:class:10:active",
		"task:target-summary:v1:class:10:archived",
		"task:target-summary:v1:class:10:all",
		"task:target-summary:v1:team:30:active",
	} {
		if _, ok := seen[want]; !ok {
			t.Fatalf("缺少失效 key %q: %v", want, keys)
		}
	}
}

// TestTargetSummaryLoginAndParams 登录态与参数校验（在触达 DB/组织桥之前返回）。
func TestTargetSummaryLoginAndParams(t *testing.T) {
	service := &TaskService{}
	if _, err := service.TargetSummary(context.Background(), &TaskTargetSummaryRequest{TargetType: "class", TargetID: 1}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 err=%v, want 401", err)
	}
	ctx := auth.WithSession(context.Background(), &auth.Session{UserID: 1, RoleID: 0})
	if _, err := service.TargetSummary(ctx, nil); kerrors.Code(err) != 400 {
		t.Fatalf("空请求 err=%v, want 400", err)
	}
	if _, err := service.TargetSummary(ctx, &TaskTargetSummaryRequest{TargetType: "user", TargetID: 1}); kerrors.Code(err) != 400 {
		t.Fatalf("targetType=user err=%v, want 400", err)
	}
	if _, err := service.TargetSummary(ctx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 0}); kerrors.Code(err) != 400 {
		t.Fatalf("targetId=0 err=%v, want 400", err)
	}
	if _, err := service.TargetSummary(ctx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 1, Status: "bogus"}); kerrors.Code(err) != 400 {
		t.Fatalf("非法 status err=%v, want 400", err)
	}
	// 合法参数但组织桥未装配：内部错误（不 panic）。
	if _, err := service.TargetSummary(ctx, &TaskTargetSummaryRequest{TargetType: "class", TargetID: 1}); kerrors.Code(err) != 500 {
		t.Fatalf("组织桥未装配 err=%v, want 500", err)
	}
}
