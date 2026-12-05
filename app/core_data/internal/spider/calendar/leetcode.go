package calendar

// 力扣中国站赛历抓取：匿名 GraphQL contestUpcomingContests（source=graphql）。
//
// 数据源（10 §2.4，2026-12-05 实测）：POST https://leetcode.cn/graphql/，
// 返回 {"data":{"contestUpcomingContests":[{title,titleCn,startTime,duration}]}}，
// 当前只返回「即将开始」的少量场次（实测 2 条），抓到即入库；非公开契约，失败只记日志不重试。
//
// 字段映射（15 §4.4 rule_type/kind 语义）：
//   - 无官方 contest id → platform_contest_id = "lc-" + hex(sha256(titleCn+"|"+startTime))[:16]
//     （同一场多次抓取键必须相同，hash 输入稳定）；
//   - title = titleCn（中文名，缺失回退 title）；url 由 titleCn「第 N 场周赛/双周赛」推导，
//     推不出时回退 https://leetcode.cn/contest/；
//   - rule_type = Weekly / Biweekly / LeetCode；kind = "other"。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/spider"
)

const (
	leetcodeGraphQLURL      = "https://leetcode.cn/graphql/"
	leetcodeContestPageURL  = "https://leetcode.cn/contest/"
	leetcodeContestInterval = 6 * time.Hour
)

// leetcodeContestQuery 是 contestUpcomingContests 的最小查询（只取落库需要的字段）。
const leetcodeContestQuery = `query contestUpcomingContests { contestUpcomingContests { title titleCn startTime duration } }`

var (
	leetcodeWeeklyContestPattern   = regexp.MustCompile(`第\s*([0-9]+)\s*场周赛`)
	leetcodeBiweeklyContestPattern = regexp.MustCompile(`第\s*([0-9]+)\s*场双周赛`)
)

// LeetCodeFetcher 是力扣中国站赛历抓取器。
type LeetCodeFetcher struct {
	client   *httpClientLike
	endpoint string
}

// leetCodeUpcomingContest 对齐 GraphQL contestUpcomingContests 的元素。
type leetCodeUpcomingContest struct {
	Title     string `json:"title"`
	TitleCn   string `json:"titleCn"`
	StartTime int64  `json:"startTime"`
	Duration  int    `json:"duration"`
}

type leetCodeGraphQLResponse struct {
	Data *struct {
		Contests []leetCodeUpcomingContest `json:"contestUpcomingContests"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// NewLeetCodeFetcher 构造默认实例（官方 GraphQL 地址 + 30s 浏览器 UA 客户端）。
func NewLeetCodeFetcher() *LeetCodeFetcher {
	return &LeetCodeFetcher{client: newBrowserHTTPClient(), endpoint: leetcodeGraphQLURL}
}

// Platform 实现 Fetcher。
func (f *LeetCodeFetcher) Platform() string { return spider.LeetCode }

// Interval 实现 Fetcher：力扣场次少，每 6 小时同步一次。
func (f *LeetCodeFetcher) Interval() time.Duration { return leetcodeContestInterval }

// Fetch 拉取 contestUpcomingContests 并解析（单次请求，失败不重试）。
func (f *LeetCodeFetcher) Fetch(ctx context.Context, now time.Time) ([]Event, error) {
	payload, err := json.Marshal(map[string]any{
		"query":         leetcodeContestQuery,
		"variables":     map[string]any{},
		"operationName": "contestUpcomingContests",
	})
	if err != nil {
		return nil, err
	}
	req, err := newBrowserRequest(ctx, "POST", f.endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://leetcode.cn/")
	body, err := fetchResponse(f.client, req)
	if err != nil {
		return nil, err
	}
	return ParseLeetCodeContests(body, now)
}

// ParseLeetCodeContests 解析 GraphQL 响应（纯函数，单测读 testdata）。
func ParseLeetCodeContests(body []byte, now time.Time) ([]Event, error) {
	var response leetCodeGraphQLResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("力扣赛历 GraphQL 响应解析失败: %w", err)
	}
	if len(response.Errors) > 0 {
		return nil, fmt.Errorf("力扣赛历 GraphQL 返回错误: %s", strings.TrimSpace(response.Errors[0].Message))
	}
	if response.Data == nil {
		return nil, fmt.Errorf("力扣赛历 GraphQL 响应缺少 data 字段")
	}
	events := make([]Event, 0, len(response.Data.Contests))
	seen := make(map[string]struct{}, len(response.Data.Contests))
	for _, contest := range response.Data.Contests {
		titleCn := strings.TrimSpace(contest.TitleCn)
		title := titleCn
		if title == "" {
			title = strings.TrimSpace(contest.Title)
		}
		if title == "" || contest.StartTime <= 0 {
			continue
		}
		key := leetcodeContestID(titleCn, contest.StartTime)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		duration := contest.Duration
		if duration < 0 {
			duration = 0
		}
		raw, err := json.Marshal(contest)
		if err != nil {
			continue
		}
		events = append(events, Event{
			Platform:          spider.LeetCode,
			PlatformContestID: key,
			Title:             title,
			URL:               leetcodeContestURL(titleCn),
			StartAt:           time.Unix(contest.StartTime, 0).UTC(),
			DurationSeconds:   duration,
			RuleType:          leetcodeRuleType(titleCn),
			Kind:              "other",
			Source:            "graphql",
			Raw:               raw,
		})
	}
	return events, nil
}

// leetcodeContestID 生成稳定键：lc- + hex(sha256(titleCn+"|"+startTime))[:16]（10 §2.4）。
func leetcodeContestID(titleCn string, startTime int64) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(titleCn) + "|" + strconv.FormatInt(startTime, 10)))
	return "lc-" + hex.EncodeToString(sum[:])[:16]
}

// leetcodeContestURL 由中文标题推导官方比赛页（第 N 场周赛/双周赛），推不出回退比赛首页。
func leetcodeContestURL(titleCn string) string {
	if match := leetcodeBiweeklyContestPattern.FindStringSubmatch(titleCn); len(match) == 2 {
		return leetcodeContestPageURL + "biweekly-contest-" + match[1] + "/"
	}
	if match := leetcodeWeeklyContestPattern.FindStringSubmatch(titleCn); len(match) == 2 {
		return leetcodeContestPageURL + "weekly-contest-" + match[1] + "/"
	}
	return leetcodeContestPageURL
}

// leetcodeRuleType 按中文标题区分周赛/双周赛；未知归 LeetCode。
func leetcodeRuleType(titleCn string) string {
	if strings.Contains(titleCn, "双周赛") {
		return "Biweekly"
	}
	if strings.Contains(titleCn, "周赛") {
		return "Weekly"
	}
	return "LeetCode"
}

func init() { Register(NewLeetCodeFetcher()) }
