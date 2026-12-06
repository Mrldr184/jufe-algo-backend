package service

// 二期任务判定引擎表驱动单测（spec §8.2 口径已定死）：
// 布置前 AC 自动打钩、刷题量窗口去重、过期窗口外 AC 不计、人工覆盖优先、撤销后回自动、力扣拒绝。

import (
	"testing"

	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
)

// testProblemItem 构造一个指定题 item。
func testProblemItem(id int64, platform, key string) model.TaskItem {
	return model.TaskItem{ID: uint(id), ItemType: model.TaskItemTypeProblem, Platform: platform, ProblemKey: key}
}

// testCountItem 构造一个刷题量 item。
func testCountItem(id int64, target int) model.TaskItem {
	count := target
	return model.TaskItem{ID: uint(id), ItemType: model.TaskItemTypeCount, TargetCount: &count}
}

// testManualItem 构造一个手动项。
func testManualItem(id int64) model.TaskItem {
	return model.TaskItem{ID: uint(id), ItemType: model.TaskItemTypeManual, ManualTitle: "手动任务"}
}

func TestComputeTaskProgress(t *testing.T) {
	userID := int64(100)
	problemItem := testProblemItem(1, "CodeForces", "1A")
	countItem := testCountItem(2, 3)
	manualItem := testManualItem(3)

	tests := []struct {
		name        string
		items       []model.TaskItem
		manual      map[int64]bool
		solved      map[dal.SolvedPair]struct{}
		countAC     int64
		wantDone    bool
		wantDoneNum int
		wantSources map[int64]string
	}{
		{
			name:        "指定题布置前已 AC（生涯 AC 即完成）",
			items:       []model.TaskItem{problemItem},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID, Platform: "CodeForces", ProblemKey: "1-A"}: {}},
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{1: "auto"},
		},
		{
			name:        "指定题未 AC",
			items:       []model.TaskItem{problemItem},
			solved:      map[dal.SolvedPair]struct{}{},
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{1: "none"},
		},
		{
			name:        "指定题只认当前用户与对应平台题号",
			items:       []model.TaskItem{problemItem},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID + 1, Platform: "CodeForces", ProblemKey: "1-A"}: {}, {UserID: userID, Platform: "CodeForces", ProblemKey: "2-B"}: {}},
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{1: "none"},
		},
		{
			name:        "刷题量窗口内达标",
			items:       []model.TaskItem{countItem},
			countAC:     3,
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{2: "auto"},
		},
		{
			name:        "刷题量差一题不达标",
			items:       []model.TaskItem{countItem},
			countAC:     2,
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{2: "none"},
		},
		{
			name:        "窗口外 AC 不计入（countAC 只含窗口内去重题数）",
			items:       []model.TaskItem{countItem},
			countAC:     0,
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{2: "none"},
		},
		{
			name:        "手动项仅人工确认",
			items:       []model.TaskItem{manualItem},
			manual:      map[int64]bool{3: true},
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{3: "manual"},
		},
		{
			name:        "手动项未确认",
			items:       []model.TaskItem{manualItem},
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{3: "none"},
		},
		{
			name:        "人工确认覆盖自动未命中（指定题未 AC 也能人工打钩）",
			items:       []model.TaskItem{problemItem},
			manual:      map[int64]bool{1: true},
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{1: "manual"},
		},
		{
			name:        "人工确认优先于自动命中",
			items:       []model.TaskItem{problemItem},
			manual:      map[int64]bool{1: true},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID, Platform: "CodeForces", ProblemKey: "1-A"}: {}},
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{1: "manual"},
		},
		{
			name:        "撤销人工确认后回落到自动判定",
			items:       []model.TaskItem{problemItem},
			manual:      map[int64]bool{},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID, Platform: "CodeForces", ProblemKey: "1-A"}: {}},
			wantDone:    true,
			wantDoneNum: 1,
			wantSources: map[int64]string{1: "auto"},
		},
		{
			name:        "混合任务全部完成",
			items:       []model.TaskItem{problemItem, countItem, manualItem},
			manual:      map[int64]bool{3: true},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID, Platform: "CodeForces", ProblemKey: "1-A"}: {}},
			countAC:     5,
			wantDone:    true,
			wantDoneNum: 3,
			wantSources: map[int64]string{1: "auto", 2: "auto", 3: "manual"},
		},
		{
			name:        "混合任务缺一项不完成",
			items:       []model.TaskItem{problemItem, countItem, manualItem},
			manual:      map[int64]bool{},
			solved:      map[dal.SolvedPair]struct{}{{UserID: userID, Platform: "CodeForces", ProblemKey: "1-A"}: {}},
			countAC:     5,
			wantDone:    false,
			wantDoneNum: 2,
			wantSources: map[int64]string{1: "auto", 2: "auto", 3: "none"},
		},
		{
			name:        "空 item 任务不算完成",
			items:       nil,
			wantDone:    false,
			wantDoneNum: 0,
			wantSources: map[int64]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manual := tt.manual
			if manual == nil {
				manual = map[int64]bool{}
			}
			solved := tt.solved
			if solved == nil {
				solved = map[dal.SolvedPair]struct{}{}
			}
			progress := computeTaskProgress(tt.items, manual, solved, userID, tt.countAC)
			if progress.TotalItems != len(tt.items) {
				t.Fatalf("totalItems = %d, want %d", progress.TotalItems, len(tt.items))
			}
			if progress.Done != tt.wantDone {
				t.Fatalf("done = %v, want %v", progress.Done, tt.wantDone)
			}
			if progress.DoneItems != tt.wantDoneNum {
				t.Fatalf("doneItems = %d, want %d", progress.DoneItems, tt.wantDoneNum)
			}
			if len(progress.Items) != len(tt.items) {
				t.Fatalf("items 数 = %d, want %d", len(progress.Items), len(tt.items))
			}
			for _, entry := range progress.Items {
				wantSource, ok := tt.wantSources[entry.ItemID]
				if !ok {
					continue
				}
				if entry.Source != wantSource {
					t.Fatalf("item %d source = %q, want %q", entry.ItemID, entry.Source, wantSource)
				}
				wantDone := wantSource == "auto" || wantSource == "manual"
				if entry.Done != wantDone {
					t.Fatalf("item %d done = %v, want %v", entry.ItemID, entry.Done, wantDone)
				}
			}
		})
	}
}

