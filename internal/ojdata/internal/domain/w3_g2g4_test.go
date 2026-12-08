package domain_test

// G2（M5 百分位最小样本）与 G4（M7 fishingMonth 排序依赖）—— 变异挖出的测试缺口补强。
//
// 缺口根因：原用例的 fixture 数值全为 0，导致 5 人与 11 人算出来都是 0，断言恒真；
// fishingMonth 只构造了 2 个用户，根本触不到「同月 ≥10 提交日」的分支。
// 本文件用**能区分阈值的具体值**与**能进到分支的 fixture**重写这两块。

import (
	"math"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
)

// factsWithNightAC builds N users whose NightAC is strictly increasing (0,10,20,...).
func factsWithNightAC(n int) []domain.Facts {
	facts := make([]domain.Facts, 0, n)
	for i := 0; i < n; i++ {
		facts = append(facts, domain.Facts{UserID: "u" + itoa(i), NightAC: i * 10})
	}
	return facts
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var out []byte
	for i > 0 {
		out = append([]byte{byte('0' + i%10)}, out...)
		i /= 10
	}
	return string(out)
}

// TestG2NightPercentileThreshold 覆盖 G `0「night ≥90 需 ≥11 人」：
// 5 人时所有人必须是 0（不产出），11 人时最高分必须非 0 且等于 10/11*100。
func TestG2NightPercentileThreshold(t *testing.T) {
	small := domain.ApplyDistribution(factsWithNightAC(5))
	if len(small) != 5 {
		t.Fatalf("distribution size = %d, want 5", len(small))
	}
	for i, signals := range small {
		if signals.NightAcPercentile != 0 {
			t.Errorf("5 人样本第 %d 人 night 百分位 = %v, want 0（样本不足不得产出）", i, signals.NightAcPercentile)
		}
	}

	enough := domain.ApplyDistribution(factsWithNightAC(11))
	top := enough[10] // NightAC=100，严格小于它的有 10 人
	want := 100.0 * 10 / 11
	if math.Abs(top.NightAcPercentile-want) > 1e-9 {
		t.Fatalf("11 人样本最高分 night 百分位 = %v, want %v（严格小于 10/11）", top.NightAcPercentile, want)
	}
	if top.NightAcPercentile <= 0 {
		t.Fatalf("11 人样本必须产出非 0 百分位，否则 11 与 1 的阈值无法区分")
	}
	// 中间那个人（NightAC=50，严格小于 5 人）→ 5/11*100。
	if math.Abs(enough[5].NightAcPercentile-100.0*5/11) > 1e-9 {
		t.Errorf("11 人样本中位 night 百分位 = %v, want %v", enough[5].NightAcPercentile, 100.0*5/11)
	}
}

// TestG2OffPeakThresholdMatchesSpec 覆盖「off-peak ≥95 需 ≥21 人」：
// 与 night 同形态 —— 20 人（差 1）不产出、21 人（恰好）产出非 0 且等于 20/21*100。
func TestG2OffPeakThresholdMatchesSpec(t *testing.T) {
	if pct, ok := achievement.Percentile(20, 21, achievement.MinSampleOffPeak); !ok || pct <= 0 {
		t.Fatalf("21 人样本必须产出非 0 百分位，got %v ok=%v", pct, ok)
	} else if math.Abs(pct-100.0*20/21) > 1e-9 {
		t.Fatalf("21 人样本百分位 = %v, want %v", pct, 100.0*20/21)
	}
	if _, ok := achievement.Percentile(4, 5, achievement.MinSampleOffPeak); ok {
		t.Fatalf("5 人样本不得产出 off-peak 百分位（阈值 21）")
	}
	if _, ok := achievement.Percentile(20, 20, achievement.MinSampleOffPeak); ok {
		t.Fatalf("20 人样本不得产出 off-peak 百分位（差 1 人）")
	}
}

// TestG2TodayLuckyThresholdMatchesSpec 覆盖「today-lucky ≥99 需 ≥101 人」。
func TestG2TodayLuckyThresholdMatchesSpec(t *testing.T) {
	if pct, ok := achievement.Percentile(100, 101, achievement.MinSampleTodayTop); !ok || pct <= 0 {
		t.Fatalf("101 人样本必须产出非 0 百分位，got %v ok=%v", pct, ok)
	} else if math.Abs(pct-100.0*100/101) > 1e-9 {
		t.Fatalf("101 人样本百分位 = %v, want %v", pct, 100.0*100/101)
	}
	if _, ok := achievement.Percentile(100, 100, achievement.MinSampleTodayTop); ok {
		t.Fatalf("100 人样本不得产出 today-lucky 百分位（差 1 人）")
	}
}

// fishingEvents 构造同一个月 12 个提交日：含一个连续三天（1/2/3）与 9 个隔天，
// 排序后最长连续 = 3 > 2，因此 FishingMonth 必须为 false。
func fishingEvents() []domain.Event {
	days := []int{7, 1, 21, 3, 15, 2, 11, 19, 5, 17, 9, 13}
	events := make([]domain.Event, 0, len(days))
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	for _, day := range days {
		events = append(events, domain.Event{
			ProblemKey: "P" + itoa(day),
			Verdict:    "AC",
			At:         base.AddDate(0, 0, day-1),
		})
	}
	return events
}

// TestG4FishingMonthIsOrderIndependent 覆盖 G#25「一个月内提交 ≥10 天但最长连续 ≤2 天」：
// 排序依赖若被删除（M7），乱序输入会算出不同的最长连续 → 结果随调用顺序漂移。
func TestG4FishingMonthIsOrderIndependent(t *testing.T) {
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	input := domain.UserInput{UserID: "u1", Events: fishingEvents()}

	first, facts1 := domain.ComputeUser(input, now)
	second, facts2 := domain.ComputeUser(input, now)
	if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(facts1, facts2) {
		t.Fatalf("同一输入两次 ComputeUser 结果不一致（排序依赖被破坏？）")
	}
	// 该 fixture 排序后最长连续为 3，因此不得判定为「三天打鱼」。
	if first.FishingMonth {
		t.Fatalf("FishingMonth = true, want false（该月最长连续 3 天 > 2）")
	}

	// 置换输入顺序：结果必须完全相同（sort.Strings 存在时不依赖事件顺序）。
	base := domain.UserInput{UserID: "u1", Events: fishingEvents()}
	for shift := 1; shift < len(base.Events); shift++ {
		rotated := make([]domain.Event, 0, len(base.Events))
		rotated = append(rotated, base.Events[shift:]...)
		rotated = append(rotated, base.Events[:shift]...)
		signals, _ := domain.ComputeUser(domain.UserInput{UserID: "u1", Events: rotated}, now)
		if signals.FishingMonth != first.FishingMonth {
			t.Fatalf("事件顺序 shift=%d 时 FishingMonth = %v, want %v（结果必须与输入顺序无关）",
				shift, signals.FishingMonth, first.FishingMonth)
		}
	}
}
