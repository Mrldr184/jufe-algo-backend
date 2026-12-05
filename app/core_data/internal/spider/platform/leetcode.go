package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/time/rate"
)

// 端点与限速参数提为包级变量，单测可用 httptest 替换，避免联网。
var (
	lcGraphQL      = "https://leetcode.cn/graphql/"
	lcGraphQLNoj   = "https://leetcode.cn/graphql/noj-go/"
	lcCalAPIFormat = "https://leetcode.cn/api/user_submission_calendar/%s/"

	lcHTTPClient   = spider.NewHTTPClient(nil)
	lcRequestDelay = 200 * time.Millisecond
	// 同一时刻最多 2 个请求打向 leetcode.cn，避免多用户定时同步触发反爬限流。
	lcConcurrencySem = make(chan struct{}, 2)
)

// 力扣抓取加固（v5 §6.9 P1）：429/403 识别 + 指数退避 + 全局限速 + 连续失败告警。
// 不新增任何第三方依赖：限速用仓库已有的 golang.org/x/time/rate，抖动用标准库 math/rand。
const (
	// lcRateLimitPerMinuteEnv 允许运维通过环境变量调整全局限速（默认 30 req/min，上限 120）。
	lcRateLimitPerMinuteEnv = "LEETCODE_GLOBAL_RATE_LIMIT_PER_MIN"
	// lcDefaultRateLimitPerMinute 是默认全局限速目标（≤30 req/min）。
	lcDefaultRateLimitPerMinute = 30
	// lcMaxRateLimitPerMinute 是环境变量允许配置的上限，防止误配成无限速。
	lcMaxRateLimitPerMinute = 120
	// lcRateLimitBurst 是令牌桶的突发容量（小突发，避免瞬时打爆）。
	lcRateLimitBurst = 3
)

var (
	// lcRetryMaxAttempts 是单次接口调用的最大尝试次数（含首次），即最多重试 2 次。
	lcRetryMaxAttempts = 3
	// lcRetryBaseDelay 是首次退避基准（1s → 2s → 4s 封顶），带 0~250ms 抖动。
	lcRetryBaseDelay = time.Second
	lcRetryMaxDelay  = 4 * time.Second
	// lcRetrySleep / lcRetryJitter 提为变量，单测可替换为不睡眠 / 固定抖动。
	lcRetrySleep  = time.Sleep
	lcRetryJitter = func() time.Duration {
		return time.Duration(rand.Int63n(int64(250 * time.Millisecond)))
	}
	// lcGlobalLimiterForRequest 是单测替换点：默认返回按环境变量配置的全局令牌桶。
	lcGlobalLimiterForRequest = func() *rate.Limiter { return lcGlobalLimiter() }

	lcLimiterMu        sync.Mutex
	lcLimiter          *rate.Limiter
	lcLimiterPerMinute int

	// lcConsecutiveTransientFailures 记录连续 429/403 次数，达到阈值打 Error 日志告警。
	lcConsecutiveTransientFailures atomic.Int64
	lcFailureAlertThreshold        int64 = 3
)

// lcRateLimitPerMinuteFromEnv 读取全局限速配置：空/非法/非正数回退默认 30，超过 120 截断。
func lcRateLimitPerMinuteFromEnv(getenv func(string) string) int {
	if getenv == nil {
		return lcDefaultRateLimitPerMinute
	}
	raw := strings.TrimSpace(getenv(lcRateLimitPerMinuteEnv))
	if raw == "" {
		return lcDefaultRateLimitPerMinute
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return lcDefaultRateLimitPerMinute
	}
	if n > lcMaxRateLimitPerMinute {
		return lcMaxRateLimitPerMinute
	}
	return n
}

// newLeetCodeRateLimiter 构造令牌桶：速率为 perMinute/60 req/s，突发容量固定 3。
func newLeetCodeRateLimiter(perMinute int) *rate.Limiter {
	if perMinute <= 0 {
		perMinute = lcDefaultRateLimitPerMinute
	}
	return rate.NewLimiter(rate.Limit(float64(perMinute)/60.0), lcRateLimitBurst)
}

// lcGlobalLimiter 返回全进程共享的力扣令牌桶（环境变量变化时重建）。
func lcGlobalLimiter() *rate.Limiter {
	perMinute := lcRateLimitPerMinuteFromEnv(os.Getenv)
	lcLimiterMu.Lock()
	defer lcLimiterMu.Unlock()
	if lcLimiter == nil || lcLimiterPerMinute != perMinute {
		lcLimiter = newLeetCodeRateLimiter(perMinute)
		lcLimiterPerMinute = perMinute
	}
	return lcLimiter
}

// isLeetCodeRetryableStatus 识别需要指数退避重试的状态码：仅 429（限流）与 403（风控）。
func isLeetCodeRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusForbidden
}

// leetCodeRetryDelay 返回第 attempt 次失败后的退避时长（1s/2s/4s 封顶 + 抖动）。
func leetCodeRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := lcRetryBaseDelay
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= lcRetryMaxDelay {
			delay = lcRetryMaxDelay
			break
		}
	}
	if delay > lcRetryMaxDelay {
		delay = lcRetryMaxDelay
	}
	if lcRetryJitter != nil {
		delay += lcRetryJitter()
	}
	return delay
}

