package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"sort"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrRebindEmptyFetch 换绑后全量抓取返回 0 条。
// 这属于需要用户自己处理的明确错误（确认新账号公开性，或先解绑再重绑），
// 重试既不会产生数据，也不该把旧数据清空，因此必须立即失败并保留旧数据。
var ErrRebindEmptyFetch = stderrors.New("换绑后全量抓取为空，已保留旧数据")

type SpiderUseCase struct {
	data *data.Data
}

const (
	spiderInsertBatchSize       = 500
	codeforcesRefreshSkipWindow = 30 * time.Minute
)

func NewSpiderUseCase(data *data.Data) *SpiderUseCase {
	return &SpiderUseCase{
		data: data,
	}
}

// ---------------------------------------------------------------------------
// user_solved_problems 物化表写入（v1 精简：只保留首次 AC 时间）
//
// 口径：
//   - 只有至少出现过一次 verdict='AC' 的 problem_key 才进入物化表；
//   - first_ac_time = MIN(time) FILTER (WHERE verdict='AC')（首次 AC 时间）；
//   - problem_name 取 AC 提交中最小的非空 problem_name；
//   - v1 只保留首次 AC 时间（删除最近 AC 时间/AC 提交次数/总提交次数三列），题目详情不再展示这些次数。
//
// 一致性与幂等：物化表完全由 submit_logs 派生，两者写在同一个事务里，失败一起回滚；
// At-Least-Once 重复投递只会重算出相同结果，不会产生重复行或漂移计数。
// ---------------------------------------------------------------------------

// solvedProblemInsertHead 物化表 INSERT 列表头，全量与增量共用。
const solvedProblemInsertHead = `INSERT INTO user_solved_problems (
	user_id, platform, problem_key, problem_name, first_ac_time)`

// solvedProblemAggregate 按 problem_key 聚合 submit_logs 的公共 SELECT 体。
const solvedProblemAggregate = `
SELECT
	user_id,
	platform,
	problem_key,
	COALESCE(MIN(NULLIF(problem_name, '')) FILTER (WHERE verdict = 'AC'), '') AS problem_name,
	MIN(time) FILTER (WHERE verdict = 'AC') AS first_ac_time
FROM submit_logs`

// solvedProblemGroupBy 聚合键：与物化表主键 (user_id, platform, problem_key) 口径一致。
const solvedProblemGroupBy = `
 GROUP BY user_id, platform, problem_key`

// solvedProblemOnlyAccepted 只保留至少一次 AC 的题目。
const solvedProblemOnlyAccepted = `
 HAVING COUNT(*) FILTER (WHERE verdict = 'AC') > 0`

// solvedProblemsDeleteByPlatformSQL 全量重建前清空该 (user_id, platform) 的旧物化行。
const solvedProblemsDeleteByPlatformSQL = `DELETE FROM user_solved_problems WHERE user_id = ? AND platform = ?`

// solvedProblemsFullRebuildSQL 全量重建：按 submit_logs 一次 GROUP BY 重建（抓回 0 条即清空）。
const solvedProblemsFullRebuildSQL = solvedProblemInsertHead + solvedProblemAggregate + `
 WHERE user_id = ? AND platform = ?` + solvedProblemGroupBy + solvedProblemOnlyAccepted

// solvedProblemUpsertTail 增量重算的冲突更新：用本次从 submit_logs 精确重算出的值覆盖旧值，
// 因此平台重判（WA→AC、AC→WA）也能收敛到事实表，而不是在旧值上做近似累加。
const solvedProblemUpsertTail = `
 ON CONFLICT (user_id, platform, problem_key) DO UPDATE SET
	problem_name = EXCLUDED.problem_name,
	first_ac_time = EXCLUDED.first_ac_time`

// resetPendingFullSyncSQL 全量抓取成功且 binding_version 未变时复位待补全量标记。
// 标记在 spider_sync_statuses（绑定与同步解耦）；抓取期间若用户又换绑，binding_version 已 +1，
// 本语句的 EXISTS 守卫不命中，标记保留给合并 bind 补跑任务，绝不会把“新绑定还没全量抓过”误清掉。
const resetPendingFullSyncSQL = `UPDATE spider_sync_statuses SET pending_full_sync = FALSE, updated_at = NOW()
WHERE user_id = ? AND platform = ?
  AND EXISTS (
	SELECT 1 FROM platforms p
	WHERE p.user_id = ? AND p.platform = ? AND p.binding_version = ?
  )`

// execStatement 是一条待执行 SQL 与参数。
// 语句生成抽成纯函数，便于单测在不连 PostgreSQL 的情况下断言生成结果。
type execStatement struct {
	SQL  string
	Args []any
}

// solvedProblemKeyPlaceholders 生成 n 个 ? 占位符（problem_key IN (...) 用）。
func solvedProblemKeyPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// solvedProblemsStaleDeleteSQL 增量模式清掉“本批涉及但已无 AC”的物化行（平台重判 AC→WA 等）。
func solvedProblemsStaleDeleteSQL(problemKeyCount int) string {
	return `DELETE FROM user_solved_problems
WHERE user_id = ? AND platform = ?
  AND problem_key IN (` + solvedProblemKeyPlaceholders(problemKeyCount) + `)
  AND NOT EXISTS (
	SELECT 1 FROM submit_logs sl
	WHERE sl.user_id = user_solved_problems.user_id
	  AND sl.platform = user_solved_problems.platform
	  AND sl.problem_key = user_solved_problems.problem_key
	  AND sl.verdict = 'AC'
)`
}

