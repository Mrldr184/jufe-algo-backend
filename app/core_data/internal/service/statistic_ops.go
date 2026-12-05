package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

type StatisticExplanation struct {
	Code      int64    `json:"code"`
	Message   string   `json:"message"`
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	Bullets   []string `json:"bullets"`
	Generated int64    `json:"generatedAt"`
}

type StatisticPlatformSummary struct {
	RawSubmits        int64 `json:"rawSubmits"`
	AcceptedSubmits   int64 `json:"acceptedSubmits"`
	DistinctSubmitted int64 `json:"distinctSubmitted"`
	DistinctAc        int64 `json:"distinctAc"`
	FilteredDuplicate int64 `json:"filteredDuplicate"`
	FilteredInvalid   int64 `json:"filteredInvalid"`
}

type StatisticDetailRecord struct {
	ID           uint   `json:"id"`
	SubmitID     string `json:"submitId"`
	Platform     string `json:"platform"`
	Problem      string `json:"problem"`
	ProblemKey   string `json:"problemKey"`
	Contest      string `json:"contest"`
	Lang         string `json:"lang"`
	Status       string `json:"status"`
	Time         int64  `json:"time"`
	IncludedInAc bool   `json:"includedInAc"`
	AuditReason  string `json:"auditReason"`
}

type StatisticProblemRecord struct {
	ProblemKey      string `json:"problemKey"`
	Problem         string `json:"problem"`
	FirstAcAt       int64  `json:"firstAcAt"`
	AcceptedSubmits int64  `json:"acceptedSubmits"`
	TotalSubmits    int64  `json:"totalSubmits"`
}

type StatisticPlatformDetail struct {
	Code     int64                    `json:"code"`
	Message  string                   `json:"message"`
	UserID   int64                    `json:"userId"`
	Platform string                   `json:"platform"`
	Mode     string                   `json:"mode"`
	Page     int64                    `json:"page"`
	PageSize int64                    `json:"pageSize"`
	Total    int64                    `json:"total"`
	Summary  StatisticPlatformSummary `json:"summary"`
	Policy   []string                 `json:"policy"`
	Records  []StatisticDetailRecord  `json:"records"`
	Problems []StatisticProblemRecord `json:"problems"`
}

type SpiderAuditItem struct {
	Platform               string `json:"platform"`
	Username               string `json:"username"`
	Status                 string `json:"status"`
	LastStartedAt          int64  `json:"lastStartedAt"`
	LastFinishedAt         int64  `json:"lastFinishedAt"`
	LastSuccessAt          int64  `json:"lastSuccessAt"`
	LastRawFetchedCount    int64  `json:"lastRawFetchedCount"`
	LastFetchedCount       int64  `json:"lastFetchedCount"`
	LastSkippedCount       int64  `json:"lastSkippedCount"`
	LastError              string `json:"lastError"`
	RawSubmitCount         int64  `json:"rawSubmitCount"`
	DistinctSubmitCount    int64  `json:"distinctSubmitCount"`
	AcceptedSubmitCount    int64  `json:"acceptedSubmitCount"`
	DistinctAcCount        int64  `json:"distinctAcCount"`
	InvalidRowCount        int64  `json:"invalidRowCount"`
	FilteredDuplicateCount int64  `json:"filteredDuplicateCount"`
	FilteredAbnormalCount  int64  `json:"filteredAbnormalCount"`
	// 下面三个切片是接口层动态生成的展示字段，不对应数据库列；加 gorm:"-" 避免 Raw().Scan 时
	// GORM 尝试解析列并打印 unsupported data type: &[] 噪音日志。
	CountPolicy   []string `json:"countPolicy" gorm:"-"`
	FilterReasons []string `json:"filterReasons" gorm:"-"`
	AuditNotes    []string `json:"auditNotes" gorm:"-"`
	IsStale       bool     `json:"isStale"`
}

// spiderAuditCounts 承接「抓取审计」计数 SQL 的列值（字段与 SQL 别名 snake_case 一一对应）。
//
// 不能把 Raw().Scan 直接扫进 SpiderAuditItem：GORM 的 DB.Scan → ScanRows 走 ScanInitialized 模式，
// 对 struct 目标会先 reflect.Zero 整体清零再写列值（gorm.io/gorm@v1.31.1 scan.go:351-355），
// 导致事先填好的 Platform/Username/Status/Last*At/Last*Count/CountPolicy 全部被清空
// （BUG-01 / docs/18 C-03 线上现象：平台名、状态、最近成功时间、本次抓取均为空，countPolicy=null）。
// 因此计数先落到本临时结构，再逐字段合并回审计行。
type spiderAuditCounts struct {
	RawSubmitCount         int64 `gorm:"column:raw_submit_count"`
	DistinctSubmitCount    int64 `gorm:"column:distinct_submit_count"`
	AcceptedSubmitCount    int64 `gorm:"column:accepted_submit_count"`
	DistinctAcCount        int64 `gorm:"column:distinct_ac_count"`
	InvalidRowCount        int64 `gorm:"column:invalid_row_count"`
	FilteredDuplicateCount int64 `gorm:"column:filtered_duplicate_count"`
}

// applySpiderAuditCounts 只覆盖审计行的 6 个计数字段；平台/用户名/状态/时间/本次抓取/统计口径保持原值。
func applySpiderAuditCounts(audit *SpiderAuditItem, counts spiderAuditCounts) {
	if audit == nil {
		return
	}
	audit.RawSubmitCount = counts.RawSubmitCount
	audit.DistinctSubmitCount = counts.DistinctSubmitCount
	audit.AcceptedSubmitCount = counts.AcceptedSubmitCount
	audit.DistinctAcCount = counts.DistinctAcCount
	audit.InvalidRowCount = counts.InvalidRowCount
	audit.FilteredDuplicateCount = counts.FilteredDuplicateCount
}

type SpiderAuditResponse struct {
	Code              int64             `json:"code"`
	Message           string            `json:"message"`
	UserID            int64             `json:"userId"`
	StaleAfterSeconds int64             `json:"staleAfterSeconds"`
	Data              []SpiderAuditItem `json:"data"`
}

type CacheKeyInfo struct {
	Key    string `json:"key"`
	Exists bool   `json:"exists"`
	TTL    int64  `json:"ttl"`
}

type CacheStatusResponse struct {
	Code      int64          `json:"code"`
	Message   string         `json:"message"`
	UserID    int64          `json:"userId"`
	Keys      []CacheKeyInfo `json:"keys"`
	Generated int64          `json:"generatedAt"`
}

type CacheClearResponse struct {
	Code        int64  `json:"code"`
	Message     string `json:"message"`
	UserID      int64  `json:"userId"`
	DeletedKeys int64  `json:"deletedKeys"`
}

type OperationLogItem struct {
	ID           uint            `json:"id"`
	Service      string          `json:"service"`
	OperatorID   int64           `json:"operatorId"`
	OperatorRole int             `json:"operatorRole"`
	Action       string          `json:"action"`
	TargetType   string          `json:"targetType"`
	TargetID     int64           `json:"targetId"`
	Detail       json.RawMessage `json:"detail"`
	CreatedAt    int64           `json:"createdAt"`
}

type OperationLogResponse struct {
	Code    int64              `json:"code"`
	Message string             `json:"message"`
	Data    []OperationLogItem `json:"data"`
	Total   int64              `json:"total"`
}

type FeatureSnapshotResponse struct {
	Code        int64           `json:"code"`
	Message     string          `json:"message"`
	UserID      int64           `json:"userId"`
	Kind        string          `json:"kind"`
	SourceHash  string          `json:"sourceHash"`
	Payload     json.RawMessage `json:"payload"`
	Exists      bool            `json:"exists"`
	Stale       bool            `json:"stale"`
	GeneratedAt int64           `json:"generatedAt"`
}

type SaveFeatureSnapshotRequest struct {
	UserID     int64           `json:"userId"`
	Kind       string          `json:"kind"`
	SourceHash string          `json:"sourceHash"`
	Payload    json.RawMessage `json:"payload"`
}

type AchievementGlobalRate struct {
	Unlocked int64   `json:"unlocked"`
	Total    int64   `json:"total"`
	Rate     float64 `json:"rate"`
}