func resetLeetCodeConsecutiveFailures() { lcConsecutiveTransientFailures.Store(0) }

func recordLeetCodeTransientFailure(status int) {
	n := lcConsecutiveTransientFailures.Add(1)
	if n >= lcFailureAlertThreshold {
		log.Errorf("LeetCode: 连续 %d 次收到 429/403（最近状态码 %d），疑似被限流/风控，请检查抓取频率", n, status)
	}
}

// validateLeetCodeUsername 区分「不支持国际站」与「用户不存在/资料未公开」两类错误：
// 明写 leetcode.com 的输入直接拒绝（本站只接 leetcode.cn），其余交给 leetcode.cn 接口判定。
func validateLeetCodeUsername(username string) error {
	trimmed := strings.TrimSpace(username)
	if trimmed == "" {
		return fmt.Errorf("LeetCode 用户名不能为空")
	}
	if strings.Contains(strings.ToLower(trimmed), "leetcode.com") {
		return fmt.Errorf("仅支持力扣中国站 leetcode.cn（不支持国际站 leetcode.com）: %s", trimmed)
	}
	return nil
}

// leetCodeProfileNotFoundError 是「用户不存在/资料未公开」的统一文案（区别于国际站不支持）。
func leetCodeProfileNotFoundError(username string) error {
	return fmt.Errorf("力扣中国站用户不存在或资料未公开（请确认账号属于 leetcode.cn 且资料公开）: %s", username)
}

var (
	reLeetCodeBiCN = regexp.MustCompile(`第\s*(\d+)\s*场双周赛`)
	reLeetCodeWkCN = regexp.MustCompile(`第\s*(\d+)\s*场周赛`)
	reLeetCodeBiEN = regexp.MustCompile(`(?i)Biweekly\s+Contest\s+(\d+)`)
	reLeetCodeWkEN = regexp.MustCompile(`(?i)Weekly\s+Contest\s+(\d+)`)
)

// NewLeetCode 力扣中国站（leetcode.cn）公开免登抓取器（零假行方案）。
//
// 数据分层：
//   - FetchPlatformAggregate：1 次日历 GET + 1 次合并 GraphQL POST（userProfilePublicProfile + recentSubmissions 30 条全状态），
//     写入 user_platform_stats / user_platform_daily_stats，并把真实近期明细一并带回写入 submit_logs；
//     合并查询/近期明细不可用时降级为“单独查生涯统计 + recentACSubmissions 15 条纯 AC”；
//   - FetchSubmitLog：SubmitLogFetcher 接口契约与降级备份，仅拉取真实近期 AC（recentACSubmissions）；
//   - FetchContestLog：拉取周赛/双周赛参赛历史写入 contests / contest_participations。
type NewLeetCode struct{}

func (p NewLeetCode) Name() string {
	return spider.LeetCode
}

// lcSubmissionProgress 力扣公开资料页的生涯提交统计（acSubmissions 为 AC 提交次数）。
type lcSubmissionProgress struct {
	AcTotal          int `json:"acTotal"`
	TotalSubmissions int `json:"totalSubmissions"`
	AcSubmissions    int `json:"acSubmissions"`
}

