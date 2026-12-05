package task

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider/calendar"

	"github.com/robfig/cron/v3"
)

// fakeCalendarSink 记录赛历 upsert 调用。
type fakeCalendarSink struct {
	rows      []model.ContestEvent
	nows      []time.Time
	calls     int32
	upsertErr error
}

func newFakeCalendarSink() *fakeCalendarSink {
	return &fakeCalendarSink{}
}

func (f *fakeCalendarSink) UpsertEvents(_ context.Context, events []model.ContestEvent, now time.Time) (int, error) {
	f.calls++
	f.rows = append(f.rows, events...)
	f.nows = append(f.nows, now)
	return len(events), f.upsertErr
}

// fakeCalendarFetcher 是可变行为的赛历抓取器。
type fakeCalendarFetcher struct {
	platform string
	events   []calendar.Event
	err      error
	calls    int32
	checkCtx func(ctx context.Context) error
}

func (f *fakeCalendarFetcher) Platform() string        { return f.platform }
func (f *fakeCalendarFetcher) Interval() time.Duration { return time.Hour }
func (f *fakeCalendarFetcher) Fetch(ctx context.Context, _ time.Time) ([]calendar.Event, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.checkCtx != nil {
		if err := f.checkCtx(ctx); err != nil {
			return nil, err
		}
	}
	return f.events, f.err
}

// TestContestCalendarCronEntries cron 清单：CF+AtCoder 每小时、力扣每 6 小时，spec 不重复。
func TestContestCalendarCronEntries(t *testing.T) {
	task := NewContestCalendarTask(newFakeCalendarSink())
	entries := task.CronEntries()
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	seenSpecs := make(map[string]struct{})
	want := map[string]string{
		"20 * * * *":   "CodeForces,AtCoder",
		"25 */6 * * *": "LeetCode",
	}
	for _, entry := range entries {
		if _, dup := seenSpecs[entry.Spec]; dup {
			t.Fatalf("cron spec 重复: %s", entry.Spec)
		}
		seenSpecs[entry.Spec] = struct{}{}
		got := ""
		for i, platform := range entry.Platforms {
			if i > 0 {
				got += ","
			}
			got += platform
		}
		if want[entry.Spec] != got {
			t.Fatalf("spec %q platforms = %q, want %q", entry.Spec, got, want[entry.Spec])
		}
	}
}

// TestContestCalendarRegisterRejectsDuplicate 注册不重复：同一实例第二次 Register 返回错误且 cron 条目数不变。
func TestContestCalendarRegisterRejectsDuplicate(t *testing.T) {
	task := NewContestCalendarTask(newFakeCalendarSink())
	c := cron.New()
	if err := task.Register(c); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if got := len(c.Entries()); got != 2 {
		t.Fatalf("cron entries = %d, want 2", got)
	}
	if err := task.Register(c); err == nil {
		t.Fatal("重复 Register 应返回错误")
	}
	if got := len(c.Entries()); got != 2 {
		t.Fatalf("重复注册后 cron entries = %d, want 2（不得重复添加）", got)
	}
	if err := (*ContestCalendarTask)(nil).Register(c); err == nil {
		t.Fatal("nil task Register 应返回错误")
	}
}

// TestCalendarEventsToModels 事件转行：end=start+duration、kind 默认 other、raw 非空且为合法 JSON、非法行丢弃。
func TestCalendarEventsToModels(t *testing.T) {
	start := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	rows := calendarEventsToModels([]calendar.Event{
		{Platform: "CodeForces", PlatformContestID: " 2294 ", Title: "Round", URL: "u", StartAt: start, DurationSeconds: 7200, RuleType: "CF", Source: "api", Raw: json.RawMessage(`{"id":2294}`)},
		{Platform: "AtCoder", PlatformContestID: "abc488", StartAt: start, DurationSeconds: -5, Raw: json.RawMessage("not-json")},
		{Platform: "", PlatformContestID: "x", StartAt: start},
		{Platform: "CodeForces", PlatformContestID: "x", StartAt: time.Time{}},
	})
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2（非法行丢弃）: %+v", len(rows), rows)
	}
	first := rows[0]
	if first.PlatformContestID != "2294" || first.EndAt.Sub(first.StartAt) != 2*time.Hour || first.Kind != "other" {
		t.Fatalf("first row = %+v", first)
	}
	if !json.Valid(first.Raw) {
		t.Fatalf("raw = %s, want 合法 JSON", first.Raw)
	}
	second := rows[1]
	if second.DurationSeconds != 0 || !second.EndAt.Equal(second.StartAt) {
		t.Fatalf("负时长应收敛为 0: %+v", second)
	}
	if string(second.Raw) != "{}" {
		t.Fatalf("非法 raw 应归一为 {}，got %s", second.Raw)
	}
}