// solvedProblemsIncrementalSQL 只对本次抓取涉及的 problem_key 精确重算。
func solvedProblemsIncrementalSQL(problemKeyCount int) string {
	return solvedProblemInsertHead + solvedProblemAggregate + `
 WHERE user_id = ? AND platform = ? AND problem_key IN (` +
		solvedProblemKeyPlaceholders(problemKeyCount) + `)` +
		solvedProblemGroupBy + solvedProblemOnlyAccepted + solvedProblemUpsertTail
}

// solvedProblemsFullRebuildStatements 全量重建语句序列：先删后插，顺序有意义。
func solvedProblemsFullRebuildStatements(userID int64, platform string) []execStatement {
	return []execStatement{
		{SQL: solvedProblemsDeleteByPlatformSQL, Args: []any{userID, platform}},
		{SQL: solvedProblemsFullRebuildSQL, Args: []any{userID, platform}},
	}
}

// solvedProblemsIncrementalStatements 增量重算语句序列：先清失效行，再 upsert 精确重算行。
func solvedProblemsIncrementalStatements(userID int64, platform string, problemKeys []string) []execStatement {
	args := make([]any, 0, 2+len(problemKeys))
	args = append(args, userID, platform)
	for _, key := range problemKeys {
		args = append(args, key)
	}
	return []execStatement{
		{SQL: solvedProblemsStaleDeleteSQL(len(problemKeys)), Args: args},
		{SQL: solvedProblemsIncrementalSQL(len(problemKeys)), Args: args},
	}
}

