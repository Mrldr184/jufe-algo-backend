package spider

import (
	"errors"
	"jufe-algo/app/core_data/internal/data/model"
	"time"
)

// ErrCredentialsNotConfigured 表示该平台未配置服务端公用抓取账号（例如洛谷/QOJ 改由浏览器插件同步）。
var ErrCredentialsNotConfigured = errors.New("平台未配置服务端抓取账号")

// Provider 做题记录提供器
type Provider interface {
	Name() string
}

// CredentialsChecker 由依赖服务端凭据的爬虫实现（如洛谷、QOJ）。
// 全平台定时刷新/一键刷新在调用前检查该接口，未配置凭据时直接跳过，
// 避免覆盖学生通过浏览器插件同步成功的 spider_sync_statuses 状态。
type CredentialsChecker interface {
	HasServerCredentials() bool
}

// SubmitLogFetcher 提交记录抓取接口
//
// 该接口用于从各大 OJ 平台抓取用户的提交记录。
type SubmitLogFetcher interface {
	// FetchSubmitLog 获取提交记录
	//
	// 参数：
	//   - userId: 用户唯一 ID
	//   - username: 平台用户名
	//   - needAll: 是否全量抓取
	//
	// 返回值：
	//   - []model.SubmitLog: 提交记录列表
	FetchSubmitLog(userId int64, username string, needAll bool) ([]model.SubmitLog, error)
}

// PlatformDailySubmit 表示外部平台某一自然日（Asia/Shanghai YYYY-MM-DD）的提交总数。
type PlatformDailySubmit struct {
	Date  time.Time
	Count int
}

// 近期明细实际数据源：随聚合请求一并抓回的 recentSubmissions（30 条全状态）。
const RecentLogsSourceRecentSubmissions = "recent_submissions"

// 近期明细实际数据源：降级兜底的 recentACSubmissions（15 条纯 AC）。
const RecentLogsSourceRecentAC = "recent_ac"

// PlatformAggregate 表示外部平台公开接口提供的生涯汇总与提交日历（零假行方案，用于力扣中国站）。
type PlatformAggregate struct {
	TotalSubmits int
	TotalAc      int
	// AcSubmits 官方生涯 AC 提交次数（力扣 submissionProgress.acSubmissions），用于还原真实 AC 率。
	AcSubmits int
	// RecentLogs 本次随同抓回的真实近期提交明细（最多 30 条全状态；降级兜底为 15 条 AC）。
	RecentLogs []model.SubmitLog
	// IncludesRecentLogs 标记本次聚合请求是否已一并抓回明细；为 true 时调用方不应再调 FetchSubmitLog。
	IncludesRecentLogs bool
	// RecentLogsSource 明细实际来源：RecentLogsSourceRecentSubmissions / RecentLogsSourceRecentAC / ""。
	RecentLogsSource string
	DailySubmits     []PlatformDailySubmit
}

// PlatformAggregateFetcher 由通过独立汇总表入库的平台实现（例如力扣中国站）。
// 抓取出的汇总写入 user_platform_stats / user_platform_daily_stats；
// IncludesRecentLogs=true 时 RecentLogs 直接作为真实近期明细写入 submit_logs，
// 否则调用方回退到 FetchSubmitLog 拉取真实近期 AC 明细。
type PlatformAggregateFetcher interface {
	FetchPlatformAggregate(userId int64, username string, needAll bool) (*PlatformAggregate, error)
}

// SubmitContestFetcher 提交记录 Fetcher
type SubmitContestFetcher interface {
	// FetchContestLog 获取比赛参赛记录
	FetchContestLog(userId int64, username string, needAll bool) ([]model.ContestLog, error)
}
