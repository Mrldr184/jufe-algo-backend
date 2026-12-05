package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fixtureNow 与 testdata 内的时间戳基准一致：2026-12-05T12:00:00Z。
var fixtureNow = time.Unix(1796472000, 0).UTC()

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取 fixture %s 失败: %v", name, err)
	}
	return body
}

// TestParseCodeforcesContests 解析 CF contest.list fixture：
// 保留 BEFORE/CODING + FINISHED 且 start>=now-180d；丢弃 FINISHED 超窗口与 PENDING_SYSTEM_TEST。
func TestParseCodeforcesContests(t *testing.T) {
	events, err := ParseCodeforcesContests(readFixture(t, "cf_contest_list.json"), fixtureNow)
	if err != nil {
		t.Fatalf("ParseCodeforcesContests() error = %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3（旧 FINISHED / PENDING_SYSTEM_TEST 应丢弃）: %+v", len(events), events)
	}
	wantIDs := []string{"2289", "2290", "2294"} // 按 start_at 升序
	for i, want := range wantIDs {
		if events[i].PlatformContestID != want {
			t.Fatalf("events[%d] id = %q, want %q", i, events[i].PlatformContestID, want)
		}
	}
	withBefore := events[2]
	if withBefore.Platform != "CodeForces" || withBefore.Source != "api" || withBefore.Kind != "other" || withBefore.RuleType != "CF" {
		t.Fatalf("BEFORE event 字段 = %+v", withBefore)
	}
	if withBefore.Title != "Codeforces Round 1139 (Div. 2)" || withBefore.URL != "https://codeforces.com/contest/2294" {
		t.Fatalf("BEFORE event title/url = %+v", withBefore)
	}
	if withBefore.StartAt.Unix() != fixtureNow.Unix()+3600 || withBefore.DurationSeconds != 7200 {
		t.Fatalf("BEFORE event time/duration = %+v", withBefore)
	}
	if !json.Valid(withBefore.Raw) || !strings.Contains(string(withBefore.Raw), "\"id\":2294") {
		t.Fatalf("raw 必须是合法 JSON 且保留原始单条: %s", withBefore.Raw)
	}
}

// TestParseCodeforcesContestsErrors status!=OK / 非法 JSON 都要返回错误（不能静默当空列表）。
func TestParseCodeforcesContestsErrors(t *testing.T) {
	for name, body := range map[string]string{
		"api failed":   `{"status":"FAILED","comment":"Call limit exceeded"}`,
		"invalid json": "{not-json",
	} {
		if _, err := ParseCodeforcesContests([]byte(body), fixtureNow); err == nil {
			t.Fatalf("%s: error = nil, want error", name)
		}
	}
}