// affectedProblemKeys 返回本批抓取涉及的 problem_key 集合（去重 + 排序，保证 SQL 稳定可测）。
func affectedProblemKeys(logs []model.SubmitLog) []string {
	if len(logs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(logs))
	keys := make([]string, 0, len(logs))
	for _, item := range logs {
		key := strings.TrimSpace(item.ProblemKey)
		if key == "" {
			key = strings.TrimSpace(item.SubmitID)
		}
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// execStatementsTx 在调用方事务内顺序执行语句，任一失败立即返回以触发整体回滚。
func execStatementsTx(tx *gorm.DB, statements []execStatement) error {
	for _, stmt := range statements {
		if err := tx.Exec(stmt.SQL, stmt.Args...).Error; err != nil {
			return err
		}
	}
	return nil
}

// multiPlatformError 汇总一批平台的抓取失败：Error() 保持原有可读文案，
// Unwrap 返回全部底层错误，保证 errors.Is/As 能继续命中永久错误（如未配置服务端凭据）。
type multiPlatformError struct {
	text string
	errs []error
}

func (e *multiPlatformError) Error() string { return e.text }

func (e *multiPlatformError) Unwrap() []error { return e.errs }

// LoadData 是 spider 刷新任务的唯一执行入口（consumer 调用）。
//
// 任务类型决定抓取范围与深度（v1 单一任务状态机）：
//   - cron：全平台增量（needAll=false），跳过无服务端抓取能力的平台与刚刷新的 Codeforces；
//   - manual：单平台（platform!=“”）或全平台（platform==“”）全量；
//   - bind：合并补跑，只处理 spider_sync_statuses.pending_full_sync=TRUE 的服务端平台，
//     全部为全量 + allowShrink（换绑新账号允许结果缩水），成功后按 binding_version 复位标记；
//   - rebuild：全站重爬的单用户全平台全量；
//   - plugin：预留，当前不产生。
func (uc *SpiderUseCase) LoadData(jobId int64, userId int64, kind string, targetPlatform string) error {
	// 无论如何，函数退出前一定删缓存
	defer uc.invalidateCache(userId)

	needAll := kind != model.SpiderJobKindCron
	var platforms []model.Platform
	query := uc.data.DB.Where("user_id = ?", userId)
	if targetPlatform != "" {
		query = query.Where("platform = ?", targetPlatform)
	}
	if err := query.Find(&platforms).Error; err != nil {
		uc.finishJob(jobId, model.SpiderJobStatusFailed, "db_error", err.Error())
		return err
	}
	if len(platforms) == 0 {
		err := fmt.Errorf("未绑定平台 %s", targetPlatform)
		if targetPlatform == "" {
			err = fmt.Errorf("未绑定 OJ 平台")
		}
		uc.finishJob(jobId, model.SpiderJobStatusFailed, "unbound", err.Error())
		return err
	}

	if kind == model.SpiderJobKindBind {
		pending, err := uc.filterPendingFullSyncPlatforms(userId, platforms)
		if err != nil {
			uc.finishJob(jobId, model.SpiderJobStatusFailed, "db_error", err.Error())
			return err
		}
		platforms = pending
	} else if targetPlatform == "" {
		platforms = filterRunnableServerPlatforms(platforms)
		if kind == model.SpiderJobKindCron {
			platforms = uc.filterRecentCodeforcesRefresh(userId, platforms)
		}
	} else if uc.shouldSkipRecentCodeforcesRefresh(userId, platforms[0]) {
		log.Infof("Spider: skip direct CodeForces refresh for user %d, recently refreshed within %s", userId, codeforcesRefreshSkipWindow)
		uc.startJob(jobId)
		uc.finishJob(jobId, model.SpiderJobStatusSuccess, "", "")
		return nil
	}

	uc.startJob(jobId)
	if len(platforms) == 0 {
		// 没有可执行平台（全部为插件同步平台 / 没有待补全量）：任务成功收尾。
		uc.finishJob(jobId, model.SpiderJobStatusSuccess, "", "")
		return nil
	}

	// 只有 bind 合并补跑允许“换绑新账号结果缩水”；manual/rebuild 仍按旧语义拒绝缩水。
	allowShrink := needAll && kind == model.SpiderJobKindBind
	var failedTexts []string
	var failedErrs []error
	for _, plat := range platforms {
		count, skipped, err := uc.loadOnePlatform(userId, plat, needAll, allowShrink)
		if err != nil {
			failedTexts = append(failedTexts, fmt.Sprintf("%s: %v", plat.Platform, err))
			failedErrs = append(failedErrs, fmt.Errorf("%s: %w", plat.Platform, err))
			uc.markPlatformFailed(userId, plat, err)
			continue
		}
		if skipped > 0 {
			log.Warnf("Spider: %s %s 跳过 %d 条无效或重复提交", plat.Platform, plat.Username, skipped)
		}
		uc.markPlatformSuccess(userId, plat, count)
	}

	if len(failedErrs) > 0 {
		errText := strings.Join(failedTexts, "; ")
		uc.finishJob(jobId, model.SpiderJobStatusFailed, "fetch_failed", errText)
		// 保留原始错误链（errors.Is 可继续命中 ErrCredentialsNotConfigured 等永久错误），
		// 避免批量聚合时拉平成纯文本导致 consumer 的 SkipRetry 判定失效（B9）。
		return &multiPlatformError{text: errText, errs: failedErrs}
	}

	uc.finishJob(jobId, model.SpiderJobStatusSuccess, "", "")
	return nil
}

// filterPendingFullSyncPlatforms 返回「待补全量」且仍具备服务端抓取能力的平台（换绑后的补跑范围）。
func (uc *SpiderUseCase) filterPendingFullSyncPlatforms(userId int64, platforms []model.Platform) ([]model.Platform, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(platforms))
	for _, plat := range platforms {
		names = append(names, plat.Platform)
	}
	var pendingNames []string
	if err := uc.data.DB.Model(&model.SpiderSyncStatus{}).
		Where("user_id = ? AND platform IN ? AND pending_full_sync = ?", userId, names, true).
		Pluck("platform", &pendingNames).Error; err != nil {
		return nil, err
	}
	pending := make(map[string]struct{}, len(pendingNames))
	for _, name := range pendingNames {
		pending[name] = struct{}{}
	}
	result := make([]model.Platform, 0, len(platforms))
	for _, plat := range platforms {
		if !spider.IsServerSyncEnabled(plat.Platform) {
			continue
		}
		if _, ok := pending[plat.Platform]; !ok {
			continue
		}
		result = append(result, plat)
	}
	return result, nil
}

func (uc *SpiderUseCase) filterRecentCodeforcesRefresh(userId int64, platforms []model.Platform) []model.Platform {
	filtered := make([]model.Platform, 0, len(platforms))
	for _, plat := range platforms {
		if uc.shouldSkipRecentCodeforcesRefresh(userId, plat) {
			log.Infof("Spider: skip CodeForces refresh for user %d, recently refreshed within %s", userId, codeforcesRefreshSkipWindow)
			continue
		}
		filtered = append(filtered, plat)
	}
	return filtered
}

// filterRunnableServerPlatforms 在全平台刷新时跳过不具备服务端自动抓取能力的平台（如洛谷/QOJ），
// 防止覆盖学生通过浏览器同步插件成功写入的 spider_sync_statuses 状态。
// 判定统一走 spider.IsServerSyncEnabled，避免多处口径分裂。
func filterRunnableServerPlatforms(platforms []model.Platform) []model.Platform {
	runnable := make([]model.Platform, 0, len(platforms))
	for _, plat := range platforms {
		if !spider.IsServerSyncEnabled(plat.Platform) {
			log.Infof("Spider: skip %s for user %d during refresh (server sync disabled: client-sync-only platform)", plat.Platform, plat.UserID)
			continue
		}
		runnable = append(runnable, plat)
	}
	return runnable
}

func (uc *SpiderUseCase) shouldSkipRecentCodeforcesRefresh(userId int64, plat model.Platform) bool {
	return strings.EqualFold(strings.TrimSpace(plat.Platform), spider.CodeForces) &&
		uc.platformRefreshStartedWithin(userId, plat.Platform, codeforcesRefreshSkipWindow)
}

func (uc *SpiderUseCase) platformRefreshStartedWithin(userId int64, platform string, window time.Duration) bool {
	if window <= 0 {
		return false
	}
	var status model.SpiderSyncStatus
	if err := uc.data.DB.Where("user_id = ? AND platform = ?", userId, platform).First(&status).Error; err != nil {
		return false
	}
	if status.LastStartedAt == nil {
		return false
	}
	return time.Since(*status.LastStartedAt) < window
}

func (uc *SpiderUseCase) fetchAndSave(userId int64, plat model.Platform, needAll bool, allowShrink bool) (int, int, error) {
	p, ok := spider.Get(plat.Platform)
	if !ok {
		return 0, 0, fmt.Errorf("平台插件不存在")
	}
	sbFetch, ok := p.(spider.SubmitLogFetcher)
	if !ok {
		return 0, 0, fmt.Errorf("平台未实现 SubmitLogFetcher")
	}
	// 零假行双汇总表平台（如力扣中国站）：生涯总数与提交日历写入 user_platform_stats / user_platform_daily_stats，
	// submit_logs 仅存真实近期明细，避免往流水表写数千条假行。
	if aggFetcher, isAgg := p.(spider.PlatformAggregateFetcher); isAgg {
		return uc.fetchAndSavePlatformAggregate(userId, plat, aggFetcher, sbFetch, needAll, allowShrink)
	}
	tmp, err := sbFetch.FetchSubmitLog(userId, plat.Username, needAll)
	if err != nil {
		return 0, 0, err
	}
	tmp, skipped, err := normalizeFetchedSubmitLogs(userId, plat.Platform, tmp)
	if err != nil {
		return 0, skipped, err
	}

	if needAll {
		var existingCount int64
		if err := uc.data.DB.Model(&model.SubmitLog{}).
			Where("user_id = ? AND platform = ?", userId, plat.Platform).
			Count(&existingCount).Error; err != nil {
			return 0, skipped, err
		}
		// 仅普通全量刷新做“结果缩水”拦截；换绑新账号（allowShrink=true）时新号数据天然可能更少，不能拦
		if !allowShrink {
			if err := rejectIncompleteFullFetch(plat.Platform, len(tmp), existingCount, needAll); err != nil {
				return 0, skipped, err
			}
		}
		// 换绑场景抓回 0 条更可能是抓取异常而非账号真空：宁可保留旧数据，也不静默清空。
		// 注意：不能静默返回 nil（任务会被标记成功，用户以为已换绑且数据正常），
		// 必须返回可操作错误，让用户在任务详情里看到原因并自行处理。
		if allowShrink && len(tmp) == 0 && existingCount > 0 {
			return 0, skipped, fmt.Errorf(
				"%w：%s 账号 %s 全量抓取返回 0 条，已保留原有 %d 条旧数据，请确认新账号的提交记录是否公开，或先解绑该平台再重新绑定",
				ErrRebindEmptyFetch,
				plat.Platform,
				plat.Username,
				existingCount,
			)
		}
	}

	err = uc.persistFetchedSubmitLogs(userId, plat, tmp, needAll)
	return len(tmp), skipped, err
}

// fetchAndSavePlatformAggregate 零假行平台抓取与入库路径（如力扣中国站）：
//  1. 先拉生涯汇总（总数/AC 提交数）与提交日历；核心接口失败立即返回，绝不修改或清零库内旧数据；
//  2. 明细来源：聚合结果已随请求抓回近期明细（agg.IncludesRecentLogs）时直接复用，不再二次调用 FetchSubmitLog；
//     否则回退调用平台独立实现拉取真实近期明细（明细失败不阻断汇总）；
//  3. 单事务内 upsert user_platform_stats、user_platform_daily_stats、submit_logs 与 user_solved_problems；
//     普通全量刷新（needAll && !allowShrink）保留已滚出最近 30 条窗口的历史真实题记录，仅换绑（allowShrink=true）才清旧号。
func (uc *SpiderUseCase) fetchAndSavePlatformAggregate(
	userId int64,
	plat model.Platform,
	aggFetcher spider.PlatformAggregateFetcher,
	sbFetch spider.SubmitLogFetcher,
	needAll bool,
	allowShrink bool,
) (int, int, error) {
	agg, err := aggFetcher.FetchPlatformAggregate(userId, plat.Username, needAll)
	if err != nil {
		return 0, 0, err
	}
	if agg == nil {
		return 0, 0, fmt.Errorf("%s 汇总抓取返回空结果", plat.Platform)
	}

	rawLogs, err := fetchAggregateRecentLogs(agg, sbFetch, userId, plat.Username, needAll)
	if err != nil {
		return 0, 0, err
	}
	logs, skipped, err := normalizeFetchedSubmitLogs(userId, plat.Platform, rawLogs)
	if err != nil {
		return 0, skipped, err
	}

	if needAll && !allowShrink {
		var existing model.UserPlatformStats
		if qErr := uc.data.DB.Where("user_id = ? AND platform = ?", userId, plat.Platform).First(&existing).Error; qErr == nil {
			if err := rejectIncompleteAggregateFetch(plat.Platform, agg, existing); err != nil {
				return 0, skipped, err
			}
		}
	}

	if err := uc.persistPlatformAggregateAndLogs(userId, plat, agg, logs, needAll, allowShrink); err != nil {
		return 0, skipped, err
	}
	return aggregateFetchedCount(logs, agg.DailySubmits), skipped, nil
}

// fetchAggregateRecentLogs 决定零假行平台本次入库的真实近期明细来源：
// 聚合结果已随合并请求带回明细时直接复用，避免重复调用 FetchSubmitLog 多发一次 HTTP；
// 否则回退到平台独立的 SubmitLogFetcher 实现。
func fetchAggregateRecentLogs(
	agg *spider.PlatformAggregate,
	sbFetch spider.SubmitLogFetcher,
	userId int64,
	username string,
	needAll bool,
) ([]model.SubmitLog, error) {
	if agg.IncludesRecentLogs {
		return agg.RecentLogs, nil
	}
	return sbFetch.FetchSubmitLog(userId, username, needAll)
}

// aggregateFetchedCount 本次实际写入的明细与日历条数（B11）：
// 不再返回生涯总提交数，避免抓取状态页把“生涯 1362 条”读成“本次抓回 1362 条”。
func aggregateFetchedCount(logs []model.SubmitLog, daily []spider.PlatformDailySubmit) int {
	return len(logs) + len(daily)
}

func rejectIncompleteAggregateFetch(platform string, agg *spider.PlatformAggregate, existing model.UserPlatformStats) error {
	if agg == nil {
		return fmt.Errorf("%s 汇总返回为空", platform)
	}
	if existing.TotalSubmits > 0 && agg.TotalSubmits < existing.TotalSubmits {
		return fmt.Errorf(
			"%s 全量抓取总提交 %d 少于现有 %d，疑似接口返回不完整，已拒绝覆盖旧数据",
			platform, agg.TotalSubmits, existing.TotalSubmits,
		)
	}
	if existing.TotalAc > 0 && agg.TotalAc < existing.TotalAc {
		return fmt.Errorf(
			"%s 全量抓取总过题 %d 少于现有 %d，疑似接口返回不完整，已拒绝覆盖旧数据",
			platform, agg.TotalAc, existing.TotalAc,
		)
	}
	if existing.AcSubmits > 0 && agg.AcSubmits < existing.AcSubmits {
		return fmt.Errorf(
			"%s 全量抓取 AC 提交数 %d 少于现有 %d，疑似接口返回不完整，已拒绝覆盖旧数据",
			platform, agg.AcSubmits, existing.AcSubmits,
		)
	}
	return nil
}

func (uc *SpiderUseCase) persistPlatformAggregateAndLogs(
	userId int64,
	plat model.Platform,
	agg *spider.PlatformAggregate,
	logs []model.SubmitLog,
	needAll bool,
	allowShrink bool,
) error {
	now := time.Now()
	return uc.data.DB.Transaction(func(tx *gorm.DB) error {
		// 换绑新账号（needAll && allowShrink）时清理旧账号残留，普通全量刷新保留历史累积记录。
		if needAll && allowShrink {
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.SubmitLog{}).Error; err != nil {
				return err
			}
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.UserSolvedProblem{}).Error; err != nil {
				return err
			}
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.UserPlatformStats{}).Error; err != nil {
				return err
			}
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.UserPlatformDailyStats{}).Error; err != nil {
				return err
			}
		}

		// 1. Upsert 生涯总提交/AC 提交数/总过题与明细来源（1 行）
		statsRow := model.UserPlatformStats{
			UserID:           userId,
			Platform:         plat.Platform,
			TotalSubmits:     agg.TotalSubmits,
			AcSubmits:        agg.AcSubmits,
			TotalAc:          agg.TotalAc,
			RecentLogsSource: agg.RecentLogsSource,
			UpdatedAt:        now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "platform"}},
			DoUpdates: clause.AssignmentColumns([]string{"total_submits", "ac_submits", "total_ac", "recent_logs_source", "updated_at"}),
		}).Create(&statsRow).Error; err != nil {
			return fmt.Errorf("写入 user_platform_stats 失败: %w", err)
		}

		// 2. Upsert 每日提交日历（活跃天：增量窗口 90 天；全量约 365~700 行，覆盖约两年活跃天）
		//    v1 口径：聚合源（力扣）只有每日提交数、没有当日 AC 明细，ac_submits/ac_count 恒写 0（列预留）。
		if len(agg.DailySubmits) > 0 {
			dailyRows := make([]model.UserPlatformDailyStats, 0, len(agg.DailySubmits))
			for _, d := range agg.DailySubmits {
				if d.Count <= 0 {
					continue
				}
				dailyRows = append(dailyRows, model.UserPlatformDailyStats{
					UserID:    userId,
					Platform:  plat.Platform,
					StatDate:  d.Date,
					Submits:   d.Count,
					AcSubmits: 0,
					AcCount:   0,
					UpdatedAt: now,
				})
			}
			if len(dailyRows) > 0 {
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "user_id"}, {Name: "platform"}, {Name: "stat_date"}},
					DoUpdates: clause.AssignmentColumns([]string{"submits", "ac_submits", "ac_count", "updated_at"}),
				}).CreateInBatches(&dailyRows, spiderInsertBatchSize).Error; err != nil {
					return fmt.Errorf("写入 user_platform_daily_stats 失败: %w", err)
				}
			}
		}

		// 3. Upsert 真实近期提交明细（最近 30 条全状态，降级兜底 15 条 AC；不删历史 lc-prob-*，随时间自然累积）
		if len(logs) > 0 {
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "user_id"}, {Name: "platform"}, {Name: "submit_id"}},
				DoUpdates: clause.AssignmentColumns([]string{
					"contest_id",
					"problem_name",
					"problem_key",
					"language",
					"verdict",
					"raw_status",
					"time",
				}),
			}).CreateInBatches(&logs, spiderInsertBatchSize).Error; err != nil {
				return err
			}
		}

		// 4. 同事务同步 user_solved_problems 与复位 spider_sync_statuses.pending_full_sync
		if needAll {
			if err := execStatementsTx(tx, solvedProblemsFullRebuildStatements(userId, plat.Platform)); err != nil {
				return fmt.Errorf("重建 user_solved_problems 失败: %w", err)
			}
			if err := execStatementsTx(tx, []execStatement{{
				SQL:  resetPendingFullSyncSQL,
				Args: []any{userId, plat.Platform, userId, plat.Platform, plat.BindingVersion},
			}}); err != nil {
				return fmt.Errorf("复位 spider_sync_statuses.pending_full_sync 失败: %w", err)
			}
			return nil
		}
		if keys := affectedProblemKeys(logs); len(keys) > 0 {
			if err := execStatementsTx(tx, solvedProblemsIncrementalStatements(userId, plat.Platform, keys)); err != nil {
				return fmt.Errorf("增量重算 user_solved_problems 失败: %w", err)
			}
		}
		return nil
	})
}