type lcProfileResp struct {
	Data struct {
		UserProfilePublicProfile *struct {
			SubmissionProgress *lcSubmissionProgress `json:"submissionProgress"`
		} `json:"userProfilePublicProfile"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type lcRecentACResp struct {
	Data struct {
		RecentACSubmissions []struct {
			SubmissionID int64  `json:"submissionId"`
			SubmitTime   int64  `json:"submitTime"`
			Lang         string `json:"lang"`
			Question     *struct {
				TitleSlug          string `json:"titleSlug"`
				Title              string `json:"title"`
				TranslatedTitle    string `json:"translatedTitle"`
				QuestionFrontendID string `json:"questionFrontendId"`
			} `json:"question"`
		} `json:"recentACSubmissions"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type lcProgress struct {
	AcTotal          int
	TotalSubmissions int
	AcSubmits        int
}

type lcRecentAC struct {
	SubmissionID int64
	SubmitTime   time.Time
	TitleSlug    string
	Title        string
	Lang         string
	FrontendID   string
}

// lcRecentSubmission recentSubmissions（/graphql/）单条最近提交。
// 与 recentACSubmissions 不同：id 为字符串、status 为 SubmissionStatus 枚举（A_<num>），
// lang 为 SubmissionLang 枚举（A_<num>），必须分别查 status/lang 两张独立映射表。
type lcRecentSubmission struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Lang       string `json:"lang"`
	SubmitTime int64  `json:"submitTime"`
	Question   *struct {
		TitleSlug          string `json:"titleSlug"`
		Title              string `json:"title"`
		TranslatedTitle    string `json:"translatedTitle"`
		QuestionFrontendID string `json:"questionFrontendId"`
	} `json:"question"`
}

// lcAggregateResp 合并 GraphQL 查询响应：一次 POST 同时返回生涯统计与最近 30 条全状态提交。
type lcAggregateResp struct {
	Data struct {
		UserProfilePublicProfile *struct {
			SubmissionProgress *lcSubmissionProgress `json:"submissionProgress"`
		} `json:"userProfilePublicProfile"`
		RecentSubmissions []lcRecentSubmission `json:"recentSubmissions"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// lcAggregateFetch 合并查询的解析结果：Progress 仅在 profile 可读（profileOK=true）时有效。
type lcAggregateFetch struct {
	Progress lcProgress
	Recent   []lcRecentSubmission
}

type lcContestHistoryItem struct {
	Attended      bool `json:"attended"`
	Ranking       int  `json:"ranking"`
	Score         int  `json:"score"`
	TotalProblems int  `json:"totalProblems"`
	Contest       *struct {
		Title     string `json:"title"`
		TitleCn   string `json:"titleCn"`
		StartTime int64  `json:"startTime"`
	} `json:"contest"`
}

type lcContestHistoryResp struct {
	Data struct {
		UserContestRankingHistory []lcContestHistoryItem `json:"userContestRankingHistory"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// lcStatusMeta 力扣 SubmissionStatus 枚举 →（原始状态文本, 归一化 verdict）。
type lcStatusMeta struct {
	RawStatus string
	Verdict   string
}

// lcStatusCodeMap 力扣 SubmissionStatus 枚举完整映射（社区公开 schema 的 9 个取值）。
// 未知编码必须先告警再落 UNKNOWN，绝不按 AC 处理，避免把未识别的非 AC 误标成通过。
var lcStatusCodeMap = map[string]lcStatusMeta{
	"A_10": {RawStatus: "Accepted", Verdict: "AC"},
	"A_11": {RawStatus: "Wrong Answer", Verdict: "WA"},
	"A_12": {RawStatus: "Memory Limit Exceeded", Verdict: "MLE"},
	"A_13": {RawStatus: "Output Limit Exceeded", Verdict: "OLE"},
	"A_14": {RawStatus: "Time Limit Exceeded", Verdict: "TLE"},
	"A_15": {RawStatus: "Runtime Error", Verdict: "RE"},
	"A_16": {RawStatus: "Internal Error", Verdict: "UNKNOWN"},
	"A_20": {RawStatus: "Compile Error", Verdict: "CE"},
	"A_30": {RawStatus: "Timeout", Verdict: "UNKNOWN"},
}

// lcLangCodeMap 力扣 SubmissionLang 枚举 → 展示语言名。
// 常用项与公开 languageList 的 id 对齐，展示名与 recentACSubmissions 返回的可读语言名保持一致；
// 额外补齐 languageList 已不返回的 A_16=HTML、A_17=PythonML 等历史枚举，不依赖实时反查。
// 注意：SubmissionStatus 与 SubmissionLang 同为 A_<num> 编码，必须用两张独立映射表，绝不能混用。
var lcLangCodeMap = map[string]string{
	"A_0":  "C++",
	"A_1":  "Java",
	"A_2":  "Python",
	"A_3":  "MySQL",
	"A_4":  "C",
	"A_5":  "C#",
	"A_6":  "JavaScript",
	"A_7":  "Ruby",
	"A_8":  "Bash",
	"A_9":  "Swift",
	"A_10": "Go",
	"A_11": "Python3",
	"A_12": "Scala",
	"A_13": "Kotlin",
	"A_14": "MS SQL Server",
	"A_15": "Oracle",
	"A_16": "HTML",
	"A_17": "PythonML",
	"A_18": "Rust",
	"A_19": "PHP",
	"A_20": "TypeScript",
	"A_21": "Racket",
	"A_22": "Erlang",
	"A_23": "Elixir",
	"A_24": "Dart",
	"A_25": "PythonData",
	"A_28": "PostgreSQL",
	"A_29": "Cangjie",
}

// mapLeetCodeStatus 把 status 枚举映射为原始状态文本与归一化 verdict；未知码告警并落 UNKNOWN。
func mapLeetCodeStatus(code string) lcStatusMeta {
	key := strings.TrimSpace(code)
	if meta, ok := lcStatusCodeMap[key]; ok {
		return meta
	}
	log.Warnf("LeetCode: 未知提交状态码 %q，按 UNKNOWN 落库（绝不误标 AC）", key)
	return lcStatusMeta{RawStatus: "UNKNOWN", Verdict: "UNKNOWN"}
}

// mapLeetCodeLang 把 lang 枚举映射为展示语言名；
// 降级接口 recentACSubmissions 直接返回可读语言名（如 "C++"），原样透传。
func mapLeetCodeLang(code string) string {
	raw := strings.TrimSpace(code)
	if raw == "" {
		return "-"
	}
	if name, ok := lcLangCodeMap[raw]; ok {
		return name
	}
	return raw
}

func lcShanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}

// doLeetCodeRequest 发一次力扣公开请求，遇到 429/403 时按 1s/2s/4s（带抖动）指数退避，
// 最多尝试 3 次；每次实际请求前先过全局令牌桶（默认 ≤30 req/min，可用环境变量调整）。
// 连续 429/403 达到 3 次会打 Error 日志告警（不新增依赖）。
func doLeetCodeRequest(req *http.Request) ([]byte, int, error) {
	if req == nil {
		return nil, 0, fmt.Errorf("LeetCode 请求为空")
	}
	limiter := lcGlobalLimiterForRequest()
	var lastBody []byte
	lastStatus := 0
	var lastErr error
	for attempt := 1; attempt <= lcRetryMaxAttempts; attempt++ {
		attemptReq := req
		if attempt > 1 {
			cloned, err := cloneLeetCodeRequest(req)
			if err != nil {
				return lastBody, lastStatus, err
			}
			attemptReq = cloned
		}
		if limiter != nil {
			if err := limiter.Wait(attemptReq.Context()); err != nil {
				return nil, lastStatus, err
			}
		}
		body, status, err := doLeetCodeRequestOnce(attemptReq)
		if err == nil && !isLeetCodeRetryableStatus(status) {
			resetLeetCodeConsecutiveFailures()
			return body, status, nil
		}
		lastBody, lastStatus = body, status
		if err != nil {
			lastErr = err
			log.Warnf("LeetCode: 第 %d/%d 次请求失败，将按退避重试: %v", attempt, lcRetryMaxAttempts, err)
		} else {
			lastErr = fmt.Errorf("LeetCode 接口返回可重试状态码 %d", status)
			recordLeetCodeTransientFailure(status)
		}
		if attempt < lcRetryMaxAttempts {
			lcRetrySleep(leetCodeRetryDelay(attempt))
		}
	}
	return lastBody, lastStatus, lastErr
}

// doLeetCodeRequestOnce 执行单次 HTTP 请求（保留 2 并发信号量与请求后 200ms 延迟）。
func doLeetCodeRequestOnce(req *http.Request) ([]byte, int, error) {
	lcConcurrencySem <- struct{}{}
	defer func() {
		if lcRequestDelay > 0 {
			time.Sleep(lcRequestDelay)
		}
		<-lcConcurrencySem
	}()

	resp, err := lcHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// cloneLeetCodeRequest 为重试复制请求；body 由 http.NewRequestWithContext 生成的 GetBody 重放。
func cloneLeetCodeRequest(req *http.Request) (*http.Request, error) {
	cloned := req.Clone(req.Context())
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		cloned.Body = body
		return cloned, nil
	}
	if req.Body != nil {
		return nil, fmt.Errorf("LeetCode 请求体不可重放，已放弃重试")
	}
	return cloned, nil
}

func setLCHeaders(req *http.Request, username string) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	req.Header.Set("Referer", fmt.Sprintf("https://leetcode.cn/u/%s/", url.PathEscape(username)))
	req.Header.Set("Origin", "https://leetcode.cn")
	req.Header.Set("Accept", "application/json, text/plain, */*")
}

// FetchPlatformAggregate 拉取力扣中国站的提交日历与生涯汇总（写入双汇总表，不造假流水行）。
//
// 正常路径只发 2 次 HTTP：日历 GET + 1 次合并 GraphQL POST（userProfilePublicProfile + recentSubmissions 30 条全状态），
// 并把 30 条真实明细随聚合结果一起返回（IncludesRecentLogs=true），避免 service 层再发一次请求。
// 合并查询或近期明细不可用时自动降级：单独查生涯统计 + recentACSubmissions（15 条纯 AC），并记录 Warn。
//
// 口径说明：最近提交时间只精确到最近 30 条提交（降级时 15 条纯 AC），更早提交的具体时间不抓取；
// 热力图/周期统计以提交日历为准，不受该窗口限制。
func (p NewLeetCode) FetchPlatformAggregate(userId int64, username string, needAll bool) (*spider.PlatformAggregate, error) {
	username = strings.TrimSpace(username)
	if err := validateLeetCodeUsername(username); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), spider.DefaultHTTPTimeout*2)
	defer cancel()

	cal, err := fetchLeetCodeCalendar(ctx, username)
	if err != nil {
		return nil, err
	}

	merged, profileOK, mergedErr := fetchLeetCodeProfileAndRecent(ctx, username)
	if mergedErr != nil {
		log.Warnf("LeetCode: 合并 GraphQL 查询（profile+recentSubmissions）失败，按降级路径处理 user=%s: %v", username, mergedErr)
		if !profileOK {
			// 合并查询整体不可用（例如字段变更导致 GraphQL 校验失败）：退回单独查生涯统计，尽量保住汇总入库。
			prog, profileErr := fetchLeetCodeProgress(ctx, username)
			if profileErr != nil {
				return nil, profileErr
			}
			merged.Progress = prog
		}
	}

	loc := lcShanghaiLocation()
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	cutoff := time.Time{}
	if !needAll {
		// 增量窗口放宽到 90 天（接口单次本就返回全量日历，0 额外请求即可补回近 3 个月漏抓）。
		cutoff = today.AddDate(0, 0, -90)
	}

	daily := make([]spider.PlatformDailySubmit, 0, len(cal))
	for dayUnix, cnt := range cal {
		if cnt <= 0 {
			continue
		}
		// 力扣提交日历键为该自然日的 UTC 00:00 Unix 秒；按年月日落位到 Asia/Shanghai 00:00。
		dayUTC := time.Unix(dayUnix, 0).UTC()
		statDate := time.Date(dayUTC.Year(), dayUTC.Month(), dayUTC.Day(), 0, 0, 0, 0, loc)
		if !needAll && statDate.Before(cutoff) {
			continue
		}
		daily = append(daily, spider.PlatformDailySubmit{
			Date:  statDate,
			Count: cnt,
		})
	}
	sort.Slice(daily, func(i, j int) bool {
		return daily[i].Date.Before(daily[j].Date)
	})

	prog := merged.Progress
	totalSubmits := prog.TotalSubmissions
	if totalSubmits < 0 {
		totalSubmits = 0
	}
	totalAc := prog.AcTotal
	if totalAc < 0 {
		totalAc = 0
	}
	acSubmits := prog.AcSubmits
	if acSubmits < 0 {
		acSubmits = 0
	}

	agg := &spider.PlatformAggregate{
		TotalSubmits: totalSubmits,
		TotalAc:      totalAc,
		AcSubmits:    acSubmits,
		DailySubmits: daily,
	}
	if len(merged.Recent) > 0 {
		agg.RecentLogs = mapLeetCodeRecentSubmissions(userId, merged.Recent)
		agg.IncludesRecentLogs = true
		agg.RecentLogsSource = spider.RecentLogsSourceRecentSubmissions
		return agg, nil
	}

	// recentSubmissions 为空/局部报错/用户确实无提交：降级 recentACSubmissions（15 条纯 AC）。
	log.Warnf("LeetCode: recentSubmissions 不可用，降级 recentACSubmissions（仅最近 15 条 AC）user=%s", username)
	agg.IncludesRecentLogs = true
	agg.RecentLogsSource = spider.RecentLogsSourceRecentAC
	recentAC, acErr := fetchLeetCodeRecentAC(ctx, username)
	if acErr != nil {
		// 近期明细抖动不阻断日历与生涯汇总入库；历史 lc-prob-* 保持不变。
		log.Warnf("LeetCode: recentAC 兜底抓取失败（不阻断汇总同步）user=%s: %v", username, acErr)
		return agg, nil
	}
	agg.RecentLogs = mapLeetCodeRecentAC(userId, recentAC)
	return agg, nil
}

