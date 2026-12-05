package platform

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jufe-algo/app/core_data/internal/spider"

	"golang.org/x/time/rate"
)

func overrideLeetCodeTestEndpoints(t *testing.T, baseURL string) {
	t.Helper()
	oldGraphQL, oldNoj, oldCal, oldDelay := lcGraphQL, lcGraphQLNoj, lcCalAPIFormat, lcRequestDelay
	oldLimiter := lcGlobalLimiterForRequest
	oldSleep, oldJitter := lcRetrySleep, lcRetryJitter
	lcGraphQL = baseURL + "/graphql/"
	lcGraphQLNoj = baseURL + "/graphql/noj-go/"
	lcCalAPIFormat = baseURL + "/api/user_submission_calendar/%s/"
	lcRequestDelay = 0
	// 单测用 httptest：跳过全局限速与真实退避睡眠，避免测试被限速拖慢。
	lcGlobalLimiterForRequest = func() *rate.Limiter { return rate.NewLimiter(rate.Inf, 1) }
	lcRetrySleep = func(time.Duration) {}
	lcRetryJitter = func() time.Duration { return 0 }
	t.Cleanup(func() {
		lcGraphQL, lcGraphQLNoj, lcCalAPIFormat, lcRequestDelay = oldGraphQL, oldNoj, oldCal, oldDelay
		lcGlobalLimiterForRequest = oldLimiter
		lcRetrySleep, lcRetryJitter = oldSleep, oldJitter
	})
}

// lcRecentFixture 一条 recentSubmissions 脱敏 fixture（字段与 leetcode.cn /graphql/ 实际返回一致）。
type lcRecentFixture struct {
	ID         string
	Status     string
	Lang       string
	SubmitTime int64
	TitleSlug  string
	Title      string
	Translated string
	FrontendID string
}

// lcRecentSubmissionsJSON 按真实响应结构拼装 recentSubmissions 数组 JSON。
func lcRecentSubmissionsJSON(items []lcRecentFixture) string {
	entries := make([]string, 0, len(items))
	for _, it := range items {
		entries = append(entries, fmt.Sprintf(
			`{"id":%q,"status":%q,"lang":%q,"submitTime":%d,"question":{"titleSlug":%q,"title":%q,"translatedTitle":%q,"questionFrontendId":%q}}`,
			it.ID, it.Status, it.Lang, it.SubmitTime, it.TitleSlug, it.Title, it.Translated, it.FrontendID,
		))
	}
	return "[" + strings.Join(entries, ",") + "]"
}