// persistFetchedSubmitLogs 抓取结果的唯一写入事务边界（docs/06 §4A 幂等 + §4B 第 3 点）：
// submit_logs、user_solved_problems 与 spider_sync_statuses.pending_full_sync 在同一事务内提交。
//
//   - needAll=true：先删旧 submit_logs，再 upsert 本批，最后按 submit_logs 全量重建物化表
//     （抓回 0 条时物化表一并清空），并按 binding_version 复位待补全量标记；
//   - needAll=false：只 upsert 本批，仅对本批涉及的 problem_key 精确重算物化行。
//
// 任一步失败整体回滚，绝不出现“提交写进去了但物化表没更新”的半截状态；
// 重复投递重跑同一事务只会得到相同结果，满足 At-Least-Once 幂等要求。
func (uc *SpiderUseCase) persistFetchedSubmitLogs(userId int64, plat model.Platform, logs []model.SubmitLog, needAll bool) error {
	return uc.data.DB.Transaction(func(tx *gorm.DB) error {
		if needAll {
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.SubmitLog{}).Error; err != nil {
				return err
			}
		}
		if len(logs) > 0 {
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "user_id"}, {Name: "platform"}, {Name: "submit_id"}},
				DoUpdates: clause.AssignmentColumns([]string{
					"contest_id",
					"problem_name",
					"problem_key",
					"language",
					"verdict",
					"raw_status",
					"time",
				}),
			}).CreateInBatches(&logs, spiderInsertBatchSize).Error; err != nil {
				return err
			}
		}
		if needAll {
			if err := execStatementsTx(tx, solvedProblemsFullRebuildStatements(userId, plat.Platform)); err != nil {
				return fmt.Errorf("重建 user_solved_problems 失败: %w", err)
			}
			if err := execStatementsTx(tx, []execStatement{{
				SQL:  resetPendingFullSyncSQL,
				Args: []any{userId, plat.Platform, userId, plat.Platform, plat.BindingVersion},
			}}); err != nil {
				return fmt.Errorf("复位 spider_sync_statuses.pending_full_sync 失败: %w", err)
			}
			return nil
		}
		if keys := affectedProblemKeys(logs); len(keys) > 0 {
			if err := execStatementsTx(tx, solvedProblemsIncrementalStatements(userId, plat.Platform, keys)); err != nil {
				return fmt.Errorf("增量重算 user_solved_problems 失败: %w", err)
			}
		}
		return nil
	})
}

