package calendar

// 赛历抓取器验收（《数据从哪里来》 / 《数据长什么样》）：三个平台用 git 历史里的真实响应离线解析。
// 断言条数、过滤边界、去重、时长解析、稳定 id；同一 fixture 解析两次必须 DeepEqual。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
)

// fixtureNow matches the fixture timestamps: 2026-12-05T12:00:00Z.
var fixtureNow = time.Unix(1796472000, 0).UTC()

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return body
}

func contestIDs(contests []Contest) []string {
	ids := make([]string, 0, len(contests))
	for _, contest := range contests {
		ids = append(ids, contest.PlatformContestID)
	}
	return ids
}

// TestParseCodeforcesContests locks the phase/window filter and field mapping.
func TestParseCodeforcesContests(t *testing.T) {
	body := readFixture(t, "cf_contest_list.json")
	contests, err := ParseCodeforcesContests(body, fixtureNow)
	if err != nil {
		t.Fatalf("ParseCodeforcesContests: %v", err)
	}
	wantIDs := []string{"2289", "2290", "2294"} // sorted by start_at
	if !reflect.DeepEqual(contestIDs(contests), wantIDs) {
		t.Fatalf("ids = %v, want %v（旧 FINISHED / PENDING_SYSTEM_TEST 应丢弃）",
			contestIDs(contests), wantIDs)
	}
	before := contests[2]
	if before.Title != "Codeforces Round 1139 (Div. 2)" ||
		before.URL != "https://codeforces.com/contest/2294" {
		t.Fatalf("BEFORE title/url = %+v", before)
	}
	if before.StartAt.Unix() != fixtureNow.Unix()+3600 || before.Source != "api" ||
		before.RuleType != "CF" {
		t.Fatalf("BEFORE fields = %+v", before)
	}
	if got := before.EndAt.Sub(before.StartAt); got != 7200*time.Second {
		t.Fatalf("BEFORE duration = %v, want 2h", got)
	}
	if contests[0].RuleType != "ICPC" || contests[1].RuleType != "ICPC" {
		t.Fatalf("CODING/FINISHED rule_type = %q/%q, want ICPC",
			contests[1].RuleType, contests[0].RuleType)
	}
	again, err := ParseCodeforcesContests(body, fixtureNow)
	if err != nil || !reflect.DeepEqual(contests, again) {
		t.Fatalf("same fixture must parse identically: err=%v equal=%v",
			err, reflect.DeepEqual(contests, again))
	}
}

// TestParseCodeforcesContestsFinishedBoundary pins the 180-day inclusivity.
func TestParseCodeforcesContestsFinishedBoundary(t *testing.T) {
	threshold := fixtureNow.Add(-codeforcesFinishedWindow).Unix()
	body := fmt.Sprintf(`{"status":"OK","result":[
		{"id":2,"name":"at boundary","type":"CF","phase":"FINISHED","durationSeconds":60,"startTimeSeconds":%d},
		{"id":1,"name":"too old","type":"CF","phase":"FINISHED","durationSeconds":60,"startTimeSeconds":%d}
	]}`, threshold, threshold-1)
	contests, err := ParseCodeforcesContests([]byte(body), fixtureNow)
	if err != nil {
		t.Fatalf("ParseCodeforcesContests: %v", err)
	}
	if got := contestIDs(contests); len(got) != 1 || got[0] != "2" {
		t.Fatalf("ids = %v, want [2]（start==now-180d 保留，早 1 秒丢弃）", got)
	}
}

// TestParseCodeforcesContestsErrors: API failure and broken JSON are errors.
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