type AchievementGlobalSnapshot struct {
	Code             int64                            `json:"code"`
	Message          string                           `json:"message"`
	Rates            map[string]AchievementGlobalRate `json:"rates"`
	NightPercentiles map[int64]float64                `json:"nightPercentiles"`
	SiteContexts     map[int64]map[string]any         `json:"siteContexts"`
	GeneratedAt      int64                            `json:"generatedAt"`
}

const statisticAcSQL = "verdict = 'AC'"
const statisticProblemKeySQL = "platform || '|' || problem_key"
const statisticStaleAfter = 24 * time.Hour
const achievementGlobalSnapshotTTL = 30 * time.Minute

// leetcodePlatformName 是力扣在全站统一使用的标准平台名（仅支持中国站 leetcode.cn）。
const leetcodePlatformName = "LeetCode"

// PlatformDetail mode="ac" 的读取口径：以 user_solved_problems 物化表（v1 只存首次 AC 时间）为骨架，
// 逐题 AC 次数/总提交次数从 submit_logs 精确回查（对外 JSON 字段 acceptedSubmits/totalSubmits 语义不变）：
//   - 骨架命中 idx_solved_user_plat_first_ac (user_id, platform, first_ac_time DESC)；
//   - 单页最多 100 题，逐题按 (user_id, platform, problem_key) 索引点查，不会全表聚合。
const platformSolvedCountSQL = `SELECT COUNT(*) FROM user_solved_problems WHERE user_id = ? AND platform = ?`
const platformSolvedListSQL = `SELECT s.problem_key, s.problem_name AS problem, s.first_ac_time,
	COUNT(sl.submit_id) FILTER (WHERE sl.verdict = 'AC') AS accepted_submits,
	COUNT(sl.submit_id) AS total_submits
FROM user_solved_problems s
LEFT JOIN submit_logs sl
  ON sl.user_id = s.user_id AND sl.platform = s.platform AND sl.problem_key = s.problem_key
WHERE s.user_id = ? AND s.platform = ?
GROUP BY s.problem_key, s.problem_name, s.first_ac_time
ORDER BY s.first_ac_time DESC, s.problem_key ASC
OFFSET ? LIMIT ?`

// achievementUniqueAcMinuteSQL 统计「独享 AC 分钟」用户：某分钟全站只有 1 个用户提交且为 AC。
// 纯 SQL 聚合只返回按用户汇总的行；原实现把每条 AC 提交的 (user_id, minute) 全部拉进 Go 内存再分组，
// 全站数据量增长后直接 OOM（API-09 / API-04）。
const achievementUniqueAcMinuteSQL = `
SELECT user_id, COUNT(*) AS unique_minutes
FROM (
	SELECT DATE_TRUNC('minute', time) AS minute, MIN(user_id) AS user_id
	FROM submit_logs
	WHERE verdict = 'AC' AND platform <> 'LeetCode'
	GROUP BY DATE_TRUNC('minute', time)
	HAVING COUNT(DISTINCT user_id) = 1
) t
GROUP BY user_id`

// achievementGlobalSnapshotGroup 合并并发的全站成就快照构建：并发首请求只让一个协程扫库，
// 其余复用结果，避免刷成就页时同时触发多次全站聚合（API-09 / OOM 防护）。
var achievementGlobalSnapshotGroup singleflight.Group

const featureSnapshotRetention = 30 * 24 * time.Hour
const featureSnapshotCleanupInterval = time.Hour
const featureSnapshotMaxRows = int64(5000)
const featureSnapshotKeepRows = int64(3000)

var featureSnapshotCleanupMu sync.Mutex
var featureSnapshotLastCleanup time.Time

func (s *StatisticService) cleanupExpiredFeatureSnapshots(ctx context.Context) {
	now := time.Now()
	featureSnapshotCleanupMu.Lock()
	if now.Sub(featureSnapshotLastCleanup) < featureSnapshotCleanupInterval {
		featureSnapshotCleanupMu.Unlock()
		return
	}
	featureSnapshotLastCleanup = now
	featureSnapshotCleanupMu.Unlock()

	cutoff := now.Add(-featureSnapshotRetention)
	expiredResult := s.data.DB.
		Where("user_id > 0 AND kind IN ? AND generated_at < ?", []string{"weekly_report", "achievement"}, cutoff).
		Delete(&model.FeatureSnapshot{})
	deletedExpired := expiredResult.RowsAffected

	var totalRows int64
	if err := s.data.DB.Model(&model.FeatureSnapshot{}).
		Where("user_id > 0 AND kind IN ?", []string{"weekly_report", "achievement"}).
		Count(&totalRows).Error; err != nil {
		return
	}

	deletedOverflow := int64(0)
	if totalRows > featureSnapshotMaxRows {
		overflow := totalRows - featureSnapshotKeepRows
		if overflow > 0 {
			var ids []uint
			if err := s.data.DB.Model(&model.FeatureSnapshot{}).
				Where("user_id > 0 AND kind IN ?", []string{"weekly_report", "achievement"}).
				Order("generated_at ASC").
				Limit(int(overflow)).
				Pluck("id", &ids).Error; err == nil && len(ids) > 0 {
				result := s.data.DB.Where("id IN ?", ids).Delete(&model.FeatureSnapshot{})
				deletedOverflow = result.RowsAffected
			}
		}
	}

	if deletedExpired > 0 || deletedOverflow > 0 {
		recordCoreOperation(ctx, s.data.DB, "snapshot.cleanup", "feature_snapshot", 0, map[string]any{
			"retentionDays":   int(featureSnapshotRetention.Hours() / 24),
			"maxRows":         featureSnapshotMaxRows,
			"keepRows":        featureSnapshotKeepRows,
			"deletedExpired":  deletedExpired,
			"deletedOverflow": deletedOverflow,
		})
	}
}

func (s *StatisticService) Explanation() StatisticExplanation {
	return StatisticExplanation{
		Code:    0,
		Message: "获取统计口径说明成功",
		Title:   "统计口径说明",
		Summary: "本站统计基于抓取到的提交日志做统一去重，和各 OJ 个人主页展示口径可能存在差异。",
		Bullets: []string{
			"AC 数按 platform + problem key 去重；problem 为空时回退 submit_id。",
			"力扣（中国站 leetcode.cn）基于公开免登接口获取生涯总提交/总过题与近一年日历（独立汇总表存储，不造假流水行），题目明细与动态仅展示已抓到的近期真实通过记录。",
			"洛谷会保留 record/list 中的全部记录，包括 U/T/SP 等题目，因此可能高于洛谷主页公开题库口径。",
			"Codeforces 基于 user.status API，题目标识包含 contestId/index/name，可能与主页 Problems solved 的内部口径略有差异。",
			"更新 OJ 数据、重爬队列和缓存刷新过程中，短时间内可能看到数字变化。",
			"平台明细页可以查看每条提交是否计入 AC、problem key 和去重后的题目列表。",
			"大型账号会分批写入提交日志，抓取任务未完成前统计可能短暂低于 OJ 主页。",
		},
		Generated: time.Now().Unix(),
	}
}

func problemDistinctExpr() string {
	return "problem_key"
}

// statisticCountPolicy 生成平台明细/抓取审计的统计口径说明。
// recentLogsSource 只对力扣生效（取自 user_platform_stats.recent_logs_source），
// 用于区分「最近 30 条全状态」/「兜底 15 条 AC」/「尚未同步」三种口径（docs/11 §二 P1#4）；
// 其他平台保持原文案，传入值不影响展示。
func statisticCountPolicy(platform, recentLogsSource string) []string {
	policy := []string{
		"原始提交：数据库中保留的该平台提交记录总数。",
		"去重提交：按 problem key 去重后的提交题目数。",
		"AC 提交：归一化 verdict = AC 的提交次数（各平台原始状态见 raw_status）。",
		"去重 AC：最终展示 AC 数，按 platform + problem key 去重。",
		"problem key：优先使用题目标识，缺失时回退 submit_id；跨平台同名题不合并。",
	}
	switch strings.ToLower(platform) {
	case "luogu":
		policy = append(policy, "洛谷保留抓到的全部记录，可能包含 U/T/SP 等主页统计不展示的题目。")
	case "codeforces":
		policy = append(policy, "Codeforces 基于 user.status API，题目标识由 contestId/index/name 归一化生成。")
	case "nowcoder":
		policy = append(policy, "牛客按提交记录中的题目标识去重，可能与主页不同 tab 的展示口径不同。")
	case "leetcode":
		policy = append(policy, leetcodePolicyNotes(recentLogsSource)...)
	}
	return policy
}