func rejectIncompleteFullFetch(platform string, fetchedCount int, existingCount int64, needAll bool) error {
	if !needAll || existingCount <= 0 || int64(fetchedCount) >= existingCount {
		return nil
	}
	return fmt.Errorf(
		"%s 全量抓取结果 %d 条少于现有 %d 条，疑似平台返回不完整，已拒绝覆盖旧数据",
		platform,
		fetchedCount,
		existingCount,
	)
}

func (uc *SpiderUseCase) fetchAndSaveContest(userId int64, plat model.Platform, needAll bool, allowShrink bool) error {
	p, ok := spider.Get(plat.Platform)
	if !ok {
		return fmt.Errorf("平台插件不存在")
	}
	sbFetch, ok := p.(spider.SubmitContestFetcher)
	if !ok {
		return fmt.Errorf("平台未实现 SubmitContestFetcher")
	}
	tmp, err := sbFetch.FetchContestLog(userId, plat.Username, needAll)
	if err != nil {
		return err
	}
	if len(tmp) == 0 {
		return nil
	}

	// 抓取结果可能包含重复场次，先按 OJ 比赛 ID 去重，避免同一批 upsert 命中同一约束两次。
	items := make([]model.ContestLog, 0, len(tmp))
	contests := make([]model.Contest, 0, len(tmp))
	seen := make(map[string]struct{}, len(tmp))
	for _, item := range tmp {
		contestID := strings.TrimSpace(item.ContestId)
		if contestID == "" {
			continue
		}
		if _, exists := seen[contestID]; exists {
			continue
		}
		seen[contestID] = struct{}{}
		items = append(items, item)
		contests = append(contests, model.Contest{
			// 以绑定平台为准，避免上游平台名大小写不一致（如 Codeforces）撞 CHECK 约束。
			Platform:    plat.Platform,
			ContestId:   contestID,
			ContestName: item.ContestName,
			ContestUrl:  item.ContestUrl,
			TotalCount:  item.TotalCount,
			Time:        contestTimePointer(item.Time),
			EndTime:     contestTimePointer(item.EndTime),
		})
	}
	if len(contests) == 0 {
		return nil
	}

	return uc.data.DB.Transaction(func(tx *gorm.DB) error {
		// 1. 批量 upsert 比赛主体：名称/链接只在新值为空时保留旧值，题数与时间单调补全。
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "platform"}, {Name: "contest_id"}},
			DoUpdates: clause.Assignments(map[string]interface{}{
				"contest_name": gorm.Expr("COALESCE(NULLIF(EXCLUDED.contest_name, ''), contests.contest_name)"),
				"contest_url":  gorm.Expr("CASE WHEN EXCLUDED.contest_url <> '' THEN EXCLUDED.contest_url ELSE contests.contest_url END"),
				"total_count":  gorm.Expr("GREATEST(contests.total_count, EXCLUDED.total_count)"),
				"time":         gorm.Expr("COALESCE(EXCLUDED.time, contests.time)"),
				"end_time":     gorm.Expr("COALESCE(EXCLUDED.end_time, contests.end_time)"),
				"updated_at":   gorm.Expr("NOW()"),
			}),
		}).CreateInBatches(&contests, spiderInsertBatchSize).Error; err != nil {
			return err
		}

		// 2. 回查自增主键，建立 OJ 比赛 ID -> contests.id 映射。
		contestIDs := make([]string, 0, len(contests))
		for _, item := range contests {
			contestIDs = append(contestIDs, item.ContestId)
		}
		var stored []model.Contest
		if err := tx.
			Where("platform = ? AND contest_id IN ?", plat.Platform, contestIDs).
			Find(&stored).Error; err != nil {
			return err
		}
		refIDByContestID := make(map[string]int64, len(stored))
		for _, item := range stored {
			refIDByContestID[item.ContestId] = item.ID
		}

		// 3. 只有换绑场景（needAll && allowShrink）才先清空旧参赛记录：
		//    新账号的参赛历史天然可能比旧账号少，必须清掉旧账号残留；
		//    普通全量刷新不清，避免平台接口分页/抓取波动导致历史比赛记录被误删。
		//    重复导入的旧记录仍由下方 ON CONFLICT (contest_ref_id, user_id) upsert 收敛。
		if shouldReplaceContestParticipations(needAll, allowShrink) {
			if err := tx.Exec(
				`DELETE FROM contest_participations cp USING contests c `+
					`WHERE cp.contest_ref_id = c.id AND cp.user_id = ? AND c.platform = ?`,
				userId, plat.Platform,
			).Error; err != nil {
				return err
			}
		}

		// 4. 按 (contest_ref_id, user_id) upsert 用户参赛成绩。
		now := time.Now()
		records := make([]model.ContestParticipation, 0, len(items))
		for _, item := range items {
			refID, exists := refIDByContestID[item.ContestId]
			if !exists {
				continue
			}
			records = append(records, model.ContestParticipation{
				ContestRefID: refID,
				UserID:       userId,
				Rank:         item.Rank,
				AcCount:      item.AcCount,
				TotalCount:   item.TotalCount,
				UpdatedAt:    now,
			})
		}
		if len(records) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "contest_ref_id"}, {Name: "user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"rank", "ac_count", "total_count", "updated_at"}),
		}).CreateInBatches(&records, spiderInsertBatchSize).Error
	})
}