// TestParseAtCoderContests 解析 AtCoder 列表页 fixture：
// 只取 Ongoing(action)/Upcoming/Recent(90d)，跳过 Permanent/Daily；action 与 upcoming 同一比赛去重。
func TestParseAtCoderContests(t *testing.T) {
	events, err := ParseAtCoderContests(readFixture(t, "atcoder_contests.html"), fixtureNow)
	if err != nil {
		t.Fatalf("ParseAtCoderContests() error = %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("events = %d, want 5: %+v", len(events), events)
	}
	byID := make(map[string]Event, len(events))
	for _, event := range events {
		if _, exists := byID[event.PlatformContestID]; exists {
			t.Fatalf("platform_contest_id 重复: %s", event.PlatformContestID)
		}
		byID[event.PlatformContestID] = event
	}
	for _, skipped := range []string{"joisc2026", "atcoder_weekday_0217", "ycpc2025"} {
		if _, exists := byID[skipped]; exists {
			t.Fatalf("不应包含 permanent/daily/超 90 天 recent: %s", skipped)
		}
	}
	abc488, ok := byID["abc488"]
	if !ok {
		t.Fatal("缺少 abc488（action/upcoming 去重后应保留一条）")
	}
	if abc488.Platform != "AtCoder" || abc488.Source != "html" || abc488.Kind != "other" || abc488.RuleType != "ABC" {
		t.Fatalf("abc488 字段 = %+v", abc488)
	}
	if abc488.StartAt.Unix() != fixtureNow.Unix()+7*86400 || abc488.DurationSeconds != 6000 {
		t.Fatalf("abc488 time/duration = %+v", abc488)
	}
	if abc488.URL != "https://atcoder.jp/contests/abc488" || abc488.Title != "AtCoder Beginner Contest 488" {
		t.Fatalf("abc488 title/url = %+v", abc488)
	}
	if agc, ok := byID["agc080"]; !ok || agc.RuleType != "AGC" || agc.DurationSeconds != 10800 {
		t.Fatalf("agc080 = %+v, ok=%v", agc, ok)
	}
	if !json.Valid(abc488.Raw) || !strings.Contains(string(abc488.Raw), "rated_range") {
		t.Fatalf("HTML 源 raw 必须是合法 JSON map: %s", abc488.Raw)
	}
}

// TestParseAtCoderDurationAndRuleType 锁死时长/赛制推导边界。
func TestParseAtCoderDurationAndRuleType(t *testing.T) {
	cases := map[string]int{"01:40": 6000, "03:00": 10800, "240:00": 864000, "": 0, "bad": 0}
	for text, want := range cases {
		if got := parseAtCoderDuration(text); got != want {
			t.Fatalf("parseAtCoderDuration(%q) = %d, want %d", text, got, want)
		}
	}
	rules := map[string]string{"abc488": "ABC", "arc234": "ARC", "agc080": "AGC", "ahc075": "AHC", "ycpc2026": "OTHER", "": "OTHER"}
	for id, want := range rules {
		if got := atCoderRuleType(id); got != want {
			t.Fatalf("atCoderRuleType(%q) = %q, want %q", id, got, want)
		}
	}
}

// TestParseLeetCodeContests 解析 GraphQL fixture：稳定 hash 键、中文题名、Weekly/Biweekly 与官方页 URL。
func TestParseLeetCodeContests(t *testing.T) {
	body := readFixture(t, "leetcode_upcoming.json")
	first, err := ParseLeetCodeContests(body, fixtureNow)
	if err != nil {
		t.Fatalf("ParseLeetCodeContests() error = %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("events = %d, want 2: %+v", len(first), first)
	}
	weekly := first[0]
	if weekly.Platform != "LeetCode" || weekly.Source != "graphql" || weekly.RuleType != "Weekly" || weekly.Kind != "other" {
		t.Fatalf("weekly 字段 = %+v", weekly)
	}
	if weekly.PlatformContestID != leetcodeContestID("第 531 场周赛", 1796524200) {
		t.Fatalf("键 = %q, want hash 键", weekly.PlatformContestID)
	}
	if !strings.HasPrefix(weekly.PlatformContestID, "lc-") || len(weekly.PlatformContestID) != 19 {
		t.Fatalf("键 = %q, want lc- + 16 hex", weekly.PlatformContestID)
	}
	if weekly.URL != "https://leetcode.cn/contest/weekly-contest-531/" || weekly.Title != "第 531 场周赛" {
		t.Fatalf("weekly title/url = %+v", weekly)
	}
	if first[1].RuleType != "Biweekly" || first[1].URL != "https://leetcode.cn/contest/biweekly-contest-197/" {
		t.Fatalf("biweekly = %+v", first[1])
	}
	// 同一场重复抓取时键必须完全相同。
	second, err := ParseLeetCodeContests(body, fixtureNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("second parse error = %v", err)
	}
	for i := range first {
		if first[i].PlatformContestID != second[i].PlatformContestID {
			t.Fatalf("重复抓取键漂移: %q != %q", first[i].PlatformContestID, second[i].PlatformContestID)
		}
	}
	if !json.Valid(weekly.Raw) {
		t.Fatalf("raw 必须是合法 JSON: %s", weekly.Raw)
	}
}

// TestParseLeetCodeContestsErrors GraphQL errors / 缺 data 返回错误；空列表是合法结果。
func TestParseLeetCodeContestsErrors(t *testing.T) {
	if _, err := ParseLeetCodeContests([]byte(`{"errors":[{"message":"boom"}]}`), fixtureNow); err == nil {
		t.Fatal("GraphQL errors 必须返回错误")
	}
	if _, err := ParseLeetCodeContests([]byte(`{"data":null}`), fixtureNow); err == nil {
		t.Fatal("缺少 data 必须返回错误")
	}
	empty, err := ParseLeetCodeContests([]byte(`{"data":{"contestUpcomingContests":[]}}`), fixtureNow)
	if err != nil || len(empty) != 0 {
		t.Fatalf("空列表应合法: events=%v err=%v", empty, err)
	}
}

// TestFetcherMetadataAndRegistry 锁死三平台注册与建议间隔。
func TestFetcherMetadataAndRegistry(t *testing.T) {
	want := map[string]time.Duration{
		"CodeForces": time.Hour,
		"AtCoder":    time.Hour,
		"LeetCode":   6 * time.Hour,
	}
	fetchers := Fetchers()
	if len(fetchers) < 3 {
		t.Fatalf("注册的 fetcher = %d, want >=3", len(fetchers))
	}
	seen := make(map[string]time.Duration)
	for _, fetcher := range fetchers {
		seen[fetcher.Platform()] = fetcher.Interval()
	}
	for platform, interval := range want {
		if got, ok := seen[platform]; !ok || got != interval {
			t.Fatalf("fetcher %s interval = %v, want %v (present=%v)", platform, got, interval, ok)
		}
	}
}

// TestFetchersHTTPFailuresFetch 验证三个抓取器在平台非 2xx 时返回 ErrUpstreamStatus（不重试）。
func TestFetchersHTTPFailuresFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	client := server.Client()
	ctx := context.Background()

	cases := []struct {
		name  string
		fetch func() ([]Event, error)
	}{
		{name: "codeforces", fetch: func() ([]Event, error) {
			return (&CodeforcesFetcher{client: client, url: server.URL}).Fetch(ctx, fixtureNow)
		}},
		{name: "atcoder", fetch: func() ([]Event, error) {
			return (&AtCoderFetcher{client: client, url: server.URL}).Fetch(ctx, fixtureNow)
		}},
		{name: "leetcode", fetch: func() ([]Event, error) {
			return (&LeetCodeFetcher{client: client, endpoint: server.URL}).Fetch(ctx, fixtureNow)
		}},
	}
	for _, tc := range cases {
		if _, err := tc.fetch(); !errors.Is(err, ErrUpstreamStatus) {
			t.Fatalf("%s: error = %v, want ErrUpstreamStatus", tc.name, err)
		}
	}
}

// TestFetchersHTTPHeadersAndSingleRequest 验证：每平台每轮只发 1 个请求、带浏览器 UA；力扣带 JSON/Referer。
func TestFetchersHTTPHeadersAndSingleRequest(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if ua := r.Header.Get("User-Agent"); !strings.Contains(ua, "Mozilla/5.0") {
			t.Errorf("User-Agent = %q, want 浏览器 UA", ua)
		}
		if r.Method == http.MethodPost {
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := r.Header.Get("Referer"); got != "https://leetcode.cn/" {
				t.Errorf("Referer = %q", got)
			}
			_, _ = w.Write(readFixture(t, "leetcode_upcoming.json"))
			return
		}
		if strings.Contains(r.URL.Path, "/api/contest.list") {
			_, _ = w.Write(readFixture(t, "cf_contest_list.json"))
			return
		}
		_, _ = w.Write(readFixture(t, "atcoder_contests.html"))
	}))
	defer server.Close()
	client := server.Client()
	ctx := context.Background()

	if events, err := (&CodeforcesFetcher{client: client, url: server.URL + "/api/contest.list"}).Fetch(ctx, fixtureNow); err != nil || len(events) != 3 {
		t.Fatalf("codeforces fetch events=%d err=%v", len(events), err)
	}
	if events, err := (&AtCoderFetcher{client: client, url: server.URL + "/contests/"}).Fetch(ctx, fixtureNow); err != nil || len(events) != 5 {
		t.Fatalf("atcoder fetch events=%d err=%v", len(events), err)
	}
	if events, err := (&LeetCodeFetcher{client: client, endpoint: server.URL + "/graphql/"}).Fetch(ctx, fixtureNow); err != nil || len(events) != 2 {
		t.Fatalf("leetcode fetch events=%d err=%v", len(events), err)
	}
	if requests != 3 {
		t.Fatalf("requests = %d, want 3（每平台每轮只 1 个请求）", requests)
	}
}
