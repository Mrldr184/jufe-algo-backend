package service

import (
	"context"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	stderrors "errors"
	"fmt"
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
// user_solved_problems 物化表写入（docs/05 §1.2、docs/06 §4B 第 3 点）
//
// 口径：
//   - 只有至少出现过一次 verdict='AC' 的 problem_key 才进入物化表；
//   - first_ac_at = MIN(time) FILTER (WHERE verdict='AC')（首次 AC 时间）；
//   - last_ac_at  = MAX(time) FILTER (WHERE verdict='AC')（最近 AC 时间）；
//   - ac_submits  = verdict='AC' 的提交次数；total_submits = 该题全部提交次数；
//   - problem_name 取 AC 提交中最小的非空 problem，与 PlatformDetail 的 MIN(problem) 口径一致。
//
// 一致性与幂等：物化表完全由 submit_logs 派生，两者写在同一个事务里，失败一起回滚；
// At-Least-Once 重复投递只会重算出相同结果，不会产生重复行或漂移计数。
// ---------------------------------------------------------------------------

// solvedProblemInsertHead 物化表 INSERT 列表头，全量与增量共用。
const solvedProblemInsertHead = `INSERT INTO user_solved_problems (
	user_id, platform, problem_key, problem_name, first_ac_at, last_ac_at, ac_submits, total_submits)`

// solvedProblemAggregate 按 problem_key 聚合 submit_logs 的公共 SELECT 体。
const solvedProblemAggregate = `
SELECT
	user_id,
	platform,
	problem_key,
	COALESCE(MIN(NULLIF(problem, '')) FILTER (WHERE verdict = 'AC'), '') AS problem_name,
	MIN(time) FILTER (WHERE verdict = 'AC') AS first_ac_at,
	MAX(time) FILTER (WHERE verdict = 'AC') AS last_ac_at,
	COUNT(*) FILTER (WHERE verdict = 'AC') AS ac_submits,
	COUNT(*) AS total_submits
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
	first_ac_at = EXCLUDED.first_ac_at,
	last_ac_at = EXCLUDED.last_ac_at,
	ac_submits = EXCLUDED.ac_submits,
	total_submits = EXCLUDED.total_submits`

// resetPendingFullSyncSQL 抓取成功且 binding_version 未变时复位待补全量标记。
// 抓取期间若用户又换绑，binding_version 已 +1，本语句不命中，标记保留给 2B-E1 的
// bind_followup 自动补跑，绝不会把“新绑定还没全量抓过”的状态误清掉。
const resetPendingFullSyncSQL = `UPDATE platforms SET pending_full_sync = FALSE
WHERE user_id = ? AND platform = ? AND binding_version = ?`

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

// LoadData 加载数据。targetPlatform 为空时刷新全部绑定平台。
// allowShrink=true 时跳过 rejectIncompleteFullFetch（换绑新账号场景，新号提交数天然可能少于旧号）。
func (uc *SpiderUseCase) LoadData(jobId int64, userId int64, needAll bool, targetPlatform string, allowShrink bool) error {
	// 无论如何，函数退出前一定删缓存
	defer uc.invalidateCache(userId)

	var platforms []model.Platform
	query := uc.data.DB.Where("user_id = ?", userId)
	if targetPlatform != "" {
		query = query.Where("platform = ?", targetPlatform)
	}
	if err := query.Find(&platforms).Error; err != nil {
		uc.finishJob(jobId, "failed", err.Error())
		return err
	}
	if len(platforms) == 0 {
		err := fmt.Errorf("未绑定平台 %s", targetPlatform)
		if targetPlatform == "" {
			err = fmt.Errorf("未绑定 OJ 平台")
		}
		uc.finishJob(jobId, "failed", err.Error())
		return err
	}
	if targetPlatform == "" {
		platforms = uc.filterRecentCodeforcesRefresh(userId, platforms)
	} else if len(platforms) > 0 && uc.shouldSkipRecentCodeforcesRefresh(userId, platforms[0]) {
		log.Infof("Spider: skip direct CodeForces refresh for user %d, recently refreshed within %s", userId, codeforcesRefreshSkipWindow)
		uc.startJob(jobId, 0)
		uc.finishJob(jobId, "success", "")
		return nil
	}

	uc.startJob(jobId, len(platforms))
	if len(platforms) == 0 {
		uc.finishJob(jobId, "success", "")
		return nil
	}
	var failed []string
	for _, plat := range platforms {
		uc.setCurrentPlatform(jobId, plat.Platform)
		count, skipped, err := uc.loadOnePlatform(userId, plat, needAll, allowShrink)
		uc.finishPlatform(jobId, plat.Platform)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", plat.Platform, err))
			uc.markPlatformFailed(userId, plat, err)
			continue
		}
		uc.markPlatformSuccess(userId, plat, count, skipped)
	}

	if len(failed) > 0 {
		errText := strings.Join(failed, "; ")
		uc.finishJob(jobId, "failed", errText)
		return fmt.Errorf("%s", errText)
	}

	uc.finishJob(jobId, "success", "")
	return nil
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
	tmp, err := sbFetch.FetchSubmitLog(userId, plat.Username, needAll)
	if err != nil {
		return 0, 0, err
	}
	tmp, skipped, err := normalizeFetchedSubmitLogs(userId, plat.Platform, tmp)
	if err != nil {
		return 0, skipped, err
	}
	if skipped > 0 {
		log.Warnf("Spider: %s %s 跳过 %d 条无效或重复提交", plat.Platform, plat.Username, skipped)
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

// persistFetchedSubmitLogs 抓取结果的唯一写入事务边界（docs/06 §4A 幂等 + §4B 第 3 点）：
// submit_logs、user_solved_problems 与 platforms.pending_full_sync 在同一事务内提交。
//
//   - needAll=true：先删旧 submit_logs，再 upsert 本批，最后按 submit_logs 全量重建物化表
//     （抓回 0 条时物化表一并清空），并复位 pending_full_sync；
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
					"contest",
					"problem",
					"problem_key",
					"lang",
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
				Args: []any{userId, plat.Platform, plat.BindingVersion},
			}}); err != nil {
				return fmt.Errorf("复位 platforms.pending_full_sync 失败: %w", err)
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
	if plat.Platform == spider.CodeForces {
		// CodeForces 抓取器内部已经做了限速和瞬时错误重试，外层再循环会放大 429/502。
		maxRetries = 1
	}
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		count, skipped, err := uc.fetchAndSave(userId, plat, needAll, allowShrink)
		if contestErr := uc.fetchAndSaveContest(userId, plat, needAll, allowShrink); contestErr != nil {
			log.Errorf("Spider: fetchAndSaveContest %s %s 失败: %v", plat.Platform, plat.Username, contestErr)
		}
		if err == nil {
			log.Infof("Spider: %s %s 成功", plat.Platform, plat.Username)
			uc.invalidateCache(userId)
			return count, skipped, nil
		}
		lastErr = err
		// 需要用户处理的明确错误（换绑抓回 0 条 / 平台插件缺失）重试无意义，直接失败。
		if stderrors.Is(err, ErrRebindEmptyFetch) || strings.Contains(err.Error(), "平台") {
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

// 任务状态机（docs/06 §4A）：asynq 是 At-Least-Once，同一 job 可能被重复投递/重试，
// 所有中间态写回都带 WHERE status IN ('queued','running') 条件，
// 保证迟到的写入不会把已经到达终态（success/failed）的任务覆盖回中间态。
// 重试路径由 consumer 先 CAS 把 failed 置回 queued 再调用 LoadData，因此不会误伤正常重试。
const activeJobStatuses = "status IN ('queued','running')"

func (uc *SpiderUseCase) startJob(jobId int64, totalPlatforms int) {
	if jobId <= 0 {
		return
	}
	now := time.Now()
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Updates(map[string]interface{}{
			"status":             "running",
			"started_at":         &now,
			"total_platforms":    int32(totalPlatforms),
			"finished_platforms": int32(0),
			"error":              "",
		}).Error
}

func (uc *SpiderUseCase) finishJob(jobId int64, status string, errText string) {
	if jobId <= 0 {
		return
	}
	now := time.Now()
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Updates(map[string]interface{}{
			"status":      status,
			"error":       errText,
			"finished_at": &now,
		}).Error
}

func (uc *SpiderUseCase) finishPlatform(jobId int64, platform string) {
	if jobId <= 0 {
		return
	}
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Updates(map[string]interface{}{
			"current_platform":   platform,
			"finished_platforms": gorm.Expr("finished_platforms + 1"),
		}).Error
}

func (uc *SpiderUseCase) setCurrentPlatform(jobId int64, platform string) {
	if jobId <= 0 {
		return
	}
	_ = uc.data.DB.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatuses, jobId).
		Update("current_platform", platform).Error
}

func (uc *SpiderUseCase) upsertPlatformStatus(userId int64, plat model.Platform, updates map[string]interface{}) {
	status := model.SpiderSyncStatus{
		UserID:   userId,
		Platform: plat.Platform,
		Username: plat.Username,
	}
	if err := uc.data.DB.Where("user_id = ? AND platform = ?", userId, plat.Platform).FirstOrCreate(&status).Error; err != nil {
		log.Errorf("Spider: sync status firstOrCreate failed: %v", err)
		return
	}
	if err := uc.data.DB.Model(&status).Updates(updates).Error; err != nil {
		log.Errorf("Spider: sync status update failed: %v", err)
	}
}

func (uc *SpiderUseCase) markPlatformRunning(userId int64, plat model.Platform) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"username":        plat.Username,
		"status":          "running",
		"last_started_at": &now,
		"last_error":      "",
	})
}