// FetchSubmitLog 仅拉取力扣中国站公开接口返回的真实近期 AC 明细（不生成任何合成假行）。
//
// 聚合路径已随合并请求带回 30 条全状态明细，正常不会再走到这里；
// 本方法保留以实现 SubmitLogFetcher 接口契约，并作为聚合明细缺失时的降级备份。
func (p NewLeetCode) FetchSubmitLog(userId int64, username string, _ bool) ([]model.SubmitLog, error) {
	username = strings.TrimSpace(username)
	if err := validateLeetCodeUsername(username); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), spider.DefaultHTTPTimeout)
	defer cancel()

	recent, err := fetchLeetCodeRecentAC(ctx, username)
	if err != nil {
		// 近期 AC 列表临时抖动不阻断日历与生涯总数入库；仅记日志，历史 lc-prob-* 保持不变。
		log.Warnf("LeetCode recentAC 抓取失败（不阻断汇总同步）user=%s: %v", username, err)
		return nil, nil
	}
	return mapLeetCodeRecentAC(userId, recent), nil
}

// mapLeetCodeRecentAC 把 recentACSubmissions（15 条纯 AC）映射为 submit_logs 明细（contest_id 留空）。
func mapLeetCodeRecentAC(userId int64, recent []lcRecentAC) []model.SubmitLog {
	deduped := dedupeLeetCodeRecentAC(recent)
	res := make([]model.SubmitLog, 0, len(deduped))
	for _, r := range deduped {
		res = append(res, model.SubmitLog{
			UserID:      userId,
			Platform:    spider.LeetCode,
			SubmitID:    fmt.Sprintf("lc-prob-%d", r.SubmissionID),
			ContestID:   "", // 留空，避免非比赛提交进入 idx_submit_logs_contest_matrix 部分索引
			ProblemName: formatLeetCodeProblem(r.TitleSlug, r.FrontendID, r.Title),
			ProblemKey:  r.TitleSlug, // 使用稳定 titleSlug 作去重键
			Language:    mapLeetCodeLang(r.Lang),
			RawStatus:   "AC",
			Verdict:     "AC",
			Time:        r.SubmitTime,
		})
	}
	return res
}

