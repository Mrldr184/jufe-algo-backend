package service

// 本文件是 core_data 侧删除用户数据的唯一入口（contracts.CoreBridge.PurgeUserDataTx 的实现）。
//
// 为什么放在 core_data：
//   - submit_logs / platforms / user_solved_problems / contest_participations / feature_snapshots
//     都是 core_data 专属表；
//   - app/common/contracts/boundary_test.go 会禁止 app/user 出现这些表名。
//
// 事务边界由调用方（app/user 的 DeleteUser）掌控，这里只使用调用方传入的 *gorm.DB，
// 不自行 Begin/Commit，保证 users 软删与 OJ 数据清理 100% 同事务。

import (
	"context"
	"fmt"

	"cwxu-algo/app/core_data/internal/data/model"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// PurgeUserDataTx 在同一事务内删除某用户的全部 core_data 数据。
func PurgeUserDataTx(ctx context.Context, tx *gorm.DB, userID int64) error {
	if tx == nil {
		return fmt.Errorf("purge user data: 事务未初始化")
	}
	if userID <= 0 {
		return fmt.Errorf("purge user data: 非法用户ID %d", userID)
	}

	db := tx.WithContext(ctx)
	// 顺序有意义：先删 platforms（外键级联 spider_sync_statuses），
	// 再删提交与物化数据，最后删快照。
	purges := []struct {
		table string
		value any
	}{
		{table: "platforms", value: &model.Platform{}},
		{table: "submit_logs", value: &model.SubmitLog{}},
		{table: "user_solved_problems", value: &model.UserSolvedProblem{}},
		{table: "user_platform_stats", value: &model.UserPlatformStats{}},
		{table: "user_platform_daily_stats", value: &model.UserPlatformDailyStats{}},
		{table: "contest_participations", value: &model.ContestParticipation{}},
		{table: "feature_snapshots", value: &model.FeatureSnapshot{}},
	}
	for _, purge := range purges {
		if err := db.Where("user_id = ?", userID).Delete(purge.value).Error; err != nil {
			return fmt.Errorf("删除 %s 失败: %w", purge.table, err)
		}
	}
	// 客户端同步数据（审计、分页回执、插件授权）与用户数据同事务清理，避免孤儿 token。
	if err := PurgeClientSyncDataTx(tx, userID, ""); err != nil {
		return err
	}
	return nil
}

// InvalidateUserCache 清理某用户在 core_data 命名空间下的全部 Redis 缓存。
// 逻辑与 SpiderService.invalidateUserStatisticCache 保持一致（提交列表/最近提交/周期统计/热力图）。
func InvalidateUserCache(ctx context.Context, rdb *redis.Client, userID int64) {
	if rdb == nil || userID <= 0 {
		return
	}
	if err := rdb.Del(
		ctx,
		fmt.Sprintf("core:submit_log:user:%d", userID),
		"core:submit_log:user:-1",
		fmt.Sprintf("user:%d:lastSubmitTime", userID),
		fmt.Sprintf("statistic:period:%d", userID),
		"statistic:period:-1",
		fmt.Sprintf("statistic:platform-period:%d", userID),
		"statistic:platform-period:-1",
	).Err(); err != nil {
		log.Errorf("InvalidateUserCache: redis del failed: %v", err)
	}

	for _, pattern := range []string{
		fmt.Sprintf("statistic:heatmap:%d:*:*:*", userID),
		"statistic:heatmap:0:*:*:*",
	} {
		iter := rdb.Scan(ctx, 0, pattern, 200).Iterator()
		for iter.Next(ctx) {
			if err := rdb.Del(ctx, iter.Val()).Err(); err != nil {
				log.Errorf("InvalidateUserCache: redis del pattern=%s key=%s failed: %v", pattern, iter.Val(), err)
			}
		}
		if err := iter.Err(); err != nil {
			log.Errorf("InvalidateUserCache: redis scan pattern=%s failed: %v", pattern, err)
		}
	}
}