// leetcodePolicyNotes 按最近明细的实际数据源生成力扣口径说明，
// 避免降级到 15 条纯 AC 兜底接口时仍误称「最近 30 条全状态提交」。
func leetcodePolicyNotes(recentLogsSource string) []string {
	switch strings.ToLower(strings.TrimSpace(recentLogsSource)) {
	case spiderpkg.RecentLogsSourceRecentSubmissions:
		return []string{
			"力扣（仅支持中国站 leetcode.cn）生涯总提交、AC 提交、去重 AC 取自公开接口的生涯总数；接口每次公开最近 30 条提交（含 AC/WA/TLE 等），列表仅展示本站已累计抓到的真实题目/提交，不造假行。",
		}
	case spiderpkg.RecentLogsSourceRecentAC:
		return []string{
			"力扣（仅支持中国站 leetcode.cn）生涯总提交、AC 提交、去重 AC 取自公开接口的生涯总数；最近一次抓取已触发兜底接口（仅返回最近 15 条 AC），列表仅展示本站已累计抓到的真实题目/提交。",
		}
	default:
		return []string{
			"力扣（仅支持中国站 leetcode.cn）公开接口仅提供生涯汇总与最近提交明细，不提供全历史流水；列表仅展示本站已累计抓到的真实题目/提交，不造假行。",
		}
	}
}

func auditReason(row model.SubmitLog) string {
	problem := strings.TrimSpace(row.ProblemName)
	submitID := strings.TrimSpace(row.SubmitID)
	if submitID == "" {
		return "提交 ID 缺失，审计中视为异常记录。"
	}
	keySource := "题目标识"
	if problem == "" {
		keySource = "submit_id 回退"
	}
	if isAcceptedVerdict(row.Verdict) {
		return fmt.Sprintf("AC 状态，进入 AC 候选；最终按 %s 去重。", keySource)
	}
	return fmt.Sprintf("非 AC 状态，仅计入原始提交和提交题，AC 统计不计入；problem key 来源：%s。", keySource)
}

func auditNotes(platform, recentLogsSource string, audit SpiderAuditItem) []string {
	notes := []string{
		fmt.Sprintf("库内原始提交 %d 条，去重提交题 %d 个。", audit.RawSubmitCount, audit.DistinctSubmitCount),
		fmt.Sprintf("AC 提交 %d 条，最终去重 AC %d 题。", audit.AcceptedSubmitCount, audit.DistinctAcCount),
	}
	if audit.LastStartedAt > 0 {
		notes = append(notes, fmt.Sprintf("最近一次抓取有效写入 %d 条（v1 起 skipped/raw 无独立数据源，按写入条数近似展示）。", audit.LastFetchedCount))
	}
	if audit.FilteredDuplicateCount > 0 {
		notes = append(notes, fmt.Sprintf("库内有 %d 条重复提交记录会在题目维度统计时被去重。", audit.FilteredDuplicateCount))
	}
	if audit.InvalidRowCount > 0 {
		notes = append(notes, fmt.Sprintf("检测到 %d 条提交 ID 或时间异常记录，需要优先排查爬虫返回。", audit.InvalidRowCount))
	}
	if audit.IsStale {
		notes = append(notes, "最近成功同步已超过 24 小时，数字可能不是最新。")
	}
	if audit.LastError != "" {
		notes = append(notes, "最近一次抓取失败原因已记录，可结合抓取任务日志排查。")
	}
	switch strings.ToLower(platform) {
	case "luogu":
		notes = append(notes, "洛谷主页通过数和本站可能不同：主页可能隐藏部分题库/远程题/不可见记录，本站以抓取到的提交日志为准。")
	case "codeforces":
		notes = append(notes, "Codeforces 主页 solved 口径可能包含 problemset/gym/历史可见性差异；本站以 user.status API 返回并成功写入的记录为准。")
	case "nowcoder":
		notes = append(notes, "牛客主页不同栏目可能分别展示练习、比赛或题单数据；本站统一按提交日志题目标识去重。")
	case "qoj":
		notes = append(notes, "QOJ 部分题目来源和比赛可见性会影响主页展示；本站保留抓取到的提交记录。")
	case "atcoder":
		notes = append(notes, "AtCoder 以提交记录题目标识去重，历史 contest 归档和主页统计展示可能存在时间差。")
	case "leetcode":
		notes = append(notes, leetcodeAuditNotes(recentLogsSource)...)
	}
	return notes
}

// leetcodeAuditNotes 按最近明细实际来源生成抓取审计说明（B4），
// 与 statisticCountPolicy 同步区分「30 条全状态」/「兜底 15 条 AC」/「尚未同步」。
func leetcodeAuditNotes(recentLogsSource string) []string {
	switch strings.ToLower(strings.TrimSpace(recentLogsSource)) {
	case spiderpkg.RecentLogsSourceRecentSubmissions:
		return []string{"力扣总提交/AC 提交/去重 AC 取自中国站公开接口的生涯总数；接口每次只公开最近 30 条提交（含 AC/WA/TLE 等），库内流水仅保存本站已累计抓到的真实记录，不含合成假行。"}
	case spiderpkg.RecentLogsSourceRecentAC:
		return []string{"力扣总提交/AC 提交/去重 AC 取自公开接口的生涯总数；最近一次抓取已触发兜底接口（仅返回最近 15 条 AC），库内流水仅保存本站已累计抓到的真实记录。"}
	default:
		return []string{"力扣公开接口仅提供生涯汇总与最近提交明细，不提供全历史流水；库内流水仅保存本站已累计抓到的真实记录，不含合成假行。"}
	}
}

func (s *StatisticService) PlatformDetail(ctx context.Context, userId int64, platform string, mode string, page int64, pageSize int64) (*StatisticPlatformDetail, error) {
	if userId <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	// SEC-12：平台明细涉及用户提交记录，必须校验本人或教练/管理员。
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(userId) {
		return nil, errors.Forbidden("权限错误", "无权查看该用户平台统计明细")
	}
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return nil, errors.BadRequest("参数错误", "platform不能为空")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 30
	}
	if mode == "" {
		mode = "ac"
	}

	summary := StatisticPlatformSummary{}
	summarySQL := fmt.Sprintf(`
		SELECT
			COUNT(*) AS raw_submits,
			COUNT(CASE WHEN %s THEN 1 END) AS accepted_submits,
			COUNT(DISTINCT %s) AS distinct_submitted,
			COUNT(DISTINCT CASE WHEN %s THEN %s END) AS distinct_ac,
			GREATEST(COUNT(*) - COUNT(DISTINCT %s), 0) AS filtered_duplicate,
			COUNT(CASE WHEN BTRIM(submit_id) = '' OR time IS NULL THEN 1 END) AS filtered_invalid
		FROM submit_logs
		WHERE user_id = ? AND platform = ?
	`, statisticAcSQL, problemDistinctExpr(), statisticAcSQL, problemDistinctExpr(), problemDistinctExpr())
	if err := s.data.DB.Raw(summarySQL, userId, platform).Scan(&summary).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.PlatformDetail.summary", err)
	}
	// 力扣零假行口径（docs/11 §二 P1#4）：只用 user_platform_stats 覆盖 3 个官方生涯精确值，
	// 去重提交题/去重过滤保持真实 submit_logs 已抓值，绝不填推算上下限；
	// 下方题目列表只列 user_solved_problems 中的真实已抓题目，绝不出现假题名。
	recentLogsSource := ""
	if strings.EqualFold(platform, leetcodePlatformName) {
		ups, found, err := s.loadUserPlatformStats(userId, leetcodePlatformName)
		if err != nil {
			return nil, err
		}
		if found {
			mergeLeetCodePlatformDetail(&summary, ups)
			recentLogsSource = ups.RecentLogsSource
		}
	}

	resp := &StatisticPlatformDetail{
		Code:     0,
		Message:  "获取平台统计明细成功",
		UserID:   userId,
		Platform: platform,
		Mode:     mode,
		Page:     page,
		PageSize: pageSize,
		Summary:  summary,
		Policy:   statisticCountPolicy(platform, recentLogsSource),
	}

	if mode == "submit" {
		query := s.data.DB.Model(&model.SubmitLog{}).Where("user_id = ? AND platform = ?", userId, platform)
		if err := query.Count(&resp.Total).Error; err != nil {
			return nil, internalError("查询失败", "StatisticService.PlatformDetail.count", err)
		}
		var rows []model.SubmitLog
		if err := query.Order("time DESC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&rows).Error; err != nil {
			return nil, internalError("查询失败", "StatisticService.PlatformDetail.records", err)
		}
		resp.Records = make([]StatisticDetailRecord, 0, len(rows))
		for _, row := range rows {
			resp.Records = append(resp.Records, statisticDetailRecord(row))
		}
		return resp, nil
	}

	// 以 user_solved_problems（v1 精简表）为骨架，逐题计数从 submit_logs 精确回查：
	// 对外 JSON 字段 acceptedSubmits/totalSubmits 语义保持不变。
	if err := s.data.DB.Raw(platformSolvedCountSQL, userId, platform).Scan(&resp.Total).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.PlatformDetail.ac_count", err)
	}
	type problemRow struct {
		ProblemKey      string
		ProblemName     string
		FirstAcTime     time.Time
		AcceptedSubmits int64
		TotalSubmits    int64
	}
	var rows []problemRow
	if err := s.data.DB.Raw(platformSolvedListSQL, userId, platform, (page-1)*pageSize, pageSize).Scan(&rows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.PlatformDetail.problems", err)
	}
	resp.Problems = make([]StatisticProblemRecord, 0, len(rows))
	for _, row := range rows {
		resp.Problems = append(resp.Problems, StatisticProblemRecord{
			ProblemKey:      platform + "|" + row.ProblemKey,
			Problem:         row.ProblemName,
			FirstAcAt:       row.FirstAcTime.Unix(),
			AcceptedSubmits: row.AcceptedSubmits,
			TotalSubmits:    row.TotalSubmits,
		})
	}
	return resp, nil
}

