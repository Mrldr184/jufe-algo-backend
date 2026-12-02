package service

import (
	"context"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	stderrors "errors"
	"fmt"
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

	err = uc.data.DB.Transaction(func(tx *gorm.DB) error {
		if needAll {
			if err := tx.Where("user_id = ? AND platform = ?", userId, plat.Platform).Delete(&model.SubmitLog{}).Error; err != nil {
				return err
			}
		}
		if len(tmp) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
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
		}).
			CreateInBatches(&tmp, spiderInsertBatchSize).Error
	})
	return len(tmp), skipped, err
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

func (uc *SpiderUseCase) fetchAndSaveContest(userId int64, plat model.Platform, needAll bool) error {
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

		// 3. 全量刷新先清空该用户该平台的旧参赛记录，再按本次抓取结果重建。
		if needAll {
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
		if contestErr := uc.fetchAndSaveContest(userId, plat, needAll); contestErr != nil {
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