// shouldReplaceContestParticipations 判定是否先清空旧参赛记录再重建（docs/06 §4B 第 3 点）：
// 仅“换绑后的全量抓取”（needAll && allowShrink）需要清掉旧账号残留；
// 普通全量刷新绝不清，避免平台接口分页/抓取波动导致历史比赛记录被误删。
func shouldReplaceContestParticipations(needAll bool, allowShrink bool) bool {
	return needAll && allowShrink
}

// contestTimePointer 把抓取结果里的零值时间转为 NULL，便于 contests 的 COALESCE 合并。
func contestTimePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

func (uc *SpiderUseCase) loadOnePlatform(userId int64, plat model.Platform, needAll bool, allowShrink bool) (int, int, error) {
	uc.markPlatformRunning(userId, plat)
	// 限制最大重试次数
	maxRetries := 12
	if plat.Platform == spider.CodeForces || plat.Platform == spider.LeetCode {
		// CodeForces / LeetCode 内部已有并发与节奏控制，外层循环重试会放大上游限流风险。
		maxRetries = 1
	}
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		count, skipped, err := uc.fetchAndSave(userId, plat, needAll, allowShrink)
		// 力扣周赛每周仅 1-2 场，定时增量（needAll=false）每 6 小时抓一次以减少上游请求量；全量刷新必抓。
		shouldFetchContest := needAll || plat.Platform != spider.LeetCode || time.Now().Hour()%6 == 0
		if shouldFetchContest {
			if contestErr := uc.fetchAndSaveContest(userId, plat, needAll, allowShrink); contestErr != nil {
				log.Errorf("Spider: fetchAndSaveContest %s %s 失败: %v", plat.Platform, plat.Username, contestErr)
			}
		}
		if err == nil {
			log.Infof("Spider: %s %s 成功", plat.Platform, plat.Username)
			uc.invalidateCache(userId)
			return count, skipped, nil
		}
		lastErr = err
		// 需要用户处理的明确错误（换绑抓回 0 条 / 未配服务端凭据 / 平台插件缺失）重试无意义，直接失败。
		if stderrors.Is(err, ErrRebindEmptyFetch) || stderrors.Is(err, spider.ErrCredentialsNotConfigured) || strings.Contains(err.Error(), "平台") {
			log.Errorf(
				"Spider: %s %s 失败: %v",
				plat.Platform,
				plat.Username,
				err,
			)
			return 0, skipped, err
		}
		log.Errorf(
			"Spider: %s %s 失败 (重试 %d/%d): %v",
			plat.Platform,
			plat.Username,
			i+1,
			maxRetries,
			err,
		)
		// needAll=false，不重试
		if !needAll {
			return 0, skipped, err
		}
		// needAll=true，重试最多12次
		time.Sleep(5 * time.Second)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("达到最大重试次数 %d", maxRetries)
	}
	log.Errorf("Spider: %s %s 达到最大重试次数 %d", plat.Platform, plat.Username, maxRetries)
	return 0, 0, lastErr
}

