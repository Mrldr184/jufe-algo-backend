package service

// 浏览器插件同步（阶段 2）的写库边界：只写 submit_logs + user_solved_problems（以及
// 断点列 platforms.client_sync_head_submit_id / client_sync_completed_at、抓取状态
// spider_sync_statuses、分页回执 client_sync_page_receipts），绝不写 JUXFE 不存在的
// daily_user_stats / user_ac_problems 等 goalgo 表，也不写 user_platform_stats 汇总表。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cwxu-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 同步完成原因（与 v5 §6.3 一致）。
const (
	ClientSyncCompletionCheckpoint = "checkpoint"
	ClientSyncCompletionRemoteEnd  = "remote_end"
	ClientSyncCompletionPageLimit  = "page_limit"
)

// 插件同步写库错误（业务错误码见 v5 §6.2 / §6.3）。
var (
	// ErrClientSyncBindingChanged 同步期间绑定被换绑/解绑，本次会话作废。
	ErrClientSyncBindingChanged = kerrors.Unauthorized("SYNC_BINDING_CHANGED", "绑定已变更，请重新同步")
	// ErrClientSyncRecordsChanged 同一页内容变化，需要客户端从第 1 页重新扫描。
	ErrClientSyncRecordsChanged = kerrors.Conflict("LUOGU_RECORDS_CHANGED", "同步页内容已变化，需要重新扫描")
)

// ClientSyncPageImport 是一页上传的元信息。
type ClientSyncPageImport struct {
	SessionID        string
	Restart          int
	Page             int
	Digest           string
	FirstSubmitID    string
	RemoteCount      int
	PerPage          int
	OJUID            string
	CompletionReason string
	ResponseJSON     string
	CompletedAt      time.Time
}

// ClientSyncPageImportResult 是写库结果。
type ClientSyncPageImportResult struct {
	// PageInserted 本页真正新增的 submit_logs 条数（重复上传同一页为 0）。
	PageInserted int64
	// DigestMatched=false 表示同页回执已存在但内容 digest 不同，需要重新扫描。
	DigestMatched bool
}

// ImportClientSyncPage 把插件上传的一页提交写入数据库。
//
// 幂等：分页回执 (session_id, restart, page) 先查后写；重复上传同页不会重复计数，
// 同页 digest 不一致返回 ErrClientSyncRecordsChanged 由上层触发 restart。
// 事务：submit_logs upsert + user_solved_problems 增量重算 + 断点/状态更新同一事务。
func (uc *SpiderUseCase) ImportClientSyncPage(ctx context.Context, userID int64, platform string, generation int64, logs []model.SubmitLog, meta ClientSyncPageImport) (ClientSyncPageImportResult, error) {
	result := ClientSyncPageImportResult{DigestMatched: true}
	if uc == nil || uc.data == nil || uc.data.DB == nil {
		return result, fmt.Errorf("client sync import: 数据库未初始化")
	}
	err := uc.data.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 绑定代数校验：换绑后旧会话必须立即失效，不能把旧账号数据写到新绑定上。
		var binding model.Platform
		if err := tx.Select("id", "binding_version").
			Where("user_id = ? AND platform = ?", userID, platform).
			First(&binding).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrClientSyncBindingChanged
			}
			return err
		}
		if int64(binding.BindingVersion) != generation {
			return ErrClientSyncBindingChanged
		}

		// 2. 分页回执：已存在同页回执时做幂等 / digest 校验。
		var receipt model.ClientSyncPageReceipt
		receiptErr := tx.Where("session_id = ? AND restart = ? AND page = ?", meta.SessionID, meta.Restart, meta.Page).
			First(&receipt).Error
		switch {
		case receiptErr == nil:
			if receipt.Digest != meta.Digest {
				result.DigestMatched = false
				return ErrClientSyncRecordsChanged
			}
			return nil
		case !errors.Is(receiptErr, gorm.ErrRecordNotFound):
			return receiptErr
		}
		if err := tx.Create(&model.ClientSyncPageReceipt{
			SessionID:    meta.SessionID,
			Restart:      meta.Restart,
			Page:         meta.Page,
			Digest:       meta.Digest,
			ResponseJSON: meta.ResponseJSON,
			CreatedAt:    meta.CompletedAt,
		}).Error; err != nil {
			return err
		}

		// 3. submit_logs 只写真实明细：ON CONFLICT DO NOTHING 保证重复上传同页不重复计数。
		if len(logs) > 0 {
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "user_id"}, {Name: "platform"}, {Name: "submit_id"}},
				DoNothing: true,
			}).CreateInBatches(&logs, spiderInsertBatchSize)
			if res.Error != nil {
				return res.Error
			}
			result.PageInserted = res.RowsAffected
		}

		// 4. user_solved_problems 只按本页涉及的 problem_key 精确重算（与阶段 1 同一口径）。
		if keys := affectedProblemKeys(logs); len(keys) > 0 {
			if err := execStatementsTx(tx, solvedProblemsIncrementalStatements(userID, platform, keys)); err != nil {
				return fmt.Errorf("增量重算 user_solved_problems 失败: %w", err)
			}
		}

		// 5. 完成时更新断点与完成时间，并把抓取状态写为 success
		//    （不写 last_started_at；每小时 cron 已过滤洛谷/QOJ，不会覆盖）。
		if meta.CompletionReason == "" {
			return nil
		}
		if err := tx.Exec(
			"UPDATE platforms SET client_sync_head_submit_id = ?, client_sync_completed_at = NOW(), updated_at = NOW() "+
				"WHERE user_id = ? AND platform = ? AND binding_version = ?",
			meta.FirstSubmitID, userID, platform, generation,
		).Error; err != nil {
			return err
		}
		return tx.Exec(
			"INSERT INTO spider_sync_statuses (user_id, platform, username, status, last_error, last_fetched_count, "+
				"last_skipped_count, consecutive_failure, last_success_at, created_at, updated_at) "+
				"VALUES (?, ?, ?, 'success', '', ?, 0, 0, NOW(), NOW(), NOW()) "+
				"ON CONFLICT (user_id, platform) DO UPDATE SET "+
				"username = EXCLUDED.username, status = 'success', last_error = '', "+
				"last_fetched_count = spider_sync_statuses.last_fetched_count + EXCLUDED.last_fetched_count, "+
				"last_skipped_count = 0, consecutive_failure = 0, last_success_at = NOW(), updated_at = NOW()",
			userID, platform, meta.OJUID, result.PageInserted,
		).Error
	})
	if err != nil {
		return ClientSyncPageImportResult{DigestMatched: err == ErrClientSyncRecordsChanged}, err
	}
	return result, nil
}