func (uc *SpiderUseCase) markPlatformSuccess(userId int64, plat model.Platform, count int, skipped int) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"username":            plat.Username,
		"status":              "success",
		"last_finished_at":    &now,
		"last_success_at":     &now,
		"last_fetched_count":  int64(count),
		"last_skipped_count":  int64(skipped),
		"last_error":          "",
		"consecutive_failure": int64(0),
	})
}

func (uc *SpiderUseCase) markPlatformFailed(userId int64, plat model.Platform, err error) {
	now := time.Now()
	uc.upsertPlatformStatus(userId, plat, map[string]interface{}{
		"username":            plat.Username,
		"status":              "failed",
		"last_finished_at":    &now,
		"last_error":          err.Error(),
		"consecutive_failure": gorm.Expr("spider_sync_statuses.consecutive_failure + 1"),
	})
}
func (uc *SpiderUseCase) invalidateCache(userId int64) {
	ctx := context.Background()
	rdb := uc.data.RDB

	// log.Infof("清理缓存")

	// 1. 精确 key，直接删
	_ = rdb.Del(
		ctx,
		fmt.Sprintf("core:submit_log:user:%d", userId),
		"core:submit_log:user:-1",
		fmt.Sprintf("user:%d:lastSubmitTime", userId),
		fmt.Sprintf("statistic:period:%d", userId), // 用户统计缓存
		fmt.Sprintf("statistic:period:-1"),         // 全局统计缓存
		fmt.Sprintf("statistic:platform-period:%d", userId),
		"statistic:platform-period:-1",
		// Contest log 精确 key
		fmt.Sprintf("core:contest_log:user:%d", userId),
	).Err()

	// 2. 模糊前缀，必须 SCAN
	patterns := []string{
		"core:submit_log:detail:*",
		fmt.Sprintf("statistic:heatmap:%d:*:*:*", userId),
		"statistic:heatmap:0:*:*:*",
		// Contest log 相关的模糊 key
		fmt.Sprintf("core:contest_log:user:%d:*", userId),
		"core:contest_log:detail:*",
	}

	for _, pattern := range patterns {
		iter := rdb.Scan(ctx, 0, pattern, 200).Iterator()
		for iter.Next(ctx) {
			key := iter.Val()
			// 用 UNLINK，异步删除，不阻塞
			_ = rdb.Unlink(ctx, key).Err()
		}
		if err := iter.Err(); err != nil {
			log.Errorf("scan pattern %s failed: %v", pattern, err)
		}
	}
}
