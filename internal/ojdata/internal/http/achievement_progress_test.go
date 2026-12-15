package http

// GET /api/achievements 的进度语义（P0：未解锁项不能恒为 0）：
//   - 未解锁项 = 读时现算（真实 achievement.Service / app.AchievementProgressService
//     与真实域规则，只把存储和 Signals 输入换成内存 fake）；
//   - 已解锁项 = 库里的 progress（只增，现算值不得覆盖/回退）；
//   - hidden + locked 仍然不泄漏条件（target 为 null、progress 为 0）。
// 断言的是接口行为，不绑 SQL。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/clock"
)

var (
	achievementNow  = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	achievementUser = "0192f0c4-7a3b-7c4d-8e9f-000000000001"
)

// fakeUnlockStore is the persisted unlock table (one row per unlocked badge).
type fakeUnlockStore struct {
	rows map[string]achievement.Unlock
}

func (f *fakeUnlockStore) UpsertUnlocks(context.Context, string, []achievement.Unlock) error {
	return nil
}

func (f *fakeUnlockStore) ListUnlocks(context.Context, string) ([]achievement.Unlock, error) {
	out := make([]achievement.Unlock, 0, len(f.rows))
	for _, row := range f.rows {
		out = append(out, row)
	}
	return out, nil
}

// fakeSignalInputs is the caller's stored history as the read-time computation sees it.
type fakeSignalInputs struct {
	eligible  bool
	passwords int
	events    []domain.Event
	totals    []domain.PlatformTotal
}

func (f fakeSignalInputs) GetSignalUser(context.Context, string) (app.SignalUser, bool, error) {
	return app.SignalUser{PasswordChangeCount: f.passwords}, f.eligible, nil
}

func (f fakeSignalInputs) ListSignalEventsForUser(context.Context, string) ([]domain.Event, error) {
	return f.events, nil
}

func (f fakeSignalInputs) ListSignalPlatformTotalsForUser(context.Context, string) ([]domain.PlatformTotal, error) {
	return f.totals, nil
}

func (f fakeSignalInputs) GetSignalTeamAggregateForUser(context.Context, string) (domain.TeamAgg, error) {
	return domain.TeamAgg{}, nil
}

// stubProgressReader returns fixed progress values so the test can tell the two
// sources apart.
type stubProgressReader map[string]int

func (s stubProgressReader) Progress(context.Context, string) (map[string]int, error) { return s, nil }

// failingProgressReader is an unavailable Signals read model.
type failingProgressReader struct{}