// 任务状态机（v1 单一状态机）：asynq 是 At-Least-Once，同一 job 可能被重复投递/重试，
// 所有中间态写回都带 WHERE status IN ('queued','running') 条件，
// 保证迟到的写入不会把已经到达终态（success/failed/expired）的任务覆盖回中间态。
// 重试路径由 consumer 先 CAS 把 failed 置回 queued 再调用 LoadData，因此不会误伤正常重试。
const activeJobStatuses = "status IN ('queued','running')"

func (uc *SpiderUseCase) startJob(jobId int64) {
	if jobId <= 0 {
		return
	}
	now := time.Now()
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Updates(map[string]interface{}{
			"status":        model.SpiderJobStatusRunning,
			"started_at":    &now,
			"attempts":      gorm.Expr("attempts + 1"),
			"error_code":    "",
			"error_message": "",
		}).Error
}

func (uc *SpiderUseCase) finishJob(jobId int64, status string, errorCode string, errorMessage string) {
	if jobId <= 0 {
		return
	}
	now := time.Now()
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Updates(map[string]interface{}{
			"status":        status,
			"error_code":    errorCode,
			"error_message": errorMessage,
			"finished_at":   &now,
		}).Error
}

// ensureSyncStatusRow 保证 (user_id, platform) 状态行存在（v1 由绑定时创建；这里兜底老数据/插件自动建绑定）。
func (uc *SpiderUseCase) ensureSyncStatusRow(userId int64, platform string) {
	mode := model.SpiderSyncModeServer
	if !spider.IsServerSyncEnabled(platform) {
		mode = model.SpiderSyncModePlugin
	}
	if err := uc.data.DB.Exec(
		`INSERT INTO spider_sync_statuses (user_id, platform, mode, status, updated_at)
		 VALUES (?, ?, ?, ?, NOW())
		 ON CONFLICT (user_id, platform) DO NOTHING`,
		userId, platform, mode, model.SpiderSyncStatusIdle,
	).Error; err != nil {
		log.Errorf("Spider: ensure sync status row user=%d platform=%s failed: %v", userId, platform, err)
	}
}