// TestParseAtCoderContests locks section scope, de-duplication and field mapping.
func TestParseAtCoderContests(t *testing.T) {
	body := readFixture(t, "atcoder_contests.html")
	contests, err := ParseAtCoderContests(body, fixtureNow)
	if err != nil {
		t.Fatalf("ParseAtCoderContests: %v", err)
	}
	if len(contests) != 5 {
		t.Fatalf("contests = %d, want 5: %v", len(contests), contestIDs(contests))
	}
	byID := make(map[string]Contest, len(contests))
	for _, contest := range contests {
		if _, duplicate := byID[contest.PlatformContestID]; duplicate {
			t.Fatalf("duplicate platform_contest_id %s", contest.PlatformContestID)
		}
		byID[contest.PlatformContestID] = contest
	}
	for _, skipped := range []string{"joisc2026", "atcoder_weekday_0217", "ycpc2025"} {
		if _, exists := byID[skipped]; exists {
			t.Fatalf("permanent/daily/older-than-90d contest %s must be skipped", skipped)
		}
	}
	abc488 := byID["abc488"]
	if abc488.Title != "AtCoder Beginner Contest 488" ||
		abc488.URL != "https://atcoder.jp/contests/abc488" ||
		abc488.RuleType != "ABC" || abc488.Source != "html" {
		t.Fatalf("abc488 fields = %+v", abc488)
	}
	if abc488.StartAt.Unix() != fixtureNow.Unix()+7*86400 ||
		abc488.EndAt.Sub(abc488.StartAt) != 6000*time.Second {
		t.Fatalf("abc488 time = %+v", abc488)
	}
	abc487 := byID["abc487"]
	if abc487.StartAt.Unix() != fixtureNow.Unix()-3600 {
		t.Fatalf("ongoing abc487 start = %s, want now-1h", abc487.StartAt)
	}
	if agc := byID["agc080"]; agc.RuleType != "AGC" ||
		agc.EndAt.Sub(agc.StartAt) != 10800*time.Second {
		t.Fatalf("agc080 = %+v", agc)
	}
	if ahc := byID["ahc075"]; ahc.RuleType != "AHC" ||
		ahc.EndAt.Sub(ahc.StartAt) != 14400*time.Second {
		t.Fatalf("ahc075 = %+v", ahc)
	}
	again, err := ParseAtCoderContests(body, fixtureNow)
	if err != nil || !reflect.DeepEqual(contests, again) {
		t.Fatalf("same fixture must parse identically: err=%v", err)
	}
}

// TestParseAtCoderRecentBoundary pins the 90-day inclusivity for recent rows.
func TestParseAtCoderRecentBoundary(t *testing.T) {
	threshold := fixtureNow.Add(-atCoderRecentWindow)
	page := `<div id="contest-table-recent"><table><tbody>` +
		atCoderRow(threshold, "abc001", "At boundary", "01:00") +
		atCoderRow(threshold.Add(-time.Second), "abc000", "Too old", "01:00") +
		`</tbody></table></div>`
	contests, err := ParseAtCoderContests([]byte(page), fixtureNow)
	if err != nil {
		t.Fatalf("ParseAtCoderContests: %v", err)
	}
	if got := contestIDs(contests); len(got) != 1 || got[0] != "abc001" {
		t.Fatalf("ids = %v, want [abc001]（start==now-90d 保留，早 1 秒丢弃）", got)
	}
}

// atCoderRow renders one fixture-shaped table row in JST.
func atCoderRow(start time.Time, id, title, duration string) string {
	jst := time.FixedZone("JST", 9*3600)
	return fmt.Sprintf(`<tr>
	<td class="text-center"><a href='http://www.timeanddate.com/worldclock/fixedtime.html?iso=X' target='blank'><time class='fixtime fixtime-full'>%s</time></a></td>
	<td><a href="/contests/%s">%s</a></td>
	<td class="text-center">%s</td>
	<td class="text-center">-</td>
</tr>`, start.In(jst).Format(atCoderStartLayout), id, title, duration)
}

// TestAtCoderDurationAndRuleType locks the HH:MM parser (including >24h) and prefix map.
func TestAtCoderDurationAndRuleType(t *testing.T) {
	durations := map[string]int{"01:40": 6000, "03:00": 10800, "240:00": 864000,
		"04:00": 14400, "": 0, "bad": 0, "1:2": 3720}
	for text, want := range durations {
		if got := atCoderDuration(text); got != want {
			t.Fatalf("atCoderDuration(%q) = %d, want %d", text, got, want)
		}
	}
	rules := map[string]string{"abc488": "ABC", "ARC234": "ARC", "agc080": "AGC",
		"ahc075": "AHC", "ycpc2026": "OTHER", "": "OTHER"}
	for id, want := range rules {
		if got := atCoderRuleType(id); got != want {
			t.Fatalf("atCoderRuleType(%q) = %q, want %q", id, got, want)
		}
	}
}