// statisticDetailRecord 把 v1 表行映射为平台明细记录。
// 对外 JSON 字段名保持 problem/contest/lang（含义不变），只把 DB 列名变化挡在映射层。
func statisticDetailRecord(row model.SubmitLog) StatisticDetailRecord {
	return StatisticDetailRecord{
		ID:           row.ID,
		SubmitID:     row.SubmitID,
		Platform:     row.Platform,
		Problem:      row.ProblemName,
		ProblemKey:   row.Platform + "|" + row.ProblemKey,
		Contest:      row.ContestID,
		Lang:         row.Language,
		Status:       row.Verdict,
		Time:         row.Time.Unix(),
		IncludedInAc: isAcceptedVerdict(row.Verdict),
		AuditReason:  auditReason(row),
	}
}

// loadUserPlatformStats 读取用户某平台的生涯汇总行：尚未同步返回 (nil, false, nil)，
// 真实查询失败返回内部错误，不再静默吞掉（B3/B4 读取链路统一入口）。
func (s *StatisticService) loadUserPlatformStats(userId int64, platform string) (*model.UserPlatformStats, bool, error) {
	var ups model.UserPlatformStats
	err := s.data.DB.Where("user_id = ? AND platform = ?", userId, platform).First(&ups).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, internalError("查询失败", "StatisticService.loadUserPlatformStats", err)
	}
	return &ups, true, nil
}

// mergeLeetCodePlatformDetail 用力扣官方 3 个生涯精确值覆盖平台明细汇总（取与库内已抓值的较大者，防缩水）。
// DistinctSubmitted / FilteredDuplicate 保持真实 submit_logs 口径，不伪造推算值。
func mergeLeetCodePlatformDetail(summary *StatisticPlatformSummary, ups *model.UserPlatformStats) {
	if summary == nil || ups == nil {
		return
	}
	if totalSubmits := int64(ups.TotalSubmits); totalSubmits > summary.RawSubmits {
		summary.RawSubmits = totalSubmits
	}
	if acSubmits := int64(ups.AcSubmits); acSubmits > summary.AcceptedSubmits {
		summary.AcceptedSubmits = acSubmits
	}
	if totalAc := int64(ups.TotalAc); totalAc > summary.DistinctAc {
		summary.DistinctAc = totalAc
	}
}

// mergeLeetCodeSpiderAudit 同上，用于抓取审计的 3 个生涯计数（docs/11 §二 P1#4）。
func mergeLeetCodeSpiderAudit(audit *SpiderAuditItem, ups *model.UserPlatformStats) {
	if audit == nil || ups == nil {
		return
	}
	if totalSubmits := int64(ups.TotalSubmits); totalSubmits > audit.RawSubmitCount {
		audit.RawSubmitCount = totalSubmits
	}
	if acSubmits := int64(ups.AcSubmits); acSubmits > audit.AcceptedSubmitCount {
		audit.AcceptedSubmitCount = acSubmits
	}
	if totalAc := int64(ups.TotalAc); totalAc > audit.DistinctAcCount {
		audit.DistinctAcCount = totalAc
	}
}

// isAcceptedVerdict 判断归一化后的 verdict 是否为 AC，不再依赖平台原始文本。
func isAcceptedVerdict(verdict string) bool {
	return strings.EqualFold(strings.TrimSpace(verdict), "AC")
}

func (s *StatisticService) SpiderAudit(ctx context.Context, userId int64) (*SpiderAuditResponse, error) {
	if userId <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(userId) {
		return nil, errors.Forbidden("权限错误", "无权查看该用户抓取审计")
	}
	var platforms []model.Platform
	if err := s.data.DB.Where("user_id = ?", userId).Find(&platforms).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.SpiderAudit.platforms", err)
	}
	var statuses []model.SpiderSyncStatus
	if err := s.data.DB.Where("user_id = ?", userId).Find(&statuses).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.SpiderAudit.statuses", err)
	}
	statusByPlatform := make(map[string]model.SpiderSyncStatus, len(statuses))
	for _, item := range statuses {
		statusByPlatform[item.Platform] = item
	}
	now := time.Now()
	data := make([]SpiderAuditItem, 0, len(platforms))
	for _, platform := range platforms {
		item := statusByPlatform[platform.Platform]
		// 力扣先读官方生涯汇总行：查询真实失败直接报错，不静默回落到采样值（B4）。
		recentLogsSource := ""
		var leetcodeStats *model.UserPlatformStats
		if strings.EqualFold(platform.Platform, leetcodePlatformName) {
			ups, found, err := s.loadUserPlatformStats(userId, leetcodePlatformName)
			if err != nil {
				return nil, err
			}
			if found {
				leetcodeStats = ups
				recentLogsSource = ups.RecentLogsSource
			}
		}
		audit := SpiderAuditItem{
			Platform:       platform.Platform,
			Username:       platform.Username,
			Status:         "never",
			LastStartedAt:  toUnix(item.LastStartedAt),
			LastFinishedAt: toUnix(item.LastFinishedAt),
			LastSuccessAt:  toUnix(item.LastSuccessAt),
			// v1 同步状态表已无 skipped 计数列：skipped 无独立数据源，
			// 对外字段保留但恒 0，lastRawFetchedCount 以 lastFetchedCount 近似（前端 System.vue 有展示）。
			LastRawFetchedCount: item.LastFetchedCount,
			LastFetchedCount:    item.LastFetchedCount,
			LastSkippedCount:    0,
			LastError:           item.LastError,
			CountPolicy:         statisticCountPolicy(platform.Platform, recentLogsSource),
		}
		if item.Status != "" {
			audit.Status = externalSyncStatusText(item.Status)
		}
		if item.LastSuccessAt == nil || now.Sub(*item.LastSuccessAt) > statisticStaleAfter {
			audit.IsStale = true
		}
		countSQL := fmt.Sprintf(`
			SELECT
				COUNT(*) AS raw_submit_count,
				COUNT(DISTINCT %s) AS distinct_submit_count,
				COUNT(CASE WHEN %s THEN 1 END) AS accepted_submit_count,
				COUNT(DISTINCT CASE WHEN %s THEN %s END) AS distinct_ac_count,
				COUNT(CASE WHEN BTRIM(submit_id) = '' OR time IS NULL THEN 1 END) AS invalid_row_count,
				GREATEST(COUNT(*) - COUNT(DISTINCT %s), 0) AS filtered_duplicate_count
			FROM submit_logs
			WHERE user_id = ? AND platform = ?
		`, problemDistinctExpr(), statisticAcSQL, statisticAcSQL, problemDistinctExpr(), problemDistinctExpr())
		var counts spiderAuditCounts
		if err := s.data.DB.Raw(countSQL, userId, platform.Platform).Scan(&counts).Error; err != nil {
			return nil, internalError("查询失败", "StatisticService.SpiderAudit.counts", err)
		}
		applySpiderAuditCounts(&audit, counts)
		if leetcodeStats != nil {
			mergeLeetCodeSpiderAudit(&audit, leetcodeStats)
		}
		audit.FilteredAbnormalCount = audit.InvalidRowCount + audit.LastSkippedCount
		audit.FilterReasons = []string{
			"重复提交：同一 problem key 的多次提交只在 AC/提交题维度计为 1。",
			"异常记录：submit_id 或时间缺失的记录会标记为异常，需结合最近错误排查。",
			"非 AC 提交：保留在提交记录中，但不会进入最终 AC 数。",
		}
		audit.AuditNotes = auditNotes(platform.Platform, recentLogsSource, audit)
		data = append(data, audit)
	}
	return &SpiderAuditResponse{
		Code:              0,
		Message:           "获取抓取审计成功",
		UserID:            userId,
		StaleAfterSeconds: int64(statisticStaleAfter.Seconds()),
		Data:              data,
	}, nil
}