// mapLeetCodeRecentSubmissions 把 recentSubmissions 的 30 条全状态提交映射为 submit_logs 明细：
// status→verdict、lang 走独立语言表、problem 为“titleSlug frontendId. 题名”、submit_id 为 lc-prob-{id}、contest 留空。
func mapLeetCodeRecentSubmissions(userId int64, items []lcRecentSubmission) []model.SubmitLog {
	out := make([]model.SubmitLog, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		submitID := strings.TrimSpace(item.ID)
		if submitID == "" || item.SubmitTime <= 0 || item.Question == nil {
			continue
		}
		titleSlug := strings.TrimSpace(item.Question.TitleSlug)
		if titleSlug == "" {
			continue
		}
		if _, ok := seen[submitID]; ok {
			continue
		}
		seen[submitID] = struct{}{}
		title := strings.TrimSpace(item.Question.TranslatedTitle)
		if title == "" {
			title = strings.TrimSpace(item.Question.Title)
		}
		meta := mapLeetCodeStatus(item.Status)
		out = append(out, model.SubmitLog{
			UserID:      userId,
			Platform:    spider.LeetCode,
			SubmitID:    "lc-prob-" + submitID,
			ContestID:   "", // 留空，避免非比赛提交进入 idx_submit_logs_contest_matrix 部分索引
			ProblemName: formatLeetCodeProblem(titleSlug, item.Question.QuestionFrontendID, title),
			ProblemKey:  titleSlug,
			Language:    mapLeetCodeLang(item.Lang),
			Verdict:     meta.Verdict,
			RawStatus:   meta.RawStatus,
			Time:        time.Unix(item.SubmitTime, 0),
		})
	}
	return out
}