func TestCanonicalProblemPairs(t *testing.T) {
	items := []model.TaskItem{
		testProblemItem(1, "CodeForces", "1A"),
		testProblemItem(2, "CodeForces", "1-A"),
		testProblemItem(3, "NowCoder", "1001"),
		testManualItem(4),
		testCountItem(5, 3),
	}
	pairs := canonicalProblemPairs(items)
	if len(pairs) != 2 {
		t.Fatalf("指定题对去重后 = %d, want 2", len(pairs))
	}
	seen := map[[2]string]bool{}
	for _, pair := range pairs {
		seen[pair] = true
	}
	if !seen[[2]string{"CodeForces", "1-A"}] || !seen[[2]string{"NowCoder", "1001"}] {
		t.Fatalf("指定题对内容错误: %v", pairs)
	}
	if !hasCountItems(items) {
		t.Fatal("包含 count item 时应返回 true")
	}
	if hasCountItems([]model.TaskItem{testProblemItem(1, "CodeForces", "1A")}) {
		t.Fatal("不含 count item 时应返回 false")
	}
}

func TestManualSetForUser(t *testing.T) {
	checks := []model.TaskItemCheck{
		{ItemID: 1, UserID: 100},
		{ItemID: 2, UserID: 100},
		{ItemID: 1, UserID: 200},
	}
	manual := manualSetForUser(checks, 100)
	if len(manual) != 2 || !manual[1] || !manual[2] {
		t.Fatalf("人工确认集合错误: %v", manual)
	}
	if manualSetForUser(checks, 300)[1] {
		t.Fatal("其他用户的人工确认不应串到当前用户")
	}
}