// statisticCacheKeys 管理端缓存诊断/清理的精确 key（CacheStatus / ClearCache 共用）。
//
// 口径（3 批 API-02 收口）：
//   - 只列"仍由本进程读写"的确定 key（周期统计/平台周期/提交列表/比赛列表/最近提交时间，含全站视图）；
//   - 已下线的 core:submit_log:detail:* 与 core:contest_log:detail:*（F3 随 SpiderDal detail 缓存删除）
//     不再出现在任何统计/清理口径里，避免对不存在的前缀做无意义 SCAN。
func statisticCacheKeys(userId int64) []string {
	keys := []string{
		fmt.Sprintf("statistic:period:%d", userId),
		fmt.Sprintf("statistic:platform-period:%d", userId),
		fmt.Sprintf("core:submit_log:user:%d", userId),
		fmt.Sprintf("core:contest_log:user:%d", userId),
		fmt.Sprintf("user:%d:lastSubmitTime", userId),
		// 全站聚合视图：任意用户数据变化都会影响，管理端清理时一并失效。
		"statistic:period:-1",
		"statistic:platform-period:-1",
		"core:submit_log:user:-1",
		"user:-1:lastSubmitTime",
	}
	return uniqueCacheKeys(keys)
}

// uniqueCacheKeys 去重（userId=-1 时用户级 key 与全站 key 会重合，避免状态页出现重复行）。
func uniqueCacheKeys(keys []string) []string {
	seen := make(map[string]struct{}, len(keys))
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	return result
}

// statisticUserCachePrefixes 仍有效的用户级模糊 key：热力图按日期区间与 AC 开关拼 key，无法穷举，
//
//	只能对"本用户"前缀做有限 SCAN；不做全站扫描（API-02）。
func statisticUserCachePrefixes(userId int64) []string {
	return []string{fmt.Sprintf("statistic:heatmap:%d:*", userId)}
}

// statisticGlobalCachePrefixes 全站共享缓存前缀（热力图全站视图、批量排行榜）：
//
//	管理端"清缓存"时一并失效；状态诊断端点不扫描，避免诊断请求本身产生跨用户扫描。
func statisticGlobalCachePrefixes() []string {
	return []string{
		"statistic:heatmap:0:*",
		"statistic:ranking:v1:*",
		// B5：排行榜缓存 key 收敛为 statistic:ranking:v2:<mode>:<scope>（不含分页），
		// 班级详情/班级团队各自 60s 缓存，管理端清缓存时一并失效。
		"statistic:ranking:v2:*",
		// C2：排行榜 key 升级为 statistic:ranking:v3:<mode>:<sort>:<scope>（含 sort；class 行去 term），
		// 管理端清缓存必须同步覆盖 v3 前缀，否则会漏清 life/week 两份缓存。
		"statistic:ranking:v3:*",
		"statistic:class-detail:v1:*",
		"statistic:class-teams:v1:*",
	}
}

// statisticLegacyCachePrefixes 已无写入方、仅可能残留无 TTL 历史 key 的前缀：
//
//	F3 已下线比赛 ZSet 缓存（SetContestCache 删除），这些历史 key 没有 TTL，只由管理端
//	"清缓存"顺手回收；CacheStatus 不再统计它们（避免把不存在的前缀算进状态口径）。
func statisticLegacyCachePrefixes(userId int64) []string {
	return []string{fmt.Sprintf("core:contest_log:user:%d:*", userId)}
}

