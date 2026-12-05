package calendar

// AtCoder 赛历抓取：官方 /contests/ 列表页 HTML（source=html，仓库已有 goquery 依赖，无新增依赖）。
//
// 页面结构（2026-12-05 实测原始 HTML）：
//   - 每个分区是 div#contest-table-{action,permanent,upcoming,daily,recent}，内部一张 table；
//   - 行 = table tbody tr：td[0] 开始时间（time.fixtime-full，如 2026-12-12 21:00:00+0900）、
//     td[1] 比赛链接（a href=/contests/<id>）、td[2] Duration（如 01:40，可能 240:00 这类 >23h）、
//     td[3] Rated Range。
//
// 抓取范围（10 §2.4 + Lead 裁决）：Upcoming 全留 + Ongoing（action）全留 + Recent 最近 90 天；
// **跳过 Permanent / Daily 两张长期/日常表**。
// 同一场比赛可能同时出现在 action 与 upcoming，解析时按 platform_contest_id 去重（upsert 也幂等）。
//
// 字段映射（15 §4.4 rule_type/kind 语义）：
//   - platform_contest_id = href 里的 contest id；
//   - title = 链接文本；url = https://atcoder.jp + href；
//   - start_at = time 文本按 "2006-01-02 15:04:05-0700" 解析后转 UTC；duration_seconds = Duration 转秒；
//   - rule_type = contest id 前缀（ABC/ARC/AGC/AHC…，未知归 OTHER）；
//   - kind = "other"（页面没有稳定的赛种字段）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/spider"

	"github.com/PuerkitoBio/goquery"
)

const (
	atCoderContestsURL  = "https://atcoder.jp/contests/"
	atCoderStartLayout  = "2006-01-02 15:04:05-0700"
	atCoderRecentWindow = 90 * 24 * time.Hour
)

// atCoderCalendarSections 是要解析的分区（按顺序，重复比赛先到先得）。
var atCoderCalendarSections = []struct {
	selector    string
	recentLimit bool
}{
	{selector: "#contest-table-action"},
	{selector: "#contest-table-upcoming"},
	{selector: "#contest-table-recent", recentLimit: true},
}

// AtCoderFetcher 是 AtCoder 列表页赛历抓取器。
type AtCoderFetcher struct {
	client *httpClientLike
	url    string
}

// NewAtCoderFetcher 构造默认实例（官方地址 + 30s 浏览器 UA 客户端）。
func NewAtCoderFetcher() *AtCoderFetcher {
	return &AtCoderFetcher{client: newBrowserHTTPClient(), url: atCoderContestsURL}
}

// Platform 实现 Fetcher。
func (f *AtCoderFetcher) Platform() string { return spider.AtCoder }

// Interval 实现 Fetcher：AtCoder 赛程每小时同步一次。
func (f *AtCoderFetcher) Interval() time.Duration { return time.Hour }

// Fetch 拉取 /contests/ 并解析（单次请求，失败不重试）。
func (f *AtCoderFetcher) Fetch(ctx context.Context, now time.Time) ([]Event, error) {
	req, err := newBrowserRequest(ctx, "GET", f.url, nil)
	if err != nil {
		return nil, err
	}
	body, err := fetchResponse(f.client, req)
	if err != nil {
		return nil, err
	}
	return ParseAtCoderContests(body, now)
}

// ParseAtCoderContests 解析 AtCoder 列表页 HTML（纯函数，单测读 testdata）。
func ParseAtCoderContests(body []byte, now time.Time) ([]Event, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("AtCoder 赛历 HTML 解析失败: %w", err)
	}

	recentThreshold := now.Add(-atCoderRecentWindow)
	events := make([]Event, 0)
	seen := make(map[string]struct{})
	rowsSeen := 0
	for _, section := range atCoderCalendarSections {
		doc.Find(section.selector + " table tbody tr").Each(func(_ int, row *goquery.Selection) {
			rowsSeen++
			startText := strings.TrimSpace(row.Find("time.fixtime-full").First().Text())
			if startText == "" {
				return
			}
			startAt, parseErr := time.Parse(atCoderStartLayout, startText)
			if parseErr != nil {
				return
			}
			startAt = startAt.UTC()
			if section.recentLimit && startAt.Before(recentThreshold) {
				return
			}
			link := row.Find("td").Eq(1).Find("a[href^='/contests/']").First()
			if link.Length() == 0 {
				return
			}
			href, _ := link.Attr("href")
			contestID := strings.Trim(strings.TrimPrefix(strings.TrimSpace(href), "/contests/"), "/")
			if contestID == "" {
				return
			}
			if _, exists := seen[contestID]; exists {
				return
			}
			title := strings.Join(strings.Fields(link.Text()), " ")
			if title == "" {
				return
			}
			durationText := strings.TrimSpace(row.Find("td").Eq(2).Text())
			ratedRange := strings.TrimSpace(row.Find("td").Eq(3).Text())
			raw, _ := json.Marshal(map[string]any{
				"href":        strings.TrimSpace(href),
				"start_time":  startText,
				"duration":    durationText,
				"rated_range": ratedRange,
			})
			seen[contestID] = struct{}{}
			events = append(events, Event{
				Platform:          spider.AtCoder,
				PlatformContestID: contestID,
				Title:             title,
				URL:               "https://atcoder.jp" + strings.TrimSpace(href),
				StartAt:           startAt,
				DurationSeconds:   parseAtCoderDuration(durationText),
				RuleType:          atCoderRuleType(contestID),
				Kind:              "other",
				Source:            "html",
				Raw:               raw,
			})
		})
	}
	if rowsSeen > 0 && len(events) == 0 {
		return nil, fmt.Errorf("AtCoder 赛历页面解析结果为空（rows=%d），页面结构可能变化", rowsSeen)
	}
	return events, nil
}

// parseAtCoderDuration 把 "01:40" / "240:00" 这类 HH:MM 转秒；非法返回 0（end_at=start_at 仍满足 CHECK）。
func parseAtCoderDuration(text string) int {
	parts := strings.Split(strings.TrimSpace(text), ":")
	if len(parts) != 2 {
		return 0
	}
	hours, errHours := strconv.Atoi(strings.TrimSpace(parts[0]))
	minutes, errMinutes := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errHours != nil || errMinutes != nil || hours < 0 || minutes < 0 {
		return 0
	}
	return hours*3600 + minutes*60
}

// atCoderRuleType 从 contest id 前缀推导赛制（拼写未知归 OTHER）；用于前端按赛制筛选/着色。
func atCoderRuleType(contestID string) string {
	id := strings.ToLower(strings.TrimSpace(contestID))
	end := 0
	for end < len(id) && id[end] >= 'a' && id[end] <= 'z' {
		end++
	}
	switch id[:end] {
	case "abc":
		return "ABC"
	case "arc":
		return "ARC"
	case "agc":
		return "AGC"
	case "ahc":
		return "AHC"
	default:
		return "OTHER"
	}
}

func init() { Register(NewAtCoderFetcher()) }