func (failingProgressReader) Progress(context.Context, string) (map[string]int, error) {
	return nil, errors.New("signals read model unavailable")
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func solvedHistory(solved int) fakeSignalInputs {
	events := make([]domain.Event, 0, solved)
	for i := 0; i < solved; i++ {
		events = append(events, domain.Event{
			ProblemKey: fmt.Sprintf("p-%03d", i), Verdict: "AC",
			At: achievementNow.Add(-time.Duration(solved-i) * time.Hour),
		})
	}
	return fakeSignalInputs{eligible: true, events: events,
		totals: []domain.PlatformTotal{{Platform: "CODEFORCES", Solved: int64(solved),
			TotalAC: int64(solved), TotalSubmit: int64(solved), ACSubmit: int64(solved)}}}
}

func newAchievementHandlerForTest(t *testing.T, unlocked map[string]int, progress AchievementProgressReader) *AchievementHandler {
	t.Helper()
	store := &fakeUnlockStore{rows: make(map[string]achievement.Unlock, len(unlocked))}
	for key, value := range unlocked {
		store.rows[key] = achievement.Unlock{Key: key, Progress: value,
			RuleVersion: achievement.RuleVersion, Source: "ALGO",
			UnlockedAt: achievementNow, ComputedAt: achievementNow}
	}
	service := achievement.NewService(store, func() time.Time { return achievementNow })
	return NewAchievementHandler(service, progress, func(context.Context) (app.Principal, error) {
		return app.Principal{UserID: achievementUser, Role: "STUDENT"}, nil
	}, discardLogger())
}

func achievementItems(t *testing.T, handler *AchievementHandler) map[string]privateapi.AchievementItem {
	t.Helper()
	response, err := handler.GetAchievements(context.Background(), privateapi.GetAchievementsRequestObject{})
	if err != nil {
		t.Fatalf("GetAchievements: %v", err)
	}
	ok, isOK := response.(privateapi.GetAchievements200JSONResponse)
	if !isOK {
		t.Fatalf("response = %T, want GetAchievements200JSONResponse", response)
	}
	items := make(map[string]privateapi.AchievementItem, len(ok.Items))
	for _, item := range ok.Items {
		items[item.Key] = item
	}
	if len(items) != 48 {
		t.Fatalf("items = %d, want 48（《成就规则目录》）", len(items))
	}
	return items
}

// TestGetAchievementsComputesLockedProgress 是 P0 的行为断言：做过 37 题、
// 未达 100 的用户，卡片进度必须是 37 而不是 0。
func TestGetAchievementsComputesLockedProgress(t *testing.T) {
	progress := app.NewAchievementProgressService(solvedHistory(37), clock.NewFixed(achievementNow))
	items := achievementItems(t, newAchievementHandlerForTest(t, nil, progress))

	hundred := items["hundred-ac"]
	if hundred.Unlocked {
		t.Fatalf("hundred-ac unlocked = true, want false（37 < 100）")
	}
	if hundred.Progress != 37 {
		t.Fatalf("hundred-ac progress = %d, want 37（已做 37 题、未达阈值）", hundred.Progress)
	}
	if hundred.Target == nil || *hundred.Target != 100 {
		t.Fatalf("hundred-ac target = %v, want 100", hundred.Target)
	}
	if got := items["oj-wanderer"].Progress; got != 1 {
		t.Errorf("oj-wanderer progress = %d, want 1（只有 1 个平台）", got)
	}
}

// TestGetAchievementsKeepsStoredUnlockedProgress 断言已解锁项仍用库里的值：
// 现算值更小（3 < 10）或更大（12 > 3）都不得覆盖库值；未解锁项才用现算值。
func TestGetAchievementsKeepsStoredUnlockedProgress(t *testing.T) {
	stub := stubProgressReader{"ten-ac": 3, "hundred-ac": 7, "oj-wanderer": 12}
	items := achievementItems(t, newAchievementHandlerForTest(t,
		map[string]int{"ten-ac": 10, "oj-wanderer": 3}, stub))

	ten := items["ten-ac"]
	if ten.Progress != 10 {
		t.Fatalf("ten-ac progress = %d, want 10（库里只增，现算 3 不得覆盖）", ten.Progress)
	}
	if !ten.Unlocked || ten.Source == nil || *ten.Source != privateapi.AchievementItemSource("ALGO") {
		t.Fatalf("ten-ac unlocked/source = %v/%v, want true/ALGO", ten.Unlocked, ten.Source)
	}
	// 现算比库值大也不得上浮：库值 3，现算 12，接口必须给 3。
	if got := items["oj-wanderer"].Progress; got != 3 {
		t.Fatalf("oj-wanderer progress = %d, want 3（已解锁项只认库值；现算 12 不得上浮）", got)
	}
	if got := items["hundred-ac"].Progress; got != 7 {
		t.Errorf("hundred-ac progress = %d, want 7（未解锁项用现算值）", got)
	}
}

// TestGetAchievementsKeepsLockedHiddenConditionSecret 断言 hidden + locked 仍然
// 不泄漏：现算进度再大也返回 0，target 为 null；已解锁的隐藏项照常给值。
func TestGetAchievementsKeepsLockedHiddenConditionSecret(t *testing.T) {
	stub := stubProgressReader{"amnesia": 5, "zero-legend": 1, "night-limited-skin": 9}
	handler := newAchievementHandlerForTest(t, map[string]int{"night-limited-skin": 1}, stub)
	items := achievementItems(t, handler)

	for _, key := range []string{"amnesia", "zero-legend"} {
		item := items[key]
		if !item.Hidden || item.Unlocked {
			t.Fatalf("%s hidden/unlocked = %v/%v, want true/false", key, item.Hidden, item.Unlocked)
		}
		if item.Progress != 0 {
			t.Errorf("%s progress = %d, want 0（hidden + locked 不泄漏进度）", key, item.Progress)
		}
		if item.Target != nil {
			t.Errorf("%s target = %d, want null（hidden + locked 不泄漏条件）", key, *item.Target)
		}
	}
	unlocked := items["night-limited-skin"]
	if !unlocked.Unlocked || unlocked.Progress != 1 {
		t.Fatalf("night-limited-skin unlocked/progress = %v/%d, want true/1", unlocked.Unlocked, unlocked.Progress)
	}
}

// TestGetAchievementsHidesLockedSiteWideProgress 断言全站分布类（CategorySite）未解锁时
// 不给假进度：分母需要全站分布样本，读路径没有，所以 target 为 null、progress 为 0；
// 解锁后照常给真实值；非全站类的未解锁项不受影响。
func TestGetAchievementsHidesLockedSiteWideProgress(t *testing.T) {
	stub := stubProgressReader{
		"volume-king-trainee": 55, "off-peak-master": 40, "hundred-ac": 37,
	}
	items := achievementItems(t, newAchievementHandlerForTest(t, map[string]int{"off-peak-master": 95}, stub))

	locked := items["volume-king-trainee"]
	if locked.Unlocked {
		t.Fatalf("volume-king-trainee unlocked = true, want false")
	}
	if locked.Target != nil {
		t.Fatalf("volume-king-trainee target = %d, want null（全站类未解锁不给假分母）", *locked.Target)
	}
	if locked.Progress != 0 {
		t.Errorf("volume-king-trainee progress = %d, want 0", locked.Progress)
	}

	unlocked := items["off-peak-master"]
	if !unlocked.Unlocked || unlocked.Progress != 95 {
		t.Fatalf("off-peak-master unlocked/progress = %v/%d, want true/95（已解锁照常给真实值）",
			unlocked.Unlocked, unlocked.Progress)
	}
	if unlocked.Target == nil || *unlocked.Target != 95 {
		t.Errorf("off-peak-master target = %v, want 95", unlocked.Target)
	}

	other := items["hundred-ac"]
	if other.Progress != 37 {
		t.Errorf("hundred-ac progress = %d, want 37（非全站类未解锁仍给现算进度）", other.Progress)
	}
	if other.Target == nil || *other.Target != 100 {
		t.Errorf("hundred-ac target = %v, want 100", other.Target)
	}
}

// TestGetAchievementsSurvivesProgressFailure 断言读时进度查询失败时页面仍 200：
// 已解锁项照常返回库值，未解锁项退化为 0，不因为一条辅助查询让整页 500。
func TestGetAchievementsSurvivesProgressFailure(t *testing.T) {
	items := achievementItems(t, newAchievementHandlerForTest(t, map[string]int{"ten-ac": 5}, failingProgressReader{}))

	ten := items["ten-ac"]
	if !ten.Unlocked || ten.Progress != 5 {
		t.Fatalf("ten-ac unlocked/progress = %v/%d, want true/5（降级后仍用库值）", ten.Unlocked, ten.Progress)
	}
	if got := items["hundred-ac"]; got.Progress != 0 || got.Target == nil || *got.Target != 100 {
		t.Fatalf("hundred-ac progress/target = %d/%v, want 0/100（未解锁项退化到 0）", got.Progress, got.Target)
	}
	if got := items["volume-king-trainee"]; got.Target != nil {
		t.Errorf("volume-king-trainee target = %d, want null（全站类未解锁不给假分母）", *got.Target)
	}
}