func (uc *SpiderUseCase) upsertPlatformStatus(userId int64, plat model.Platform, updates map[string]interface{}) {
	uc.ensureSyncStatusRow(userId, plat.Platform)
	if err := uc.data.DB.Model(&model.SpiderSyncStatus{}).
		Where("user_id = ? AND platform = ?", userId, plat.Platform).
		Updates(updates).Error; err != nil {
		log.Errorf("Spider: sync status update failed: %v", err)
	}
}

func (uc *SpiderUseCase) markPlatformRunning(userId int64, plat model.Platform) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"status":          model.SpiderSyncStatusRunning,
		"last_started_at": &now,
		"last_error":      "",
	})
}

func (uc *SpiderUseCase) markPlatformSuccess(userId int64, plat model.Platform, count int) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"status":              model.SpiderSyncStatusSuccess,
		"last_finished_at":    &now,
		"last_success_at":     &now,
		"last_fetched_count":  int64(count),
		"last_error":          "",
		"consecutive_failure": int64(0),
	})
}

func (uc *SpiderUseCase) markPlatformFailed(userId int64, plat model.Platform, err error) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"status":              model.SpiderSyncStatusFailed,
		"last_finished_at":    &now,
		"last_error":          err.Error(),
		"consecutive_failure": gorm.Expr("spider_sync_statuses.consecutive_failure + 1"),
	})
}

// spiderCacheKeys 返回抓取完成后必须精准失效的 Redis key（按用户 + 全站聚合视图）。
//
// 3 批（DATA-12/SPIDER-10）起不再执行任何 SCAN：
//   - 提交记录 / 比赛记录的 ZSet + detail 明细缓存已随 SpiderDal 下线，不存在需要按前缀清理的脏 key；
//   - heatmap 等聚合缓存 TTL 只有 1 分钟（statisticCacheTTL），有限时间自愈即可，
//     没必要为每次抓取做 O(keyspace) 的全库 SCAN（Redis 单线程，SCAN 会阻塞线上请求）。
func spiderCacheKeys(userId int64) []string {
	return []string{
		// 提交列表（全站列表 -1 也依赖用户数据）
		fmt.Sprintf("core:submit_log:user:%d", userId),
		"core:submit_log:user:-1",
		// LastSubmitTime 接口的精准失效（含全站视图 -1，补齐 API-05 的遗漏）
		fmt.Sprintf("user:%d:lastSubmitTime", userId),
		"user:-1:lastSubmitTime",
		// 周期统计（用户 + 全站）
		fmt.Sprintf("statistic:period:%d", userId),
		"statistic:period:-1",
		fmt.Sprintf("statistic:platform-period:%d", userId),
		"statistic:platform-period:-1",
		// 3 批前的比赛 ZSet 缓存 key（SetContestCache 已删除；旧 key 无 TTL，需随抓取顺带清理，防内存泄漏）
		fmt.Sprintf("core:contest_log:user:%d", userId),
	}
}

func (uc *SpiderUseCase) invalidateCache(userId int64) {
	ctx := context.Background()
	if err := uc.data.RDB.Del(ctx, spiderCacheKeys(userId)...).Err(); err != nil {
		log.Errorf("Spider: 清理用户 %d 缓存失败: %v", userId, err)
	}
}
