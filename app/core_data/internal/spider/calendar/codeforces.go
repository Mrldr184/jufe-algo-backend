package calendar

// Codeforces 赛历抓取：官方 API contest.list（source=api）。
//
// 字段映射（15 §4.4 rule_type/kind 语义）：
//   - platform_contest_id = Contest.id；
//   - title/url = name / https://codeforces.com/contest/<id>；
//   - start_at = startTimeSeconds，duration_seconds = durationSeconds，end_at = start+duration（写入方计算）；
//   - rule_type = Contest.type（CF / ICPC / IOI）；
//   - kind = "other"：contest.list 的响应对象当前没有 kind 字段（2026-12-05 实测 2173 条无 "kind"），
//     不臆造值，统一落 other。
//
// 过滤窗口（10 §2.4）：保留 BEFORE/CODING 全部 + FINISHED 且 startTimeSeconds >= now-180d；其余丢弃。
// 官方限流 1 req/2s；本任务每平台每小时只发 1 个请求，无需额外等待。

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/spider"
)

const (
	codeforcesContestListURL = "https://codeforces.com/api/contest.list?gym=false"
	// codeforcesFinishedWindow 是 FINISHED 场次的保留窗口（按 startTimeSeconds 过滤，不是 end/duration）。
	codeforcesFinishedWindow = 180 * 24 * time.Hour
)

// CodeforcesFetcher 是 Codeforces 官方 API 赛历抓取器。
type CodeforcesFetcher struct {
	client *httpClientLike
	url    string
}

// codeforcesContest 对齐 https://codeforces.com/apiHelp/objects 的 Contest 对象（只取用到的字段）。
type codeforcesContest struct {
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	Phase               string `json:"phase"`
	DurationSeconds     int64  `json:"durationSeconds"`
	StartTimeSeconds    int64  `json:"startTimeSeconds"`
	RelativeTimeSeconds int64  `json:"relativeTimeSeconds"`
}

type codeforcesContestListResponse struct {
	Status  string              `json:"status"`
	Comment string              `json:"comment"`
	Result  []codeforcesContest `json:"result"`
}

// NewCodeforcesFetcher 构造默认实例（官方地址 + 30s 浏览器 UA 客户端）。
func NewCodeforcesFetcher() *CodeforcesFetcher {
	return &CodeforcesFetcher{client: newBrowserHTTPClient(), url: codeforcesContestListURL}
}

// Platform 实现 Fetcher。
func (f *CodeforcesFetcher) Platform() string { return spider.CodeForces }

// Interval 实现 Fetcher：CF 赛程每小时同步一次足够。
func (f *CodeforcesFetcher) Interval() time.Duration { return time.Hour }

// Fetch 拉取 contest.list 并解析（单次请求，失败不重试）。
func (f *CodeforcesFetcher) Fetch(ctx context.Context, now time.Time) ([]Event, error) {
	req, err := newBrowserRequest(ctx, "GET", f.url, nil)
	if err != nil {
		return nil, err
	}
	body, err := fetchResponse(f.client, req)
	if err != nil {
		return nil, err
	}
	return ParseCodeforcesContests(body, now)
}

// ParseCodeforcesContests 解析 contest.list 响应（纯函数，单测直接读 testdata）。
func ParseCodeforcesContests(body []byte, now time.Time) ([]Event, error) {
	var response codeforcesContestListResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("Codeforces 赛历 JSON 解析失败: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(response.Status), "OK") {
		comment := strings.TrimSpace(response.Comment)
		if comment == "" {
			comment = "unknown error"
		}
		return nil, fmt.Errorf("Codeforces contest.list 返回失败: %s", comment)
	}

	finishedThreshold := now.Add(-codeforcesFinishedWindow).Unix()
	events := make([]Event, 0, len(response.Result))
	seen := make(map[string]struct{}, len(response.Result))
	for _, contest := range response.Result {
		phase := strings.ToUpper(strings.TrimSpace(contest.Phase))
		switch phase {
		case "BEFORE", "CODING":
			// 保留全部未来/进行中场次。
		case "FINISHED":
			if contest.StartTimeSeconds < finishedThreshold {
				continue
			}
		default:
			// PENDING_SYSTEM_TEST / SYSTEM_TEST 等过渡态丢弃（等待下一轮进入 FINISHED）。
			continue
		}
		if contest.ID <= 0 || contest.StartTimeSeconds <= 0 {
			continue
		}
		contestID := strconv.FormatInt(contest.ID, 10)
		if _, exists := seen[contestID]; exists {
			continue
		}
		seen[contestID] = struct{}{}
		duration := int(contest.DurationSeconds)
		if duration < 0 {
			duration = 0
		}
		raw, err := json.Marshal(contest)
		if err != nil {
			continue
		}
		events = append(events, Event{
			Platform:          spider.CodeForces,
			PlatformContestID: contestID,
			Title:             strings.TrimSpace(contest.Name),
			URL:               "https://codeforces.com/contest/" + contestID,
			StartAt:           time.Unix(contest.StartTimeSeconds, 0).UTC(),
			DurationSeconds:   duration,
			RuleType:          strings.TrimSpace(contest.Type),
			Kind:              "other",
			Source:            "api",
			Raw:               raw,
		})
	}
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].StartAt.Equal(events[j].StartAt) {
			return events[i].StartAt.Before(events[j].StartAt)
		}
		return events[i].PlatformContestID < events[j].PlatformContestID
	})
	return events, nil
}

func init() { Register(NewCodeforcesFetcher()) }