func fetchLeetCodeCalendar(ctx context.Context, username string) (map[int64]int, error) {
	endpoint := fmt.Sprintf(lcCalAPIFormat, url.PathEscape(username))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	setLCHeaders(req, username)

	body, statusCode, err := doLeetCodeRequest(req)
	if err != nil {
		return nil, fmt.Errorf("LeetCode 日历请求失败: %w", err)
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("LeetCode 日历接口返回状态码 %d", statusCode)
	}

	// 接口有时直接返回 JSON 对象，有时返回被引号包裹的 JSON 字符串
	var raw json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("LeetCode 日历解析失败: %w", err)
	}
	var obj map[string]int
	if len(raw) > 0 && raw[0] == '"' {
		var inner string
		if err := json.Unmarshal(raw, &inner); err != nil {
			return nil, fmt.Errorf("LeetCode 日历字符串解包失败: %w", err)
		}
		if strings.TrimSpace(inner) == "" {
			return map[int64]int{}, nil
		}
		if err := json.Unmarshal([]byte(inner), &obj); err != nil {
			return nil, fmt.Errorf("LeetCode 日历内层解析失败: %w", err)
		}
	} else if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("LeetCode 日历对象解析失败: %w", err)
	}

	out := make(map[int64]int, len(obj))
	for k, v := range obj {
		ts, parseErr := strconv.ParseInt(k, 10, 64)
		if parseErr != nil {
			continue
		}
		out[ts] = v
	}
	return out, nil
}

// fetchLeetCodeProgress 单独查询生涯统计（合并查询整体不可用时的降级路径）。
func fetchLeetCodeProgress(ctx context.Context, username string) (lcProgress, error) {
	payload := map[string]any{
		"query": `query userPublicProfile($userSlug: String!) {
			userProfilePublicProfile(userSlug: $userSlug) {
				submissionProgress { acTotal totalSubmissions acSubmissions }
			}
		}`,
		"variables": map[string]string{"userSlug": username},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, lcGraphQL, bytes.NewReader(b))
	if err != nil {
		return lcProgress{}, err
	}
	setLCHeaders(req, username)
	req.Header.Set("Content-Type", "application/json")

	body, statusCode, err := doLeetCodeRequest(req)
	if err != nil {
		return lcProgress{}, fmt.Errorf("LeetCode 生涯统计请求失败: %w", err)
	}
	if statusCode != http.StatusOK {
		return lcProgress{}, fmt.Errorf("LeetCode 生涯统计接口返回状态码 %d", statusCode)
	}

	var pr lcProfileResp
	if err := json.Unmarshal(body, &pr); err != nil {
		return lcProgress{}, fmt.Errorf("LeetCode 生涯统计解析失败: %w", err)
	}
	if len(pr.Errors) > 0 {
		return lcProgress{}, fmt.Errorf("LeetCode GraphQL 错误: %s", pr.Errors[0].Message)
	}
	if pr.Data.UserProfilePublicProfile == nil || pr.Data.UserProfilePublicProfile.SubmissionProgress == nil {
		return lcProgress{}, leetCodeProfileNotFoundError(username)
	}
	sp := pr.Data.UserProfilePublicProfile.SubmissionProgress
	return lcProgress{
		AcTotal:          sp.AcTotal,
		TotalSubmissions: sp.TotalSubmissions,
		AcSubmits:        sp.AcSubmissions,
	}, nil
}