// TestParseLeetCodeContests locks the stable hash id, URL derivation and de-dup.
func TestParseLeetCodeContests(t *testing.T) {
	body := readFixture(t, "leetcode_upcoming.json")
	contests, err := ParseLeetCodeContests(body)
	if err != nil {
		t.Fatalf("ParseLeetCodeContests: %v", err)
	}
	if len(contests) != 2 {
		t.Fatalf("contests = %d, want 2", len(contests))
	}
	weekly := contests[0]
	if weekly.PlatformContestID != "lc-9f31721547d1c8fa" || len(weekly.PlatformContestID) != 19 {
		t.Fatalf("weekly id = %q, want lc-9f31721547d1c8fa", weekly.PlatformContestID)
	}
	if weekly.Title != "第 531 场周赛" || weekly.RuleType != "Weekly" ||
		weekly.URL != "https://leetcode.cn/contest/weekly-contest-531/" ||
		weekly.Source != "graphql" {
		t.Fatalf("weekly = %+v", weekly)
	}
	if weekly.StartAt.Unix() != 1796524200 ||
		weekly.EndAt.Sub(weekly.StartAt) != 5400*time.Second {
		t.Fatalf("weekly time = %+v", weekly)
	}
	biweekly := contests[1]
	if biweekly.PlatformContestID != "lc-dc24383f97069561" ||
		biweekly.RuleType != "Biweekly" ||
		biweekly.URL != "https://leetcode.cn/contest/biweekly-contest-197/" {
		t.Fatalf("biweekly = %+v", biweekly)
	}
	deduped, err := ParseLeetCodeContests([]byte(
		`{"data":{"contestUpcomingContests":[` +
			`{"title":"第 531 场周赛","titleCn":"第 531 场周赛","startTime":1796524200,"duration":5400},` +
			`{"title":"第 531 场周赛","titleCn":"第 531 场周赛","startTime":1796524200,"duration":5400}]}}`))
	if err != nil || len(deduped) != 1 {
		t.Fatalf("duplicate rows = %d (err=%v), want 1", len(deduped), err)
	}
	again, err := ParseLeetCodeContests(body)
	if err != nil || !reflect.DeepEqual(contests, again) {
		t.Fatalf("same fixture must parse identically: err=%v", err)
	}
}

// TestParseLeetCodeContestsErrors: GraphQL errors / missing data error; empty list is valid.
func TestParseLeetCodeContestsErrors(t *testing.T) {
	if _, err := ParseLeetCodeContests([]byte(`{"errors":[{"message":"boom"}]}`)); err == nil {
		t.Fatal("GraphQL errors must be reported")
	}
	if _, err := ParseLeetCodeContests([]byte(`{"data":null}`)); err == nil {
		t.Fatal("missing data must be reported")
	}
	empty, err := ParseLeetCodeContests([]byte(`{"data":{"contestUpcomingContests":[]}}`))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty list must be valid: contests=%v err=%v", empty, err)
	}
}

// TestFetchersUseInjectedHTTPDoer covers constructor injection: one request per
// fetcher, browser UA, platform constants and fixture counts.
func TestFetchersUseInjectedHTTPDoer(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if ua := r.Header.Get("User-Agent"); !strings.Contains(ua, "Mozilla/5.0") {
			t.Errorf("User-Agent = %q, want browser UA", ua)
		}
		switch r.URL.Path {
		case "/api/contest.list":
			_, _ = w.Write(readFixture(t, "cf_contest_list.json"))
		case "/contests/":
			_, _ = w.Write(readFixture(t, "atcoder_contests.html"))
		case "/graphql/":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("leetcode request method/content-type = %s/%q",
					r.Method, r.Header.Get("Content-Type"))
			}
			_, _ = w.Write(readFixture(t, "leetcode_upcoming.json"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	fixed := clock.NewFixed(fixtureNow)
	cf := NewCodeforcesFetcher(server.Client(), server.URL, fixed)
	at := NewAtCoderFetcher(server.Client(), server.URL, fixed)
	lc := NewLeetCodeFetcher(server.Client(), server.URL)

	if cf.Platform() != "CODEFORCES" || at.Platform() != "ATCODER" || lc.Platform() != "LEETCODE" {
		t.Fatalf("platform names = %q/%q/%q", cf.Platform(), at.Platform(), lc.Platform())
	}
	for name, fetch := range map[string]func(context.Context) ([]Contest, error){
		"codeforces": cf.Fetch, "atcoder": at.Fetch, "leetcode": lc.Fetch,
	} {
		contests, err := fetch(context.Background())
		if err != nil {
			t.Fatalf("%s fetch: %v", name, err)
		}
		want := map[string]int{"codeforces": 3, "atcoder": 5, "leetcode": 2}[name]
		if len(contests) != want {
			t.Fatalf("%s contests = %d, want %d", name, len(contests), want)
		}
	}
	if requests != 3 {
		t.Fatalf("requests = %d, want 3（每平台每轮只 1 个请求）", requests)
	}
}

// TestFetchersRejectUpstreamStatus: non-2xx is an error, never an empty calendar.
func TestFetchersRejectUpstreamStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	fixed := clock.NewFixed(fixtureNow)
	fetchers := map[string]Fetcher{
		"codeforces": NewCodeforcesFetcher(server.Client(), server.URL, fixed),
		"atcoder":    NewAtCoderFetcher(server.Client(), server.URL, fixed),
		"leetcode":   NewLeetCodeFetcher(server.Client(), server.URL),
	}
	for name, fetcher := range fetchers {
		if _, err := fetcher.Fetch(context.Background()); !errors.Is(err, ErrUpstreamStatus) {
			t.Fatalf("%s error = %v, want ErrUpstreamStatus", name, err)
		}
	}
}