func (s *StatisticService) CacheStatus(ctx context.Context, userId int64) (*CacheStatusResponse, error) {
	if userId <= 0 {
		userId = -1
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsCoachOrAdmin() {
		return nil, errors.Forbidden("权限错误", "无权查看缓存状态")
	}
	keys := statisticCacheKeys(userId)
	result := make([]CacheKeyInfo, 0, len(keys)+8)
	for _, key := range keys {
		result = append(result, s.cacheKeyInfo(ctx, key))
	}
	// 只统计仍有效的用户级前缀（热力图）；全站/遗留前缀不进状态口径。
	s.appendCachePrefixStatus(ctx, statisticUserCachePrefixes(userId), &result, 30)
	return &CacheStatusResponse{
		Code:      0,
		Message:   "获取缓存状态成功",
		UserID:    userId,
		Keys:      result,
		Generated: time.Now().Unix(),
	}, nil
}

// cacheKeyInfo 读取单个 key 的存在性与剩余 TTL。
func (s *StatisticService) cacheKeyInfo(ctx context.Context, key string) CacheKeyInfo {
	ttl, err := s.data.RDB.TTL(ctx, key).Result()
	exists := err == nil && ttl != -2*time.Second
	return CacheKeyInfo{
		Key:    key,
		Exists: exists,
		TTL:    int64(ttl.Seconds()),
	}
}

// appendCachePrefixStatus 把给定前缀下的现存 key 追加到缓存状态列表（最多 limit 个，避免诊断慢查询）。
func (s *StatisticService) appendCachePrefixStatus(ctx context.Context, patterns []string, result *[]CacheKeyInfo, limit int) {
	for _, pattern := range patterns {
		iter := s.data.RDB.Scan(ctx, 0, pattern, 20).Iterator()
		for iter.Next(ctx) {
			*result = append(*result, s.cacheKeyInfo(ctx, iter.Val()))
			if len(*result) >= limit {
				return
			}
		}
		if err := iter.Err(); err != nil {
			log.Errorf("CacheStatus: scan pattern %s failed: %v", pattern, err)
		}
	}
}

// ClearCache 清理统计缓存：精确 key 直接 DEL，仍有效的有限前缀分批 UNLINK。
// 全站 SCAN 全库（旧 detail:* 前缀）已移除（API-02）；接口路径与返回结构保持不变。
func (s *StatisticService) ClearCache(ctx context.Context, userId int64) (*CacheClearResponse, error) {
	if userId <= 0 {
		userId = -1
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsCoachOrAdmin() {
		return nil, errors.Forbidden("权限错误", "无权清理统计缓存")
	}
	deleted := int64(0)
	keys, patterns := statisticCacheClearPlan(userId)
	if len(keys) > 0 {
		n, _ := s.data.RDB.Del(ctx, keys...).Result()
		deleted += n
	}
	for _, pattern := range patterns {
		deleted += s.deleteCachePrefix(ctx, pattern)
	}
	recordCoreOperation(ctx, s.data.DB, "statistic.clear_cache", "user", userId, map[string]any{
		"deletedKeys": deleted,
	})
	return &CacheClearResponse{
		Code:        0,
		Message:     "统计缓存已清理",
		UserID:      userId,
		DeletedKeys: deleted,
	}, nil
}

// statisticCacheClearPlan 管理端"清缓存"的执行清单：精确 key（DEL）+ 有限前缀（SCAN 后 UNLINK）。
// 前缀仅限本用户热力图、全站热力图/排行榜与已下线比赛 ZSet 的遗留 key，不含任何全库 detail 前缀。
func statisticCacheClearPlan(userId int64) (keys []string, prefixes []string) {
	keys = statisticCacheKeys(userId)
	prefixes = append(prefixes, statisticUserCachePrefixes(userId)...)
	prefixes = append(prefixes, statisticGlobalCachePrefixes()...)
	prefixes = append(prefixes, statisticLegacyCachePrefixes(userId)...)
	return keys, prefixes
}

// deleteCachePrefix 按给定有限前缀分批 UNLINK 现存 key（SCAN 只作用于该前缀，不做全库扫描）。
func (s *StatisticService) deleteCachePrefix(ctx context.Context, pattern string) int64 {
	deleted := int64(0)
	iter := s.data.RDB.Scan(ctx, 0, pattern, 200).Iterator()
	batch := make([]string, 0, 100)
	for iter.Next(ctx) {
		batch = append(batch, iter.Val())
		if len(batch) >= 100 {
			if n, err := s.data.RDB.Unlink(ctx, batch...).Result(); err == nil {
				deleted += n
			}
			batch = batch[:0]
		}
	}
	if len(batch) > 0 {
		if n, err := s.data.RDB.Unlink(ctx, batch...).Result(); err == nil {
			deleted += n
		}
	}
	if err := iter.Err(); err != nil {
		log.Errorf("ClearCache: scan pattern %s failed: %v", pattern, err)
	}
	return deleted
}

func operationDetailJSON(detail string) json.RawMessage {
	if strings.TrimSpace(detail) == "" {
		return json.RawMessage("{}")
	}
	if json.Valid([]byte(detail)) {
		return json.RawMessage(detail)
	}
	encoded, _ := json.Marshal(map[string]string{"raw": detail})
	return encoded
}

func (s *StatisticService) OperationLogs(ctx context.Context, page int64, pageSize int64, action string) (*OperationLogResponse, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsCoachOrAdmin() {
		return nil, errors.Forbidden("权限错误", "无权查看操作日志")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 30
	}
	// 单库合并后 operation_logs 由 user / core_data 共用，本接口只返回 core_data 模块的日志。
	query := s.data.DB.Model(&model.OperationLog{}).Where("service = ?", model.OperationLogServiceCoreData)
	if strings.TrimSpace(action) != "" {
		query = query.Where("action = ?", strings.TrimSpace(action))
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.OperationLogs.count", err)
	}
	var rows []model.OperationLog
	if err := query.Order("created_at DESC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&rows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.OperationLogs.rows", err)
	}
	items := make([]OperationLogItem, 0, len(rows))
	for _, row := range rows {
		// 库里 service 列存 "core_data"，对外 JSON 仍返回 "core-data"，保持前端既有格式不变。
		items = append(items, OperationLogItem{
			ID:           row.ID,
			Service:      "core-data",
			OperatorID:   row.OperatorID,
			OperatorRole: row.OperatorRole,
			Action:       row.Action,
			TargetType:   row.TargetType,
			TargetID:     row.TargetID,
			Detail:       operationDetailJSON(row.Detail),
			CreatedAt:    row.CreatedAt.Unix(),
		})
	}
	return &OperationLogResponse{Code: 0, Message: "获取操作日志成功", Data: items, Total: total}, nil
}

type achievementSnapshotPayload struct {
	Achievements []struct {
		Key      string `json:"key"`
		Unlocked bool   `json:"unlocked"`
	} `json:"achievements"`
}

type achievementUserMetric struct {
	UserID         int64
	TotalSubmit    int64
	AcceptedSubmit int64
	NightAcCount   int64
	TodaySubmit    int64
	TodayAc        int64
	MaxDailyWa     int64
	Hourly         [24]float64
}

func achievementPercentile(values []float64, value float64) float64 {
	if len(values) == 0 {
		return 0
	}
	less := 0
	for _, item := range values {
		if item < value {
			less++
		}
	}
	return (float64(less) / float64(len(values))) * 100
}

func achievementMedian(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	items := append([]float64(nil), values...)
	for i := 1; i < len(items); i++ {
		current := items[i]
		j := i - 1
		for j >= 0 && items[j] > current {
			items[j+1] = items[j]
			j--
		}
		items[j+1] = current
	}
	middle := len(items) / 2
	if len(items)%2 == 1 {
		return items[middle]
	}
	return (items[middle-1] + items[middle]) / 2
}

func achievementDistributionDistance(left [24]float64, right [24]float64) float64 {
	var sum float64
	for i := 0; i < 24; i++ {
		sum += math.Abs(left[i] - right[i])
	}
	return sum
}

// 全站成就聚合 SQL（docs/06 §5.1：全部显式 AT TIME ZONE 'Asia/Shanghai'，不依赖 DB 会话时区）。
//
// 力扣隔离（docs/11 §二 P1#3）：submit_logs 里力扣只有最近 30 条采样（降级时仅 15 条 AC），
// 既不能参与时段/当日/独享 AC 分钟等时序成就，也不能与 user_platform_stats 生涯数重复计数。
// 因此本组 SQL 全部排除 platform = 'LeetCode'；生涯总提交/AC 提交由下方
// achievementLeetCodeCareerSQL 读取官方生涯数后再合并。
const (
	achievementMetricsTotalSQL = `
		SELECT
			user_id,
			SUM(CASE WHEN platform <> 'LeetCode' THEN 1 ELSE 0 END) AS total_submit,
			SUM(CASE WHEN platform <> 'LeetCode' AND ` + statisticAcSQL + ` THEN 1 ELSE 0 END) AS accepted_submit,
			SUM(CASE WHEN platform <> 'LeetCode' AND ` + statisticAcSQL + ` AND EXTRACT(HOUR FROM time AT TIME ZONE 'Asia/Shanghai') >= 0 AND EXTRACT(HOUR FROM time AT TIME ZONE 'Asia/Shanghai') < 5 THEN 1 ELSE 0 END) AS night_ac_count,
			SUM(CASE WHEN platform <> 'LeetCode' AND DATE(time AT TIME ZONE 'Asia/Shanghai') = (NOW() AT TIME ZONE 'Asia/Shanghai')::date THEN 1 ELSE 0 END) AS today_submit,
			SUM(CASE WHEN platform <> 'LeetCode' AND DATE(time AT TIME ZONE 'Asia/Shanghai') = (NOW() AT TIME ZONE 'Asia/Shanghai')::date AND ` + statisticAcSQL + ` THEN 1 ELSE 0 END) AS today_ac
		FROM submit_logs
		GROUP BY user_id`
	achievementMetricsDailyWaSQL = `
		SELECT user_id, COUNT(*) AS count
		FROM submit_logs
		WHERE verdict = 'WA' AND platform <> 'LeetCode'
		GROUP BY user_id, DATE(time AT TIME ZONE 'Asia/Shanghai')`
	achievementMetricsHourlySQL = `
		SELECT user_id, EXTRACT(HOUR FROM time AT TIME ZONE 'Asia/Shanghai')::int AS hour, COUNT(*) AS count
		FROM submit_logs
		WHERE platform <> 'LeetCode'
		GROUP BY user_id, EXTRACT(HOUR FROM time AT TIME ZONE 'Asia/Shanghai')::int`
	// achievementLeetCodeCareerSQL 读取力扣官方生涯总提交/AC 提交次数：力扣从
	// userProfilePublicProfile.submissionProgress 一次 GraphQL 即可拿到，零额外请求。
	achievementLeetCodeCareerSQL = `
		SELECT user_id, total_submits, ac_submits
		FROM user_platform_stats
		WHERE platform = 'LeetCode'`
)

// achievementCareerRow 是 user_platform_stats 中力扣官方生涯汇总的读取行。
type achievementCareerRow struct {
	UserID       int64
	TotalSubmits int64
	AcSubmits    int64
}

// mergeLeetCodeCareerMetrics 把力扣官方生涯总提交/AC 提交叠加到成就指标上（docs/11 §二 P1#3）。
// submit_logs 中的力扣采样行已在聚合 SQL 中排除，不会重复计数；
// 只有力扣数据、没有任何 submit_logs 行的用户也要补出指标行，否则会被全站中位数/百分位漏掉。
func mergeLeetCodeCareerMetrics(metrics map[int64]*achievementUserMetric, rows []achievementCareerRow) {
	for _, row := range rows {
		metric := metrics[row.UserID]
		if metric == nil {
			metric = &achievementUserMetric{UserID: row.UserID}
			metrics[row.UserID] = metric
		}
		metric.TotalSubmit += row.TotalSubmits
		metric.AcceptedSubmit += row.AcSubmits
	}
}

func (s *StatisticService) achievementUserMetrics() (map[int64]*achievementUserMetric, error) {
	type metricRow struct {
		UserID         int64
		TotalSubmit    int64
		AcceptedSubmit int64
		NightAcCount   int64
		TodaySubmit    int64
		TodayAc        int64
	}
	var rows []metricRow
	if err := s.data.DB.Raw(achievementMetricsTotalSQL).Scan(&rows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.achievementUserMetrics.total", err)
	}
	metrics := make(map[int64]*achievementUserMetric, len(rows))
	for _, row := range rows {
		metrics[row.UserID] = &achievementUserMetric{
			UserID:         row.UserID,
			TotalSubmit:    row.TotalSubmit,
			AcceptedSubmit: row.AcceptedSubmit,
			NightAcCount:   row.NightAcCount,
			TodaySubmit:    row.TodaySubmit,
			TodayAc:        row.TodayAc,
		}
	}

	// 生涯总提交/AC 提交合并力扣官方生涯数（B3）：查询失败直接返回错误，
	// 不吞成 0 导致纯力扣号再次被算成「AC 率 100%」并拉歪全站中位数。
	var careerRows []achievementCareerRow
	if err := s.data.DB.Raw(achievementLeetCodeCareerSQL).Scan(&careerRows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.achievementUserMetrics.leetcode_career", err)
	}
	mergeLeetCodeCareerMetrics(metrics, careerRows)

	type dailyWaRow struct {
		UserID int64
		Count  int64
	}
	var dailyWaRows []dailyWaRow
	if err := s.data.DB.Raw(achievementMetricsDailyWaSQL).Scan(&dailyWaRows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.achievementUserMetrics.daily_wa", err)
	}
	for _, row := range dailyWaRows {
		if metric := metrics[row.UserID]; metric != nil && row.Count > metric.MaxDailyWa {
			metric.MaxDailyWa = row.Count
		}
	}

	type hourRow struct {
		UserID int64
		Hour   int
		Count  int64
	}
	var hourRows []hourRow
	if err := s.data.DB.Raw(achievementMetricsHourlySQL).Scan(&hourRows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.achievementUserMetrics.hourly", err)
	}
	hourTotals := map[int64]float64{}
	for _, row := range hourRows {
		hourTotals[row.UserID] += float64(row.Count)
	}
	for _, row := range hourRows {
		metric := metrics[row.UserID]
		total := hourTotals[row.UserID]
		if metric == nil || total <= 0 || row.Hour < 0 || row.Hour > 23 {
			continue
		}
		metric.Hourly[row.Hour] = float64(row.Count) / total
	}
	return metrics, nil
}

func (s *StatisticService) buildAchievementGlobalSnapshot() (*AchievementGlobalSnapshot, error) {
	var snapshots []model.FeatureSnapshot
	if err := s.data.DB.Where("kind = ? AND user_id > 0", "achievement").Find(&snapshots).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.buildAchievementGlobalSnapshot.snapshots", err)
	}
	counts := map[string]int64{}
	total := int64(0)
	for _, snapshot := range snapshots {
		var payload achievementSnapshotPayload
		if err := json.Unmarshal([]byte(snapshot.Payload), &payload); err != nil || len(payload.Achievements) == 0 {
			continue
		}
		total++
		for _, achievement := range payload.Achievements {
			if strings.TrimSpace(achievement.Key) == "" || !achievement.Unlocked {
				continue
			}
			counts[achievement.Key]++
		}
	}
	rates := make(map[string]AchievementGlobalRate, len(counts))
	for key, unlocked := range counts {
		rate := 0.0
		if total > 0 {
			rate = (float64(unlocked) / float64(total)) * 100
		}
		rates[key] = AchievementGlobalRate{Unlocked: unlocked, Total: total, Rate: rate}
	}

	metrics, err := s.achievementUserMetrics()
	if err != nil {
		return nil, err
	}
	totalSubmits := make([]float64, 0, len(metrics))
	acceptRates := make([]float64, 0, len(metrics))
	nightCounts := make([]float64, 0, len(metrics))
	todayLuckyRates := []float64{}
	averageHourly := [24]float64{}
	for _, metric := range metrics {
		totalSubmits = append(totalSubmits, float64(metric.TotalSubmit))
		acceptRate := 0.0
		if metric.TotalSubmit > 0 {
			acceptRate = (float64(metric.AcceptedSubmit) / float64(metric.TotalSubmit)) * 100
		}
		acceptRates = append(acceptRates, acceptRate)
		nightCounts = append(nightCounts, float64(metric.NightAcCount))
		if metric.TodaySubmit >= 10 {
			todayLuckyRates = append(todayLuckyRates, (float64(metric.TodayAc)/float64(metric.TodaySubmit))*100)
		}
		for i := 0; i < 24; i++ {
			averageHourly[i] += metric.Hourly[i] / math.Max(float64(len(metrics)), 1)
		}
	}
	medianSubmit := achievementMedian(totalSubmits)
	medianAcceptRate := achievementMedian(acceptRates)
	maxDailyWaLeader := int64(0)
	todaySubmitLeader := int64(0)
	for _, metric := range metrics {
		if metric.MaxDailyWa > maxDailyWaLeader {
			maxDailyWaLeader = metric.MaxDailyWa
		}
		if metric.TodaySubmit > todaySubmitLeader {
			todaySubmitLeader = metric.TodaySubmit
		}
	}

	// 独享 AC 分钟改为纯 SQL 聚合：只返回按用户汇总的行（O(用户数)），
	// 不再把每条 AC 提交的 (user_id, minute) 拉进 Go 内存（原实现全站数据量上来后 OOM）。
	type uniqueAcMinuteRow struct {
		UserID        int64
		UniqueMinutes int64
	}
	var uniqueAcMinuteRows []uniqueAcMinuteRow
	if err := s.data.DB.Raw(achievementUniqueAcMinuteSQL).Scan(&uniqueAcMinuteRows).Error; err != nil {
		return nil, internalError("查询失败", "StatisticService.buildAchievementGlobalSnapshot.minutes", err)
	}
	uniqueAcMinuteByUser := make(map[int64]bool, len(uniqueAcMinuteRows))
	for _, row := range uniqueAcMinuteRows {
		uniqueAcMinuteByUser[row.UserID] = row.UniqueMinutes > 0
	}

	offPeakScores := make([]float64, 0, len(metrics))
	offPeakByUser := map[int64]float64{}
	for _, metric := range metrics {
		score := achievementDistributionDistance(metric.Hourly, averageHourly)
		offPeakByUser[metric.UserID] = score
		offPeakScores = append(offPeakScores, score)
	}

	nightPercentiles := map[int64]float64{}
	siteContexts := map[int64]map[string]any{}
	for _, metric := range metrics {
		acceptRate := 0.0
		if metric.TotalSubmit > 0 {
			acceptRate = (float64(metric.AcceptedSubmit) / float64(metric.TotalSubmit)) * 100
		}
		todayAcRate := 0.0
		if metric.TodaySubmit > 0 {
			todayAcRate = (float64(metric.TodayAc) / float64(metric.TodaySubmit)) * 100
		}
		nightPercentile := achievementPercentile(nightCounts, float64(metric.NightAcCount))
		nightPercentiles[metric.UserID] = nightPercentile
		todayAcRatePercentile := 0.0
		if metric.TodaySubmit >= 10 {
			todayAcRatePercentile = achievementPercentile(todayLuckyRates, todayAcRate)
		}
		siteContexts[metric.UserID] = map[string]any{
			"totalSubmitPercentile": achievementPercentile(totalSubmits, float64(metric.TotalSubmit)),
			"acceptRatePercentile":  achievementPercentile(acceptRates, acceptRate),
			"medianSubmit":          medianSubmit,
			"medianAcceptRate":      medianAcceptRate,
			"uniqueAcMinute":        uniqueAcMinuteByUser[metric.UserID],
			"siteDailyWaLeader":     maxDailyWaLeader >= 20 && metric.MaxDailyWa == maxDailyWaLeader,
			"todaySubmitLeader":     todaySubmitLeader > 0 && metric.TodaySubmit == todaySubmitLeader,
			"todaySubmit":           metric.TodaySubmit,
			"todayAcRatePercentile": todayAcRatePercentile,
			"offPeakPercentile":     achievementPercentile(offPeakScores, offPeakByUser[metric.UserID]),
		}
	}
	return &AchievementGlobalSnapshot{
		Code:             0,
		Message:          "获取全站成就快照成功",
		Rates:            rates,
		NightPercentiles: nightPercentiles,
		SiteContexts:     siteContexts,
		GeneratedAt:      time.Now().Unix(),
	}, nil
}

