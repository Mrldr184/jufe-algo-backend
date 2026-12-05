package task

// task/contest_calendar.go 是 C3 平台赛历的定时抓取任务（10 §2.5）：
//   - CF + AtCoder 每小时（20 分），力扣每 6 小时（25 分）；与现有第 1 分的抓取 cron 错开；
//   - 启动后 30s 跑一次首轮（避免部署后第一小时页面为空），由 CronTask 触发且可被 stopCh 取消；
//   - 单轮 45s 预算 + 单平台 20s 预算；逐平台串行抓取→upsert，单平台失败只记日志不影响其它平台；
//   - 只 upsert 不 delete：任何平台失败/断网都保留旧数据（历史赛程行保留）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"jufe-algo/app/core_data/internal/spider/calendar"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/robfig/cron/v3"
)

const (
	// contestCalendarRunTimeout 是单轮抓取总预算（cron 每轮最多拖 45s）。
	contestCalendarRunTimeout = 45 * time.Second
	// contestCalendarPlatformTimeout 是单平台预算：某平台慢/挂住时不能吃掉整轮预算。
	contestCalendarPlatformTimeout = 20 * time.Second
	// ContestCalendarFirstRoundDelay 是启动后首轮同步的延后时长（模块 StartWorkers 触发）。
	ContestCalendarFirstRoundDelay = 30 * time.Second
)

// ContestCalendarSink 是任务对存储层的最小依赖（生产实现 dal.ContestCalendarDal，单测可 fake）。
type ContestCalendarSink interface {
	UpsertEvents(ctx context.Context, events []model.ContestEvent, now time.Time) (int, error)
}

// ContestCalendarCronEntry 是一条 cron 调度项（spec + 本轮要跑的平台集合）。
type ContestCalendarCronEntry struct {
	Spec      string
	Platforms []string
}

// contestCalendarCronEntries 是赛历的固定调度（CF/AtCoder 每小时、力扣每 6 小时）。
var contestCalendarCronEntries = []ContestCalendarCronEntry{
	{Spec: "20 * * * *", Platforms: []string{spider.CodeForces, spider.AtCoder}},
	{Spec: "25 */6 * * *", Platforms: []string{spider.LeetCode}},
}

// ContestCalendarTask 是平台赛历抓取任务。
type ContestCalendarTask struct {
	sink     ContestCalendarSink
	fetchers func() []calendar.Fetcher
	now      func() time.Time
	// registered 防止 CronTask 重复注册（重复注册会产生双倍请求）。
	registered bool
}

// NewContestCalendarTask 构造赛历任务（抓取器取自 calendar 注册表）。
func NewContestCalendarTask(sink ContestCalendarSink) *ContestCalendarTask {
	return &ContestCalendarTask{sink: sink, fetchers: calendar.Fetchers, now: time.Now}
}

// CronEntries 返回本任务的 cron 调度清单（单测断言无重复/平台集合正确）。
func (t *ContestCalendarTask) CronEntries() []ContestCalendarCronEntry {
	entries := make([]ContestCalendarCronEntry, 0, len(contestCalendarCronEntries))
	for _, entry := range contestCalendarCronEntries {
		entries = append(entries, ContestCalendarCronEntry{Spec: entry.Spec, Platforms: append([]string(nil), entry.Platforms...)})
	}
	return entries
}

// Register 把赛历 cron 注册到 CronTask 的 cron 实例；重复注册返回错误且不重复添加。
func (t *ContestCalendarTask) Register(c *cron.Cron) error {
	if t == nil || c == nil {
		return errors.New("contest calendar task: cron 未初始化")
	}
	if t.registered {
		return errors.New("contest calendar task: cron 重复注册")
	}
	for _, entry := range contestCalendarCronEntries {
		platforms := append([]string(nil), entry.Platforms...)
		if _, err := c.AddFunc(entry.Spec, func() {
			t.RunPlatforms(context.Background(), platforms)
		}); err != nil {
			return fmt.Errorf("contest calendar task: 注册 cron %q 失败: %w", entry.Spec, err)
		}
	}
	t.registered = true
	return nil
}

// RunOnce 执行一整轮三平台抓取（首轮同步/单测入口）：单轮 45s 预算。
func (t *ContestCalendarTask) RunOnce(ctx context.Context) {
	if t == nil || t.sink == nil {
		return
	}
	roundCtx, cancel := context.WithTimeout(ctx, contestCalendarRunTimeout)
	defer cancel()
	t.runFetchers(roundCtx, t.fetchers())
}