// fetchLeetCodeProfileAndRecent 1 次 GraphQL POST 同时查询生涯统计与最近 30 条全状态提交。
//   - profileOK=true 表示 profile 已解析成功；即便响应带局部 errors，也返回已解析的 Progress，
//     由调用方决定降级方式（仅 recentSubmissions 局部报错时只需回退 recentACSubmissions，不必重查 profile）。
//   - err 非空表示合并查询不完整（请求失败 / GraphQL 报错 / profile 缺失），Progress 是否可用看 profileOK。
func fetchLeetCodeProfileAndRecent(ctx context.Context, username string) (result lcAggregateFetch, profileOK bool, err error) {
	payload := map[string]any{
		"query": `query leetcodeAggregate($userSlug: String!) {
			userProfilePublicProfile(userSlug: $userSlug) {
				submissionProgress { acTotal totalSubmissions acSubmissions }
			}
			recentSubmissions(userSlug: $userSlug) {
				id
				status
				lang
				submitTime
				question {
					titleSlug
					title
					translatedTitle
					questionFrontendId
				}
			}
		}`,
		"variables": map[string]string{"userSlug": username},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, lcGraphQL, bytes.NewReader(b))
	if err != nil {
		return lcAggregateFetch{}, false, err
	}
	setLCHeaders(req, username)
	req.Header.Set("Content-Type", "application/json")

	body, statusCode, err := doLeetCodeRequest(req)
	if err != nil {
		return lcAggregateFetch{}, false, fmt.Errorf("LeetCode 合并查询请求失败: %w", err)
	}
	if statusCode != http.StatusOK {
		return lcAggregateFetch{}, false, fmt.Errorf("LeetCode 合并查询接口返回状态码 %d", statusCode)
	}

	var pr lcAggregateResp
	if err := json.Unmarshal(body, &pr); err != nil {
		return lcAggregateFetch{}, false, fmt.Errorf("LeetCode 合并查询解析失败: %w", err)
	}
	if pr.Data.UserProfilePublicProfile == nil || pr.Data.UserProfilePublicProfile.SubmissionProgress == nil {
		if len(pr.Errors) > 0 {
			return lcAggregateFetch{}, false, fmt.Errorf("LeetCode 合并查询 GraphQL 错误: %s", pr.Errors[0].Message)
		}
		return lcAggregateFetch{}, false, leetCodeProfileNotFoundError(username)
	}
	sp := pr.Data.UserProfilePublicProfile.SubmissionProgress
	result = lcAggregateFetch{
		Progress: lcProgress{
			AcTotal:          sp.AcTotal,
			TotalSubmissions: sp.TotalSubmissions,
			AcSubmits:        sp.AcSubmissions,
		},
		Recent: pr.Data.RecentSubmissions,
	}
	if len(pr.Errors) > 0 {
		// 局部报错：profile 可读、recentSubmissions 不可用，由调用方降级到 recentACSubmissions。
		return result, true, fmt.Errorf("LeetCode 合并查询局部错误: %s", pr.Errors[0].Message)
	}
	return result, true, nil
}