// loadCachedAchievementGlobalSnapshot 读取仍在 TTL 内的全站成就快照；不存在或已过期返回 (nil, nil)。
func (s *StatisticService) loadCachedAchievementGlobalSnapshot(ctx context.Context) (*AchievementGlobalSnapshot, error) {
	var snapshot model.FeatureSnapshot
	err := s.data.DB.WithContext(ctx).Where("user_id = ? AND kind = ?", -1, "achievement_global").First(&snapshot).Error
	if err == nil && time.Since(snapshot.GeneratedAt) < achievementGlobalSnapshotTTL && json.Valid([]byte(snapshot.Payload)) {
		var payload AchievementGlobalSnapshot
		if json.Unmarshal([]byte(snapshot.Payload), &payload) == nil {
			payload.Code = 0
			payload.Message = "获取全站成就快照成功"
			return &payload, nil
		}
	}
	if err != nil && !stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, internalError("查询失败", "StatisticService.GetAchievementGlobalSnapshot.load", err)
	}
	return nil, nil
}

// GetAchievementGlobalSnapshot 获取全站成就快照（30 分钟落库缓存 + singleflight 合并并发构建）。
// 缓存未命中时只允许一个协程执行全站聚合，其余请求等待并复用同一结果，
// 避免并发刷成就页时同时触发多次全站全表扫描（API-09 / OOM 防护）。
func (s *StatisticService) GetAchievementGlobalSnapshot(ctx context.Context) (*AchievementGlobalSnapshot, error) {
	s.cleanupExpiredFeatureSnapshots(ctx)
	if payload, err := s.loadCachedAchievementGlobalSnapshot(ctx); err != nil || payload != nil {
		return payload, err
	}

	value, err, _ := achievementGlobalSnapshotGroup.Do("achievement_global", func() (any, error) {
		// 拿到构建权后复查缓存：等待期间可能已由前一个请求构建并落库。
		if payload, err := s.loadCachedAchievementGlobalSnapshot(ctx); err != nil || payload != nil {
			return payload, err
		}
		payload, err := s.buildAchievementGlobalSnapshot()
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, internalError("生成快照失败", "StatisticService.GetAchievementGlobalSnapshot.marshal", err)
		}
		now := time.Now()
		record := model.FeatureSnapshot{UserID: -1, Kind: "achievement_global"}
		if err := s.data.DB.Where("user_id = ? AND kind = ?", -1, "achievement_global").Assign(model.FeatureSnapshot{
			SourceHash:  fmt.Sprintf("%d", now.Unix()),
			Payload:     string(raw),
			GeneratedAt: now,
		}).FirstOrCreate(&record).Error; err != nil {
			return nil, internalError("保存快照失败", "StatisticService.GetAchievementGlobalSnapshot.save", err)
		}
		payload.GeneratedAt = now.Unix()
		return payload, nil
	})
	if err != nil {
		return nil, err
	}
	payload, ok := value.(*AchievementGlobalSnapshot)
	if !ok || payload == nil {
		return nil, internalError("生成快照失败", "StatisticService.GetAchievementGlobalSnapshot.value", fmt.Errorf("singleflight 返回类型异常: %T", value))
	}
	return payload, nil
}