// RunPlatforms 只跑指定平台（cron 分平台调度入口）；平台名大小写不敏感，未知平台忽略。
func (t *ContestCalendarTask) RunPlatforms(ctx context.Context, platforms []string) {
	if t == nil || t.sink == nil {
		return
	}
	wanted := make(map[string]struct{}, len(platforms))
	for _, platform := range platforms {
		wanted[strings.ToLower(strings.TrimSpace(platform))] = struct{}{}
	}
	fetchers := make([]calendar.Fetcher, 0, len(platforms))
	for _, fetcher := range t.fetchers() {
		if _, ok := wanted[strings.ToLower(fetcher.Platform())]; ok {
			fetchers = append(fetchers, fetcher)
		}
	}
	roundCtx, cancel := context.WithTimeout(ctx, contestCalendarRunTimeout)
	defer cancel()
	t.runFetchers(roundCtx, fetchers)
}

// runFetchers 逐平台串行抓取/入库：单平台超时/失败只记日志，绝不中断其它平台。
func (t *ContestCalendarTask) runFetchers(ctx context.Context, fetchers []calendar.Fetcher) {
	now := t.now()
	for _, fetcher := range fetchers {
		platform := fetcher.Platform()
		startedAt := time.Now()
		events, fetchErr := t.fetchOne(ctx, fetcher, now)
		if fetchErr != nil {
			log.Errorf("contest_calendar: platform=%s fetched=0 kept=0 upserted=0 err=%v cost=%s",
				platform, fetchErr, time.Since(startedAt).Round(time.Millisecond))
			continue
		}
		rows := calendarEventsToModels(events)
		upserted, upsertErr := t.sink.UpsertEvents(ctx, rows, now)
		if upsertErr != nil {
			log.Errorf("contest_calendar: platform=%s fetched=%d kept=%d upserted=0 err=%v cost=%s",
				platform, len(events), len(rows), upsertErr, time.Since(startedAt).Round(time.Millisecond))
			continue
		}
		log.Infof("contest_calendar: platform=%s fetched=%d kept=%d upserted=%d err=nil cost=%s",
			platform, len(events), len(rows), upserted, time.Since(startedAt).Round(time.Millisecond))
	}
}

// fetchOne 在单平台预算内调用 Fetch，并 recover 平台实现里的 panic（坏 HTML/越界解析）。
func (t *ContestCalendarTask) fetchOne(ctx context.Context, fetcher calendar.Fetcher, now time.Time) (events []calendar.Event, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			events = nil
			err = fmt.Errorf("抓取 panic: %v", recovered)
		}
	}()
	platformCtx, cancel := context.WithTimeout(ctx, contestCalendarPlatformTimeout)
	defer cancel()
	return fetcher.Fetch(platformCtx, now)
}

// calendarEventsToModels 把抓取器事件转为落库行：
//   - end_at = start_at + duration（表列要求显式写入，不用生成列）；
//   - 非法/空字段行丢弃（平台内 ID 必填、开始时间不能为零值）；
//   - raw 统一转成合法 JSONB（空 raw 写 {}，绝不写裸字符串）。
func calendarEventsToModels(events []calendar.Event) []model.ContestEvent {
	rows := make([]model.ContestEvent, 0, len(events))
	for _, event := range events {
		platformID := strings.TrimSpace(event.PlatformContestID)
		if strings.TrimSpace(event.Platform) == "" || platformID == "" || event.StartAt.IsZero() {
			continue
		}
		duration := event.DurationSeconds
		if duration < 0 {
			duration = 0
		}
		startAt := event.StartAt.UTC()
		endAt := startAt.Add(time.Duration(duration) * time.Second)
		kind := strings.TrimSpace(event.Kind)
		if kind == "" {
			kind = "other"
		}
		raw := event.Raw
		if len(raw) == 0 || !json.Valid(raw) {
			raw = json.RawMessage(`{}`)
		}
		rows = append(rows, model.ContestEvent{
			Platform:          strings.TrimSpace(event.Platform),
			PlatformContestID: platformID,
			Title:             strings.TrimSpace(event.Title),
			URL:               strings.TrimSpace(event.URL),
			StartAt:           startAt,
			DurationSeconds:   duration,
			EndAt:             endAt,
			RuleType:          strings.TrimSpace(event.RuleType),
			Kind:              kind,
			Source:            strings.TrimSpace(event.Source),
			Raw:               raw,
		})
	}
	return rows
}
