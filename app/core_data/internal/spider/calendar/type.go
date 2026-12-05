package calendar

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

// Event 是一条平台赛历事件（抓取器的输出，尚未落库）。
//
// 语义见 docs/调研-2026-12-05/10-后端改造spec.md §2.4：
//   - EndAt 不在这里：写入方用 StartAt + DurationSeconds 显式计算（表列同上）；
//   - RuleType/Kind 是平台自己的赛制/种类标注（15 §4.4 的 rule_type/kind 语义），
//     具体映射见各平台实现文件顶部注释；
//   - Raw 是平台原始单条数据（合法 JSON，落库到 JSONB）。
type Event struct {
	Platform          string
	PlatformContestID string
	Title             string
	URL               string
	StartAt           time.Time
	DurationSeconds   int
	RuleType          string
	Kind              string
	Source            string // api / html / graphql
	Raw               json.RawMessage
}

// Fetcher 是平台赛历抓取器：每个平台每轮只发 1 个请求，不并发、不原地重试。
type Fetcher interface {
	// Platform 返回标准平台名（与 spider 包常量一致）。
	Platform() string
	// Interval 返回建议最小抓取间隔（cron 调度使用）。
	Interval() time.Duration
	// Fetch 抓取并解析该平台当前可见的赛历；失败返回 error，由调用方记日志并保留旧数据。
	Fetch(ctx context.Context, now time.Time) ([]Event, error)
}

var (
	registryMu sync.Mutex
	registry   []Fetcher
)

// Register 注册赛历抓取器（各平台实现文件的 init() 调用）。
// 平台名去重：重复注册同名平台只记日志，不覆盖已注册实例。
func Register(f Fetcher) {
	if f == nil {
		return
	}
	platform := strings.TrimSpace(f.Platform())
	if platform == "" {
		log.Error("赛历Fetcher平台名为空，已忽略")
		return
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, existing := range registry {
		if strings.EqualFold(existing.Platform(), platform) {
			log.Error("赛历Fetcher重复注册：", platform)
			return
		}
	}
	registry = append(registry, f)
}

// Fetchers 返回按注册顺序排列的抓取器快照（模块装配/单测用）。
func Fetchers() []Fetcher {
	registryMu.Lock()
	defer registryMu.Unlock()
	return append([]Fetcher(nil), registry...)
}