// lcMergedFixture 30 条全状态 recentSubmissions：覆盖 5 种实测状态 + A_12/A_13/A_16/A_30 + 未知 A_99，
// 以及 languageList 常见项与 A_16=HTML、A_17=PythonML 等历史语言枚举。
func lcMergedFixture() []lcRecentFixture {
	base := time.Now().Unix() - 3600
	return []lcRecentFixture{
		{"762501882", "A_10", "A_0", base, "two-sum", "Two Sum", "两数之和", "1"},
		{"762501883", "A_11", "A_11", base - 60, "add-two-numbers", "Add Two Numbers", "两数相加", "2"},
		{"762501884", "A_14", "A_18", base - 120, "zigzag-conversion", "Zigzag Conversion", "Z 字形变换", "6"},
		{"762501885", "A_15", "A_1", base - 180, "reverse-integer", "Reverse Integer", "整数反转", "7"},
		{"762501886", "A_20", "A_10", base - 240, "palindrome-number", "Palindrome Number", "回文数", "9"},
		{"762501887", "A_12", "A_2", base - 300, "median-of-two-sorted-arrays", "Median of Two Sorted Arrays", "寻找两个正序数组的中位数", "4"},
		{"762501888", "A_13", "A_4", base - 360, "longest-palindromic-substring", "Longest Palindromic Substring", "最长回文子串", "5"},
		{"762501889", "A_16", "A_16", base - 420, "string-to-integer-atoi", "String to Integer (atoi)", "字符串转换整数 (atoi)", "8"},
		{"762501890", "A_30", "A_17", base - 480, "regular-expression-matching", "Regular Expression Matching", "正则表达式匹配", "10"},
		{"762501891", "A_99", "A_20", base - 540, "container-with-most-water", "Container With Most Water", "盛最多水的容器", "11"},
		{"762501892", "A_10", "A_3", base - 600, "roman-to-integer", "Roman to Integer", "罗马数字转整数", "13"},
		{"762501893", "A_10", "A_5", base - 660, "longest-common-prefix", "Longest Common Prefix", "最长公共前缀", "14"},
		{"762501894", "A_10", "A_6", base - 720, "3sum", "3Sum", "三数之和", "15"},
		{"762501895", "A_10", "A_7", base - 780, "3sum-closest", "3Sum Closest", "最接近的三数之和", "16"},
		{"762501896", "A_10", "A_8", base - 840, "letter-combinations-of-a-phone-number", "Letter Combinations of a Phone Number", "电话号码的字母组合", "17"},
		{"762501897", "A_10", "A_9", base - 900, "4sum", "4Sum", "四数之和", "18"},
		{"762501898", "A_10", "A_12", base - 960, "remove-nth-node-from-end-of-list", "Remove Nth Node From End of List", "删除链表的倒数第 N 个结点", "19"},
		{"762501899", "A_10", "A_13", base - 1020, "valid-parentheses", "Valid Parentheses", "有效的括号", "20"},
		{"762501900", "A_10", "A_14", base - 1080, "merge-two-sorted-lists", "Merge Two Sorted Lists", "合并两个有序链表", "21"},
		{"762501901", "A_10", "A_15", base - 1140, "generate-parentheses", "Generate Parentheses", "括号生成", "22"},
		{"762501902", "A_10", "A_19", base - 1200, "merge-k-sorted-lists", "Merge k Sorted Lists", "合并 K 个升序链表", "23"},
		{"762501903", "A_10", "A_21", base - 1260, "swap-nodes-in-pairs", "Swap Nodes in Pairs", "两两交换链表中的节点", "24"},
		{"762501904", "A_10", "A_22", base - 1320, "reverse-nodes-in-k-group", "Reverse Nodes in k-Group", "K 个一组翻转链表", "25"},
		{"762501905", "A_10", "A_23", base - 1380, "remove-duplicates-from-sorted-array", "Remove Duplicates from Sorted Array", "删除有序数组中的重复项", "26"},
		{"762501906", "A_10", "A_24", base - 1440, "remove-element", "Remove Element", "移除元素", "27"},
		{"762501907", "A_10", "A_25", base - 1500, "implement-strstr", "Find the Index of the First Occurrence in a String", "找出字符串中第一个匹配项的下标", "28"},
		{"762501908", "A_11", "A_28", base - 1560, "divide-two-integers", "Divide Two Integers", "两数相除", "29"},
		{"762501909", "A_10", "A_29", base - 1620, "substring-with-concatenation-of-all-words", "Substring with Concatenation of All Words", "串联所有单词的子串", "30"},
		{"762501910", "A_30", "A_88", base - 1680, "next-permutation", "Next Permutation", "下一个排列", "31"},
		{"762501911", "A_10", "", base - 1740, "longest-valid-parentheses", "Longest Valid Parentheses", "最长有效括号", "32"},
	}
}

const lcProfileProgressFixture = `{"acTotal":394,"totalSubmissions":1362,"acSubmissions":698}`

// lcProfileResponseJSON 单独查询生涯统计的完整响应（降级路径）。
func lcProfileResponseJSON() string {
	return `{"data":{"userProfilePublicProfile":{"submissionProgress":` + lcProfileProgressFixture + "}}}"
}

// lcMergedResponseJSON 合并查询（profile + recentSubmissions）的完整响应。
func lcMergedResponseJSON(recentSubmissions string) string {
	return `{"data":{"userProfilePublicProfile":{"submissionProgress":` + lcProfileProgressFixture + `},"recentSubmissions":` + recentSubmissions + "}}"
}

// lcCalendarDay 构造“自然日 UTC 00:00”日历键，与服务端实际返回口径一致。
func lcCalendarDay(day time.Time) (string, time.Time) {
	statDate := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, lcShanghaiLocation())
	return formatInt64(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC).Unix()), statDate
}