func normalizeSnapshotKind(kind string) (string, error) {
	kind = strings.TrimSpace(kind)
	switch kind {
	case "weekly_report", "achievement":
		return kind, nil
	default:
		return "", errors.BadRequest("参数错误", "不支持的快照类型")
	}
}

func (s *StatisticService) GetFeatureSnapshot(ctx context.Context, userId int64, kind string, sourceHash string) (*FeatureSnapshotResponse, error) {
	s.cleanupExpiredFeatureSnapshots(ctx)
	if userId <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	normalizedKind, err := normalizeSnapshotKind(kind)
	if err != nil {
		return nil, err
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(userId) {
		return nil, errors.Forbidden("权限错误", "无权查看该用户快照")
	}
	var snapshot model.FeatureSnapshot
	err = s.data.DB.Where("user_id = ? AND kind = ?", userId, normalizedKind).First(&snapshot).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return &FeatureSnapshotResponse{
			Code:    0,
			Message: "暂无快照",
			UserID:  userId,
			Kind:    normalizedKind,
			Payload: json.RawMessage("{}"),
			Exists:  false,
			Stale:   true,
		}, nil
	}
	if err != nil {
		return nil, internalError("查询失败", "StatisticService.GetFeatureSnapshot.load", err)
	}
	stale := sourceHash != "" && snapshot.SourceHash != sourceHash
	payload := json.RawMessage(snapshot.Payload)
	if !json.Valid(payload) {
		payload = json.RawMessage("{}")
	}
	return &FeatureSnapshotResponse{
		Code:        0,
		Message:     "获取快照成功",
		UserID:      userId,
		Kind:        normalizedKind,
		SourceHash:  snapshot.SourceHash,
		Payload:     payload,
		Exists:      true,
		Stale:       stale,
		GeneratedAt: snapshot.GeneratedAt.Unix(),
	}, nil
}

func (s *StatisticService) SaveFeatureSnapshot(ctx context.Context, req SaveFeatureSnapshotRequest) (*FeatureSnapshotResponse, error) {
	s.cleanupExpiredFeatureSnapshots(ctx)
	if req.UserID <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	normalizedKind, err := normalizeSnapshotKind(req.Kind)
	if err != nil {
		return nil, err
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(req.UserID) {
		return nil, errors.Forbidden("权限错误", "无权保存该用户快照")
	}
	payload := strings.TrimSpace(string(req.Payload))
	if payload == "" || payload == "null" {
		payload = "{}"
	}
	if !json.Valid([]byte(payload)) {
		return nil, errors.BadRequest("参数错误", "payload必须是JSON")
	}
	now := time.Now()
	snapshot := model.FeatureSnapshot{UserID: req.UserID, Kind: normalizedKind}
	if err := s.data.DB.Where("user_id = ? AND kind = ?", req.UserID, normalizedKind).Assign(model.FeatureSnapshot{
		SourceHash:  strings.TrimSpace(req.SourceHash),
		Payload:     payload,
		GeneratedAt: now,
	}).FirstOrCreate(&snapshot).Error; err != nil {
		return nil, internalError("保存快照失败", "StatisticService.SaveFeatureSnapshot", err)
	}
	recordCoreOperation(ctx, s.data.DB, "snapshot.save", "user", req.UserID, map[string]any{
		"kind":       normalizedKind,
		"sourceHash": req.SourceHash,
	})
	return &FeatureSnapshotResponse{
		Code:        0,
		Message:     "保存快照成功",
		UserID:      req.UserID,
		Kind:        normalizedKind,
		SourceHash:  req.SourceHash,
		Payload:     json.RawMessage(payload),
		Exists:      true,
		Stale:       false,
		GeneratedAt: now.Unix(),
	}, nil
}