// TestContestCalendarRunOnceIsolatesFailures 单平台失败只记日志：其它平台照常 upsert，RunOnce 不 panic。
func TestContestCalendarRunOnceIsolatesFailures(t *testing.T) {
	sink := &fakeCalendarSink{}
	good := &fakeCalendarFetcher{platform: "CodeForces", events: []calendar.Event{{
		Platform: "CodeForces", PlatformContestID: "1", StartAt: time.Unix(1796475600, 0).UTC(), DurationSeconds: 3600, Raw: json.RawMessage(`{}`),
	}}}
	bad := &fakeCalendarFetcher{platform: "AtCoder", err: errors.New("network down")}
	task := &ContestCalendarTask{sink: sink, fetchers: func() []calendar.Fetcher { return []calendar.Fetcher{good, bad} }, now: func() time.Time { return fixtureTaskNow() }}
	task.RunOnce(context.Background())

	if atomic.LoadInt32(&good.calls) != 1 || atomic.LoadInt32(&bad.calls) != 1 {
		t.Fatalf("fetch calls = %d/%d, want 1/1", good.calls, bad.calls)
	}
	if len(sink.rows) != 1 {
		t.Fatalf("upsert rows = %d, want 1（失败平台不影响成功平台）", len(sink.rows))
	}
	if sink.rows[0].Platform != "CodeForces" {
		t.Fatalf("upserted platform = %s", sink.rows[0].Platform)
	}
}

func fixtureTaskNow() time.Time { return time.Unix(1796472000, 0).UTC() }

// TestContestCalendarRunPlatformsFilters cron 分平台调度只跑指定平台。
func TestContestCalendarRunPlatformsFilters(t *testing.T) {
	sink := &fakeCalendarSink{}
	cf := &fakeCalendarFetcher{platform: "CodeForces"}
	at := &fakeCalendarFetcher{platform: "AtCoder"}
	lc := &fakeCalendarFetcher{platform: "LeetCode"}
	task := &ContestCalendarTask{sink: sink, fetchers: func() []calendar.Fetcher { return []calendar.Fetcher{cf, at, lc} }, now: fixtureTaskNow}
	task.RunPlatforms(context.Background(), []string{"atcoder"})

	if atomic.LoadInt32(&cf.calls) != 0 || atomic.LoadInt32(&at.calls) != 1 || atomic.LoadInt32(&lc.calls) != 0 {
		t.Fatalf("calls cf/at/lc = %d/%d/%d, want 0/1/0", cf.calls, at.calls, lc.calls)
	}
}

// TestContestCalendarFetchDeadline 单平台预算：Fetch 上下文必须带 deadline（≤20s），防止单平台拖死整轮。
func TestContestCalendarFetchDeadline(t *testing.T) {
	sink := &fakeCalendarSink{}
	fetcher := &fakeCalendarFetcher{platform: "CodeForces", checkCtx: func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok {
			return errors.New("missing deadline")
		}
		if remaining := time.Until(deadline); remaining <= 0 || remaining > contestCalendarPlatformTimeout {
			return errors.New("deadline out of per-platform budget")
		}
		return nil
	}}
	task := &ContestCalendarTask{sink: sink, fetchers: func() []calendar.Fetcher { return []calendar.Fetcher{fetcher} }, now: fixtureTaskNow}
	task.RunOnce(context.Background())
	if atomic.LoadInt32(&sink.calls) == 0 {
		t.Fatal("带 deadline 的 fetch 成功路径应触发 upsert")
	}
}

// TestCronTaskContestCalendarFirstRound 首轮延后执行；Stop 可取消尚未触发的首轮。
func TestCronTaskContestCalendarFirstRound(t *testing.T) {
	// 执行路径：10ms 延后后跑 RunOnce。
	sink := &fakeCalendarSink{}
	fetcher := &fakeCalendarFetcher{platform: "CodeForces", events: []calendar.Event{{
		Platform: "CodeForces", PlatformContestID: "1", StartAt: fixtureTaskNow(), Raw: json.RawMessage(`{}`),
	}}}
	calendarTask := &ContestCalendarTask{sink: sink, fetchers: func() []calendar.Fetcher { return []calendar.Fetcher{fetcher} }, now: fixtureTaskNow}
	cronTask := &CronTask{calendar: calendarTask, stopCh: make(chan struct{}), calendarFirstRoundDelay: 10 * time.Millisecond}
	go cronTask.startContestCalendarFirstRound()
	waitFor(t, time.Second, func() bool { return atomic.LoadInt32(&sink.calls) > 0 })

	// 取消路径：延后 100ms，但 Stop 立即关闭 stopCh → 不执行。
	cancelledSink := &fakeCalendarSink{}
	cancelledFetcher := &fakeCalendarFetcher{platform: "AtCoder"}
	cancelledTask := &ContestCalendarTask{sink: cancelledSink, fetchers: func() []calendar.Fetcher { return []calendar.Fetcher{cancelledFetcher} }, now: fixtureTaskNow}
	cancelledCron := &CronTask{calendar: cancelledTask, stopCh: make(chan struct{}), calendarFirstRoundDelay: 100 * time.Millisecond}
	go cancelledCron.startContestCalendarFirstRound()
	close(cancelledCron.stopCh)
	time.Sleep(200 * time.Millisecond)
	if atomic.LoadInt32(&cancelledFetcher.calls) != 0 || atomic.LoadInt32(&cancelledSink.calls) != 0 {
		t.Fatal("Stop 后未触发的首轮同步不应执行")
	}
}

func waitFor(t *testing.T, timeout time.Duration, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}