// TestLeetCodeFetchAggregateMergedRecentSubmissions 覆盖 docs/11 B6/B7：日历 GET + 1 次合并 POST，
// 解析 30 条全状态提交、status/lang 两张独立映射表、90 天增量窗口。
func TestLeetCodeFetchAggregateMergedRecentSubmissions(t *testing.T) {
	now := time.Now().In(lcShanghaiLocation())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, lcShanghaiLocation())
	recentItems := lcMergedFixture()

	var graphQLCalls, nojCalls, calendarCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user_submission_calendar/"):
			atomic.AddInt32(&calendarCalls, 1)
			days := map[string]int{}
			for _, spec := range []struct {
				day   time.Time
				count int
			}{
				{today, 7},
				{today.AddDate(0, 0, -30), 2},
				{today.AddDate(0, 0, -89), 1},
				{today.AddDate(0, 0, -120), 9},
				{today.AddDate(0, 0, -400), 3},
			} {
				key, _ := lcCalendarDay(spec.day)
				days[key] = spec.count
			}
			inner, _ := json.Marshal(days)
			quoted, _ := json.Marshal(string(inner))
			_, _ = w.Write(quoted)
		case r.URL.Path == "/graphql/":
			atomic.AddInt32(&graphQLCalls, 1)
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "recentSubmissions") {
				http.Error(w, "merged query expected", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(lcMergedResponseJSON(lcRecentSubmissionsJSON(recentItems))))
		case r.URL.Path == "/graphql/noj-go/":
			atomic.AddInt32(&nojCalls, 1)
			http.Error(w, "recentACSubmissions must not be called on happy path", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	p := NewLeetCode{}
	if p.Name() != spider.LeetCode {
		t.Fatalf("Name() = %q, want %q", p.Name(), spider.LeetCode)
	}

	// 全量：返回全部日历天、生涯汇总与 30 条真实明细。
	aggAll, err := p.FetchPlatformAggregate(7, "demo-user", true)
	if err != nil {
		t.Fatalf("FetchPlatformAggregate(needAll=true) failed: %v", err)
	}
	if aggAll.TotalSubmits != 1362 || aggAll.TotalAc != 394 || aggAll.AcSubmits != 698 {
		t.Fatalf("aggAll totals = (%d,%d,%d), want (1362,394,698)", aggAll.TotalSubmits, aggAll.TotalAc, aggAll.AcSubmits)
	}
	if len(aggAll.DailySubmits) != 5 {
		t.Fatalf("aggAll daily len = %d, want 5", len(aggAll.DailySubmits))
	}
	if !aggAll.IncludesRecentLogs {
		t.Fatal("includes_recent_logs must be true when merged query returns recentSubmissions")
	}
	if aggAll.RecentLogsSource != spider.RecentLogsSourceRecentSubmissions {
		t.Fatalf("recent logs source = %q, want %q", aggAll.RecentLogsSource, spider.RecentLogsSourceRecentSubmissions)
	}
	if len(aggAll.RecentLogs) != 30 {
		t.Fatalf("len(RecentLogs) = %d, want 30", len(aggAll.RecentLogs))
	}

	byID := make(map[string]struct {
		rawStatus, verdict, lang, problem, problemKey, contest string
	})
	for _, item := range aggAll.RecentLogs {
		if item.Platform != spider.LeetCode || item.UserID != 7 {
			t.Fatalf("unexpected platform/user: %+v", item)
		}
		byID[item.SubmitID] = struct {
			rawStatus, verdict, lang, problem, problemKey, contest string
		}{item.RawStatus, item.Verdict, item.Language, item.ProblemName, item.ProblemKey, item.ContestID}
	}
	for _, want := range []struct {
		submitID   string
		rawStatus  string
		verdict    string
		lang       string
		problem    string
		problemKey string
	}{
		{"lc-prob-762501882", "Accepted", "AC", "C++", "two-sum 1. 两数之和", "two-sum"},
		{"lc-prob-762501883", "Wrong Answer", "WA", "Python3", "add-two-numbers 2. 两数相加", "add-two-numbers"},
		{"lc-prob-762501884", "Time Limit Exceeded", "TLE", "Rust", "zigzag-conversion 6. Z 字形变换", "zigzag-conversion"},
		{"lc-prob-762501885", "Runtime Error", "RE", "Java", "reverse-integer 7. 整数反转", "reverse-integer"},
		{"lc-prob-762501886", "Compile Error", "CE", "Go", "palindrome-number 9. 回文数", "palindrome-number"},
		{"lc-prob-762501887", "Memory Limit Exceeded", "MLE", "Python", "median-of-two-sorted-arrays 4. 寻找两个正序数组的中位数", "median-of-two-sorted-arrays"},
		{"lc-prob-762501888", "Output Limit Exceeded", "OLE", "C", "longest-palindromic-substring 5. 最长回文子串", "longest-palindromic-substring"},
		{"lc-prob-762501889", "Internal Error", "UNKNOWN", "HTML", "string-to-integer-atoi 8. 字符串转换整数 (atoi)", "string-to-integer-atoi"},
		{"lc-prob-762501890", "Timeout", "UNKNOWN", "PythonML", "regular-expression-matching 10. 正则表达式匹配", "regular-expression-matching"},
		{"lc-prob-762501891", "UNKNOWN", "UNKNOWN", "TypeScript", "container-with-most-water 11. 盛最多水的容器", "container-with-most-water"},
		{"lc-prob-762501909", "Accepted", "AC", "Cangjie", "substring-with-concatenation-of-all-words 30. 串联所有单词的子串", "substring-with-concatenation-of-all-words"},
		{"lc-prob-762501910", "Timeout", "UNKNOWN", "A_88", "next-permutation 31. 下一个排列", "next-permutation"},
		{"lc-prob-762501911", "Accepted", "AC", "-", "longest-valid-parentheses 32. 最长有效括号", "longest-valid-parentheses"},
	} {
		got, ok := byID[want.submitID]
		if !ok {
			t.Fatalf("missing recent log %s", want.submitID)
		}
		if got.rawStatus != want.rawStatus || got.verdict != want.verdict {
			t.Fatalf("%s status = (%q,%q), want (%q,%q)", want.submitID, got.rawStatus, got.verdict, want.rawStatus, want.verdict)
		}
		if got.lang != want.lang {
			t.Fatalf("%s lang = %q, want %q", want.submitID, got.lang, want.lang)
		}
		if got.problem != want.problem || got.problemKey != want.problemKey {
			t.Fatalf("%s problem = (%q,%q), want (%q,%q)", want.submitID, got.problem, got.problemKey, want.problem, want.problemKey)
		}
		if got.contest != "" {
			t.Fatalf("%s contest = %q, want empty (零假行，不污染比赛矩阵索引)", want.submitID, got.contest)
		}
	}

	// 增量：90 天窗口内 3 天，窗口外的 -120/-400 天必须丢弃。
	aggInc, err := p.FetchPlatformAggregate(7, "demo-user", false)
	if err != nil {
		t.Fatalf("FetchPlatformAggregate(needAll=false) failed: %v", err)
	}
	if len(aggInc.DailySubmits) != 3 {
		t.Fatalf("aggInc daily len = %d, want 3 (90 天窗口内)", len(aggInc.DailySubmits))
	}
	if aggInc.DailySubmits[0].Count != 1 || aggInc.DailySubmits[1].Count != 2 || aggInc.DailySubmits[2].Count != 7 {
		t.Fatalf("aggInc daily = %+v, want counts [1 2 7] (按日期升序)", aggInc.DailySubmits)
	}

	// 正常路径只允许 2 类请求：日历 GET 与合并 GraphQL POST，绝不额外调用 recentACSubmissions。
	if got := atomic.LoadInt32(&calendarCalls); got != 2 {
		t.Fatalf("calendar GET calls = %d, want 2", got)
	}
	if got := atomic.LoadInt32(&graphQLCalls); got != 2 {
		t.Fatalf("merged graphql POST calls = %d, want 2", got)
	}
	if got := atomic.LoadInt32(&nojCalls); got != 0 {
		t.Fatalf("recentACSubmissions calls = %d, want 0 on happy path", got)
	}
}

// TestLeetCodeFetchAggregateDegradesWhenRecentSubmissionsEmpty 合并查询可用但 recentSubmissions 为空时，
// 自动回退 recentACSubmissions（15 条纯 AC）并标记 RecentLogsSource=recent_ac，不重查 profile。
func TestLeetCodeFetchAggregateDegradesWhenRecentSubmissionsEmpty(t *testing.T) {
	var graphQLCalls, nojCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user_submission_calendar/"):
			_, _ = w.Write([]byte(`"{}"`))
		case r.URL.Path == "/graphql/":
			atomic.AddInt32(&graphQLCalls, 1)
			_, _ = w.Write([]byte(lcMergedResponseJSON("[]")))
		case r.URL.Path == "/graphql/noj-go/":
			atomic.AddInt32(&nojCalls, 1)
			_, _ = w.Write([]byte(`{"data":{"recentACSubmissions":[
				{"submissionId":1001,"submitTime":1764000000,"lang":"C++","question":{"titleSlug":"two-sum","title":"Two Sum","translatedTitle":"两数之和","questionFrontendId":"1"}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	agg, err := (NewLeetCode{}).FetchPlatformAggregate(1, "demo-user", true)
	if err != nil {
		t.Fatalf("FetchPlatformAggregate failed on degradation path: %v", err)
	}
	if agg.TotalSubmits != 1362 || agg.AcSubmits != 698 {
		t.Fatalf("totals = (%d,%d), want (1362,698)", agg.TotalSubmits, agg.AcSubmits)
	}
	if agg.RecentLogsSource != spider.RecentLogsSourceRecentAC {
		t.Fatalf("RecentLogsSource = %q, want %q", agg.RecentLogsSource, spider.RecentLogsSourceRecentAC)
	}
	if !agg.IncludesRecentLogs || len(agg.RecentLogs) != 1 {
		t.Fatalf("degraded logs = %+v (includes=%v), want 1 included log", agg.RecentLogs, agg.IncludesRecentLogs)
	}
	if agg.RecentLogs[0].SubmitID != "lc-prob-1001" || agg.RecentLogs[0].RawStatus != "AC" || agg.RecentLogs[0].Verdict != "AC" || agg.RecentLogs[0].Language != "C++" {
		t.Fatalf("unexpected degraded log: %+v", agg.RecentLogs[0])
	}
	if atomic.LoadInt32(&graphQLCalls) != 1 {
		t.Fatalf("merged graphql calls = %d, want 1 (profile already available)", graphQLCalls)
	}
	if atomic.LoadInt32(&nojCalls) != 1 {
		t.Fatalf("recentAC fallback calls = %d, want 1", nojCalls)
	}
}

// TestLeetCodeFetchAggregateFallsBackWhenMergedQueryFails 合并查询整体失败（schema 变更场景）时，
// 退回单独查 profile + recentACSubmissions，生涯汇总仍然入库。
func TestLeetCodeFetchAggregateFallsBackWhenMergedQueryFails(t *testing.T) {
	var graphQLCalls, nojCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user_submission_calendar/"):
			_, _ = w.Write([]byte(`"{}"`))
		case r.URL.Path == "/graphql/":
			atomic.AddInt32(&graphQLCalls, 1)
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "recentSubmissions") {
				_, _ = w.Write([]byte(`{"errors":[{"message":"Cannot query field \"recentSubmissions\" on type \"Query\"."}]}`))
				return
			}
			_, _ = w.Write([]byte(lcProfileResponseJSON()))
		case r.URL.Path == "/graphql/noj-go/":
			atomic.AddInt32(&nojCalls, 1)
			_, _ = w.Write([]byte(`{"data":{"recentACSubmissions":[
				{"submissionId":2001,"submitTime":1764000000,"lang":"Python3","question":{"titleSlug":"lcr-038","title":"Daily Temperatures","translatedTitle":"每日温度","questionFrontendId":"LCR 038"}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	agg, err := (NewLeetCode{}).FetchPlatformAggregate(3, "demo-user", true)
	if err != nil {
		t.Fatalf("FetchPlatformAggregate failed on full degradation path: %v", err)
	}
	if agg.TotalSubmits != 1362 || agg.TotalAc != 394 || agg.AcSubmits != 698 {
		t.Fatalf("totals = (%d,%d,%d), want (1362,394,698)", agg.TotalSubmits, agg.TotalAc, agg.AcSubmits)
	}
	if agg.RecentLogsSource != spider.RecentLogsSourceRecentAC || len(agg.RecentLogs) != 1 {
		t.Fatalf("degraded logs = %+v (source=%q), want 1 recent_ac log", agg.RecentLogs, agg.RecentLogsSource)
	}
	if agg.RecentLogs[0].ProblemName != "lcr-038 LCR 038. 每日温度" || agg.RecentLogs[0].Language != "Python3" {
		t.Fatalf("unexpected degraded log: %+v", agg.RecentLogs[0])
	}
	if atomic.LoadInt32(&graphQLCalls) != 2 {
		t.Fatalf("graphql calls = %d, want 2 (merged retry + standalone profile)", graphQLCalls)
	}
	if atomic.LoadInt32(&nojCalls) != 1 {
		t.Fatalf("recentAC fallback calls = %d, want 1", nojCalls)
	}
}

// TestLeetCodeFetchAggregatePartialRecentSubmissionsError 合并查询局部报错（profile 可读）时不再重查 profile。
func TestLeetCodeFetchAggregatePartialRecentSubmissionsError(t *testing.T) {
	var graphQLCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user_submission_calendar/"):
			_, _ = w.Write([]byte(`"{}"`))
		case r.URL.Path == "/graphql/":
			atomic.AddInt32(&graphQLCalls, 1)
			_, _ = w.Write([]byte(strings.TrimSuffix(lcProfileResponseJSON(), "}") + `,"errors":[{"message":"recentSubmissions resolver failed"}]}`))
		case r.URL.Path == "/graphql/noj-go/":
			_, _ = w.Write([]byte(`{"data":{"recentACSubmissions":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	agg, err := (NewLeetCode{}).FetchPlatformAggregate(4, "demo-user", true)
	if err != nil {
		t.Fatalf("partial error must not fail aggregate fetch: %v", err)
	}
	if agg.AcSubmits != 698 || agg.RecentLogsSource != spider.RecentLogsSourceRecentAC {
		t.Fatalf("agg = (%d,%q), want acSubmits=698 source=recent_ac", agg.AcSubmits, agg.RecentLogsSource)
	}
	if got := atomic.LoadInt32(&graphQLCalls); got != 1 {
		t.Fatalf("graphql calls = %d, want 1 (profile already parsed, no re-query)", got)
	}
}

// TestLeetCodeFetchAggregateFailsOnMissingUser 用户不存在时整次抓取失败，绝不覆盖库内旧数据。
func TestLeetCodeFetchAggregateFailsOnMissingUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/user_submission_calendar/"):
			_, _ = w.Write([]byte(`"{}"`))
		case r.URL.Path == "/graphql/":
			_, _ = w.Write([]byte(`{"data":{"userProfilePublicProfile":null}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	_, err := (NewLeetCode{}).FetchPlatformAggregate(1, "no-such-user", true)
	if err == nil {
		t.Fatal("expected error for nonexistent LeetCode user")
	}
}

// TestLeetCodeStatusAndLangMapsAreIndependent 验证 status/lang 为两张独立映射表：
// 同一个 A_16 在 status 空间是 Internal Error(UNKNOWN)，在 lang 空间是 HTML；A_11 同理分别为 WA 与 Python3。
func TestLeetCodeStatusAndLangMapsAreIndependent(t *testing.T) {
	cases := []struct {
		code, rawStatus, verdict, lang string
	}{
		{"A_10", "Accepted", "AC", "Go"},
		{"A_11", "Wrong Answer", "WA", "Python3"},
		{"A_12", "Memory Limit Exceeded", "MLE", "Scala"},
		{"A_13", "Output Limit Exceeded", "OLE", "Kotlin"},
		{"A_14", "Time Limit Exceeded", "TLE", "MS SQL Server"},
		{"A_15", "Runtime Error", "RE", "Oracle"},
		{"A_16", "Internal Error", "UNKNOWN", "HTML"},
		{"A_17", "", "", "PythonML"},
		{"A_18", "", "", "Rust"},
		{"A_20", "Compile Error", "CE", "TypeScript"},
		{"A_29", "", "", "Cangjie"},
		// A_30 只存在于 status 枚举，lang 空间没有该编码：应原样透传，绝不串到别的映射表。
		{"A_30", "Timeout", "UNKNOWN", "A_30"},
	}
	for _, c := range cases {
		if c.rawStatus != "" {
			if meta := mapLeetCodeStatus(c.code); meta.RawStatus != c.rawStatus || meta.Verdict != c.verdict {
				t.Fatalf("mapLeetCodeStatus(%q) = (%q,%q), want (%q,%q)", c.code, meta.RawStatus, meta.Verdict, c.rawStatus, c.verdict)
			}
		}
		if got := mapLeetCodeLang(c.code); got != c.lang {
			t.Fatalf("mapLeetCodeLang(%q) = %q, want %q", c.code, got, c.lang)
		}
	}
	unknown := mapLeetCodeStatus("A_99")
	if unknown.Verdict != "UNKNOWN" || unknown.RawStatus != "UNKNOWN" {
		t.Fatalf("unknown status must fall back to UNKNOWN, got %+v", unknown)
	}
	if got := mapLeetCodeLang("C++"); got != "C++" {
		t.Fatalf("readable lang from recentACSubmissions must pass through, got %q", got)
	}
}

// TestLeetCodeFetchSubmitLogKeepsRecentACContract FetchSubmitLog 保留独立接口契约（降级备份，仍只返回真实近期 AC）。
func TestLeetCodeFetchSubmitLogKeepsRecentACContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql/noj-go/" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"recentACSubmissions":[
			{"submissionId":1001,"submitTime":1764000000,"lang":"C++","question":{"titleSlug":"two-sum","title":"Two Sum","translatedTitle":"两数之和","questionFrontendId":"1"}},
			{"submissionId":1000,"submitTime":1763999000,"lang":"C++","question":{"titleSlug":"two-sum","title":"Two Sum","translatedTitle":"两数之和","questionFrontendId":"1"}},
			{"submissionId":1002,"submitTime":1764000500,"lang":"Python3","question":{"titleSlug":"lcr-038","title":"Daily Temperatures","translatedTitle":"每日温度","questionFrontendId":"LCR 038"}}
		]}}`))
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	logs, err := (NewLeetCode{}).FetchSubmitLog(7, "demo-user", true)
	if err != nil {
		t.Fatalf("FetchSubmitLog failed: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("len(logs) = %d, want 2 (deduped real recent ACs only)", len(logs))
	}
	if logs[0].SubmitID != "lc-prob-1001" || logs[0].ProblemKey != "two-sum" || logs[0].ContestID != "" ||
		logs[0].RawStatus != "AC" || logs[0].Verdict != "AC" || logs[0].Language != "C++" {
		t.Fatalf("unexpected first log: %+v", logs[0])
	}
	if logs[0].ProblemName != "two-sum 1. 两数之和" {
		t.Fatalf("logs[0].ProblemName = %q, want %q", logs[0].ProblemName, "two-sum 1. 两数之和")
	}
	if logs[1].ProblemKey != "lcr-038" || logs[1].ProblemName != "lcr-038 LCR 038. 每日温度" {
		t.Fatalf("unexpected second log: %+v", logs[1])
	}
}

func TestLeetCodeRecentACFailureDoesNotBlockSync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream busy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	logs, err := (NewLeetCode{}).FetchSubmitLog(1, "demo-user", false)
	if err != nil {
		t.Fatalf("expected nil error on transient recentAC failure, got %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected empty logs, got %d", len(logs))
	}
}

// TestLeetCodeContestHistoryAndSlug 比赛口径 B2：AcCount 一律 0（绝不用 score 冒充过题数），保留 Rank/TotalCount。
func TestLeetCodeContestHistoryAndSlug(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"userContestRankingHistory":[
			{"attended":false,"ranking":0,"score":0,"totalProblems":4,"contest":{"title":"第 364 场周赛","titleCn":"","startTime":1695522600}},
			{"attended":true,"ranking":583,"score":3,"totalProblems":4,"contest":{"title":"第 160 场双周赛","titleCn":"第 160 场双周赛","startTime":1751725800}},
			{"attended":true,"ranking":1021,"score":4,"totalProblems":4,"contest":{"title":"Weekly Contest 458","titleCn":"第 458 场周赛","startTime":1752373800}}
		]}}`))
	}))
	defer srv.Close()
	overrideLeetCodeTestEndpoints(t, srv.URL)

	contests, err := (NewLeetCode{}).FetchContestLog(9, "demo-user", true)
	if err != nil {
		t.Fatalf("FetchContestLog failed: %v", err)
	}
	if len(contests) != 2 {
		t.Fatalf("len(contests) = %d, want 2", len(contests))
	}
	if contests[0].ContestId != "weekly-contest-458" || contests[0].ContestUrl != "https://leetcode.cn/contest/weekly-contest-458/" {
		t.Fatalf("unexpected first contest: %+v", contests[0])
	}
	if contests[0].AcCount != 0 || contests[0].Rank != 1021 || contests[0].TotalCount != 4 {
		t.Fatalf("first contest = {%+v}, want AcCount=0 Rank=1021 TotalCount=4", contests[0])
	}
	if contests[1].ContestId != "biweekly-contest-160" || contests[1].AcCount != 0 || contests[1].Rank != 583 {
		t.Fatalf("unexpected second contest: %+v", contests[1])
	}
}

func formatInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