func fetchLeetCodeRecentAC(ctx context.Context, username string) ([]lcRecentAC, error) {
	payload := map[string]any{
		"query": `query recentACSubmissions($userSlug: String!) {
			recentACSubmissions(userSlug: $userSlug) {
				submissionId
				submitTime
				lang
				question {
					titleSlug
					title
					translatedTitle
					questionFrontendId
				}
			}
		}`,
		"variables": map[string]string{"userSlug": username},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, lcGraphQLNoj, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	setLCHeaders(req, username)
	req.Header.Set("Content-Type", "application/json")

	body, statusCode, err := doLeetCodeRequest(req)
	if err != nil {
		return nil, fmt.Errorf("LeetCode 近期通过请求失败: %w", err)
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("LeetCode 近期通过接口返回状态码 %d", statusCode)
	}

	var pr lcRecentACResp
	if err := json.Unmarshal(body, &pr); err != nil {
		return nil, fmt.Errorf("LeetCode 近期通过解析失败: %w", err)
	}
	if len(pr.Errors) > 0 {
		return nil, fmt.Errorf("LeetCode 近期通过 GraphQL 错误: %s", pr.Errors[0].Message)
	}

	out := make([]lcRecentAC, 0, len(pr.Data.RecentACSubmissions))
	for _, item := range pr.Data.RecentACSubmissions {
		if item.Question == nil || strings.TrimSpace(item.Question.TitleSlug) == "" {
			continue
		}
		title := strings.TrimSpace(item.Question.TranslatedTitle)
		if title == "" {
			title = strings.TrimSpace(item.Question.Title)
		}
		t := time.Unix(item.SubmitTime, 0)
		if item.SubmitTime <= 0 {
			continue
		}
		out = append(out, lcRecentAC{
			SubmissionID: item.SubmissionID,
			SubmitTime:   t,
			TitleSlug:    strings.TrimSpace(item.Question.TitleSlug),
			Title:        title,
			Lang:         strings.TrimSpace(item.Lang),
			FrontendID:   strings.TrimSpace(item.Question.QuestionFrontendID),
		})
	}
	return out, nil
}

// formatLeetCodeProblem 组装展示标题：首段保留 titleSlug 供前端拼接公开题目链接，后段为可读题名。
func formatLeetCodeProblem(titleSlug, frontendID, title string) string {
	slug := strings.TrimSpace(titleSlug)
	title = strings.TrimSpace(title)
	if title == "" {
		title = slug
	}
	if fid := strings.TrimSpace(frontendID); fid != "" {
		title = fid + ". " + title
	}
	return fmt.Sprintf("%s %s", slug, title)
}

// dedupeLeetCodeRecentAC 同一批最近通过先按 submissionId 与 titleSlug 去重（保留较新项）。
func dedupeLeetCodeRecentAC(in []lcRecentAC) []lcRecentAC {
	if len(in) == 0 {
		return nil
	}
	seenID := make(map[int64]struct{}, len(in))
	seenSlug := make(map[string]struct{}, len(in))
	out := make([]lcRecentAC, 0, len(in))
	for _, r := range in {
		if r.TitleSlug == "" || r.SubmissionID <= 0 {
			continue
		}
		if _, ok := seenID[r.SubmissionID]; ok {
			continue
		}
		if _, ok := seenSlug[r.TitleSlug]; ok {
			continue
		}
		seenID[r.SubmissionID] = struct{}{}
		seenSlug[r.TitleSlug] = struct{}{}
		out = append(out, r)
	}
	return out
}

func leetCodeContestSlug(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	if m := reLeetCodeBiCN.FindStringSubmatch(title); len(m) == 2 {
		return "biweekly-contest-" + m[1]
	}
	if m := reLeetCodeWkCN.FindStringSubmatch(title); len(m) == 2 {
		return "weekly-contest-" + m[1]
	}
	if m := reLeetCodeBiEN.FindStringSubmatch(title); len(m) == 2 {
		return "biweekly-contest-" + m[1]
	}
	if m := reLeetCodeWkEN.FindStringSubmatch(title); len(m) == 2 {
		return "weekly-contest-" + m[1]
	}
	return ""
}

func mapLeetCodeContestHistory(userId int64, items []lcContestHistoryItem, needAll bool) []model.ContestLog {
	const lcContestRecentLimit = 10
	out := make([]model.ContestLog, 0, len(items))
	for _, it := range items {
		if !it.Attended || it.Contest == nil {
			continue
		}
		title := strings.TrimSpace(it.Contest.TitleCn)
		if title == "" {
			title = strings.TrimSpace(it.Contest.Title)
		}
		if title == "" {
			continue
		}
		slug := leetCodeContestSlug(it.Contest.Title)
		if slug == "" {
			slug = leetCodeContestSlug(it.Contest.TitleCn)
		}
		contestID := slug
		contestURL := ""
		if contestID == "" {
			if it.Contest.StartTime <= 0 {
				continue
			}
			contestID = fmt.Sprintf("lc-%d", it.Contest.StartTime)
		} else {
			contestURL = "https://leetcode.cn/contest/" + contestID + "/"
		}
		var t time.Time
		if it.Contest.StartTime > 0 {
			t = time.Unix(it.Contest.StartTime, 0)
		}
		out = append(out, model.ContestLog{
			Platform:    spider.LeetCode,
			UserID:      userId,
			ContestId:   contestID,
			ContestName: title,
			ContestUrl:  contestURL,
			Rank:        it.Ranking,
			TotalCount:  it.TotalProblems,
			// 力扣中国站公开接口只有 4 题加权积分 score，不公开单场过题数：
			// 绝不能拿积分冒充“通过题数”（18 分不是 18 题），这里一律写 0，保留官方 Rank 与总题数。
			AcCount: 0,
			Time:    t,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Time.After(out[j].Time)
	})
	if !needAll && len(out) > lcContestRecentLimit {
		out = out[:lcContestRecentLimit]
	}
	return out
}

// FetchContestLog 拉取力扣中国站周赛/双周赛参赛历史。
func (p NewLeetCode) FetchContestLog(userId int64, username string, needAll bool) ([]model.ContestLog, error) {
	username = strings.TrimSpace(username)
	if err := validateLeetCodeUsername(username); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), spider.DefaultHTTPTimeout)
	defer cancel()

	payload := map[string]any{
		"query": `query userContestRankingHistory($userSlug: String!) {
			userContestRankingHistory(userSlug: $userSlug) {
				attended
				ranking
				score
				totalProblems
				contest {
					title
					titleCn
					startTime
				}
			}
		}`,
		"variables": map[string]string{"userSlug": username},
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, lcGraphQLNoj, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	setLCHeaders(req, username)
	req.Header.Set("Content-Type", "application/json")

	body, statusCode, err := doLeetCodeRequest(req)
	if err != nil {
		return nil, fmt.Errorf("LeetCode 竞赛历史请求失败: %w", err)
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("LeetCode 竞赛历史接口返回状态码 %d", statusCode)
	}

	var pr lcContestHistoryResp
	if err := json.Unmarshal(body, &pr); err != nil {
		return nil, fmt.Errorf("LeetCode 竞赛历史解析失败: %w", err)
	}
	if len(pr.Errors) > 0 {
		return nil, fmt.Errorf("LeetCode 竞赛历史 GraphQL 错误: %s", pr.Errors[0].Message)
	}
	if pr.Data.UserContestRankingHistory == nil {
		return []model.ContestLog{}, nil
	}
	return mapLeetCodeContestHistory(userId, pr.Data.UserContestRankingHistory, needAll), nil
}

func init() {
	spider.Register(NewLeetCode{})
}
