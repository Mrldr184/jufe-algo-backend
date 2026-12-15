package app_test

// 读时进度（GET /api/achievements 的未解锁项）用真实的 domain.ComputeUser +
// achievement.EvaluateAll 现算；这里只把 Signals 输入换成内存 fake，断言的是
// 「已做 N 题 → 进度 N、未达阈值不解锁」这条行为，不绑 SQL。

import (
	"context"
	"fmt"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/clock"
)

var progressNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

const progressUser = "0192f0c4-7a3b-7c4d-8e9f-000000000001"

// progressInputs is one user's stored history as the repo would return it.
type progressInputs struct {
	eligible  bool
	passwords int
	events    []domain.Event
	totals    []domain.PlatformTotal
	team      domain.TeamAgg
}

func (p progressInputs) GetSignalUser(context.Context, string) (app.SignalUser, bool, error) {
	return app.SignalUser{PasswordChangeCount: p.passwords}, p.eligible, nil
}

func (p progressInputs) ListSignalEventsForUser(context.Context, string) ([]domain.Event, error) {
	return p.events, nil
}

func (p progressInputs) ListSignalPlatformTotalsForUser(context.Context, string) ([]domain.PlatformTotal, error) {
	return p.totals, nil
}

func (p progressInputs) GetSignalTeamAggregateForUser(context.Context, string) (domain.TeamAgg, error) {
	return p.team, nil
}

// solvedOnOnePlatform builds a history of n distinct AC problems.
func solvedOnOnePlatform(n int) progressInputs {
	events := make([]domain.Event, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, domain.Event{
			ProblemKey: fmt.Sprintf("p-%03d", i), Verdict: "AC",
			At: progressNow.Add(-time.Duration(n-i) * time.Hour),
		})
	}
	return progressInputs{eligible: true, events: events,
		totals: []domain.PlatformTotal{{Platform: "CODEFORCES", Solved: int64(n),
			TotalAC: int64(n), TotalSubmit: int64(n), ACSubmit: int64(n)}}}
}

func progressOf(t *testing.T, inputs progressInputs) map[string]int {
	t.Helper()
	service := app.NewAchievementProgressService(inputs, clock.NewFixed(progressNow))
	progress, err := service.Progress(context.Background(), progressUser)
	if err != nil {
		t.Fatalf("Progress: %v", err)
	}
	return progress
}

// TestAchievementProgressReportsCurrentValue 覆盖 P0 的主诉：做过 N 题、未达阈值时
// 该成就的进度必须是 N，而不是 0。
func TestAchievementProgressReportsCurrentValue(t *testing.T) {
	progress := progressOf(t, solvedOnOnePlatform(37))

	if got := progress["hundred-ac"]; got != 37 {
		t.Fatalf("hundred-ac progress = %d, want 37（37 题、阈值 100）", got)
	}
	if got := progress["thousand-ac"]; got != 37 {
		t.Errorf("thousand-ac progress = %d, want 37", got)
	}
	// 阈值封顶：已达成项的 progress 不会超过 target（countResult 语义）。
	if got := progress["ten-ac"]; got != 10 {
		t.Errorf("ten-ac progress = %d, want 10（已达成，封顶 target）", got)
	}
	// 平台数成就按真实平台数：只有 1 个平台 → 1/3，不是 0。
	if got := progress["oj-wanderer"]; got != 1 {
		t.Errorf("oj-wanderer progress = %d, want 1", got)
	}
	// 账号事件成就复用同一个 Signals：改密次数直接进进度。
	if got := progress["amnesia"]; got != 0 {
		t.Errorf("amnesia progress = %d, want 0", got)
	}
}

// TestAchievementProgressSkipsIneligibleUser 断言资格口径（《统计怎么算》）：作业永远不会
// 评估教师/测试号/非 ACTIVE 用户，读路径也不能替他们造出进度。
func TestAchievementProgressSkipsIneligibleUser(t *testing.T) {
	inputs := solvedOnOnePlatform(37)
	inputs.eligible = false
	progress := progressOf(t, inputs)
	if len(progress) != 0 {
		t.Fatalf("progress for ineligible user = %v, want empty（不参与 Signals）", progress)
	}
}

// TestAchievementProgressCountsPasswordChanges 断言账号类成就是单用户口径，
// 不依赖全站分布：改密 4 次 → 4/11。
func TestAchievementProgressCountsPasswordChanges(t *testing.T) {
	inputs := progressInputs{eligible: true, passwords: 4}
	progress := progressOf(t, inputs)
	if got := progress["amnesia"]; got != 4 {
		t.Fatalf("amnesia progress = %d, want 4", got)
	}
}