// PurgeClientSyncDataTx 在调用方事务内清理某用户（某平台）的插件同步数据：
// 审计表、分页回执与插件授权。platform 为空表示清理该用户全部平台。
//
// 说明：plugin_authorizations 由 user 模块拥有（迁移 0005），但 v5 §6.3 要求
// 换绑/解绑/删号时与断点、回执在同一个事务里清理授权，否则会出现"绑定已换、旧 token 仍可同步"。
// 为避免 core_data 反向依赖 user 的 internal 包，这里直接按表名清理，且仅此一处；
// contracts/boundary_test.go 只约束 app/user 不碰 core_data 表，不覆盖本方向。
func PurgeClientSyncDataTx(tx *gorm.DB, userID int64, platform string) error {
	if tx == nil {
		return fmt.Errorf("purge client sync: 事务未初始化")
	}
	if userID <= 0 {
		return fmt.Errorf("purge client sync: 非法用户ID %d", userID)
	}
	db := tx
	if platform != "" {
		sub := db.Model(&model.ClientSyncAudit{}).Select("session_id").
			Where("user_id = ? AND platform = ?", userID, platform)
		if err := db.Where("session_id IN (?)", sub).Delete(&model.ClientSyncPageReceipt{}).Error; err != nil {
			return fmt.Errorf("删除 client_sync_page_receipts 失败: %w", err)
		}
		if err := db.Where("user_id = ? AND platform = ?", userID, platform).
			Delete(&model.ClientSyncAudit{}).Error; err != nil {
			return fmt.Errorf("删除 client_sync_audits 失败: %w", err)
		}
		return db.Exec("DELETE FROM \"plugin_authorizations\" WHERE user_id = ? AND platform = ?", userID, platform).Error
	}
	sub := db.Model(&model.ClientSyncAudit{}).Select("session_id").Where("user_id = ?", userID)
	if err := db.Where("session_id IN (?)", sub).Delete(&model.ClientSyncPageReceipt{}).Error; err != nil {
		return fmt.Errorf("删除 client_sync_page_receipts 失败: %w", err)
	}
	if err := db.Where("user_id = ?", userID).Delete(&model.ClientSyncAudit{}).Error; err != nil {
		return fmt.Errorf("删除 client_sync_audits 失败: %w", err)
	}
	return db.Exec("DELETE FROM \"plugin_authorizations\" WHERE user_id = ?", userID).Error
}
