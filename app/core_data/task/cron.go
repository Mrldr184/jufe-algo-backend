package task

import (
	"context"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// ExportFileCleaner 清理导出目录中过期文件的最小依赖（由 core_data 模块注入导出服务实现，
// 避免 task 包反向依赖 internal/service）。
type ExportFileCleaner interface {
	CleanupExportFiles() (int, error)
}

type CronTask struct {
	spider        *SpiderTask
	calendar      *ContestCalendarTask
	exportCleaner ExportFileCleaner
	db            *gorm.DB
	// calendarFirstRoundDelay 是赛历首轮延后（默认 30s；单测可缩短）。
	calendarFirstRoundDelay time.Duration
	cron                    *cron.Cron
	stopCh                  chan struct{}
	mu                      sync.RWMutex
}

func NewCronTask(spider *SpiderTask, data *data.Data, calendar *ContestCalendarTask, exportCleaner ExportFileCleaner) *CronTask {
	return &CronTask{
		spider:                  spider,
		db:                      data.DB,
		calendar:                calendar,
		exportCleaner:           exportCleaner,
		calendarFirstRoundDelay: ContestCalendarFirstRoundDelay,
		stopCh:                  make(chan struct{}),
	}
}

func (t *CronTask) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.cron != nil {
		t.cron.Stop()
		t.cron = nil
	}
	close(t.stopCh)
}

// distinctPlatformUserIdsScope 构造"全部已绑定平台用户"的直查语句（docs/06 §4B：
// 单进程单库后直接查 platforms，不再经 user 服务 RPC；ORDER BY user_id 保证处理顺序稳定）。
func distinctPlatformUserIdsScope(db *gorm.DB) *gorm.DB {
	return db.Model(&model.Platform{}).
		Distinct("user_id").
		Order("user_id ASC")
}

// getUserIds 直接查 platforms 表（单进程单体后不再经过 user 服务 RPC）。
func (t *CronTask) getUserIds() []int64 {
	var userIds []int64
	if err := distinctPlatformUserIdsScope(t.db).
		Pluck("user_id", &userIds).Error; err != nil {
		log.Errorf("CronTask: 查询 platforms.user_id 失败: %v", err)
		return make([]int64, 0)
	}
	return userIds
}

func (t *CronTask) Do() {
	t.mu.Lock()
	defer t.mu.Unlock()

	loc, _ := time.LoadLocation("Asia/Shanghai")
	t.cron = cron.New(cron.WithLocation(loc))
	// 卡死任务清理：queued/running 超过阈值置 expired，释放 uq_spider_jobs_active 活跃唯一键。
	// 每 10 分钟跑一次，避免队列阻塞/进程被杀后同范围任务永远建不出来。
	_, _ = t.cron.AddFunc("*/10 * * * *", func() {
		t.spider.ExpireStaleActiveJobsAll()
	})
	// 导出临时文件清理（03 §7.5）：每 10 分钟删除 EXPORT_DIR 中 mtime 超过 24h 的 *.zip/*.tmp；
	// Redis 键靠 TTL 自然过期，不做 SCAN（EXPORT_DIR 默认 ./data/exports）。
	if err := t.registerExportCleanup(); err != nil {
		log.Errorf("CronTask: 注册导出文件清理 cron 失败: %v", err)
	}
	_, _ = t.cron.AddFunc("1 * * * *", func() {
		// 增量查询（kind=cron：全平台增量；换绑待补全量由 bind 合并任务/cron 兜底补投）
		// 获取所有platform表中存在的userid
		userIds := t.getUserIds()
		for _, v := range userIds {
			_, _ = t.spider.Do(v, model.SpiderJobKindCron, "", "cron", 0)
		}
	})
	// C3 赛历：CF/AtCoder 每小时、力扣每 6 小时；注册失败只记日志（不影响既有爬虫 cron）。
	if t.calendar != nil {
		if err := t.calendar.Register(t.cron); err != nil {
			log.Errorf("CronTask: 注册赛历 cron 失败: %v", err)
		}
		go t.startContestCalendarFirstRound()
	}
	t.cron.Start()
}

// registerExportCleanup 注册每 10 分钟清理导出文件的 cron 条目（P2-6：拆成独立方法便于单测断言注册）。
func (t *CronTask) registerExportCleanup() error {
	if t == nil || t.cron == nil || t.exportCleaner == nil {
		return nil
	}
	_, err := t.cron.AddFunc("*/10 * * * *", func() {
		removed, err := t.exportCleaner.CleanupExportFiles()
		if err != nil {
			log.Errorf("CronTask: 清理导出临时文件失败: %v", err)
			return
		}
		if removed > 0 {
			log.Infof("CronTask: 已清理过期导出文件 %d 个", removed)
		}
	})
	return err
}

// startContestCalendarFirstRound 启动后延后 30s 跑一次赛历首轮同步（部署后第一小时页面不空）；
// 停机时 Stop 关闭 stopCh，可取消尚未触发的首轮。
func (t *CronTask) startContestCalendarFirstRound() {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Errorf("CronTask: 赛历首轮同步 panic recovered: %v", recovered)
		}
	}()
	delay := t.calendarFirstRoundDelay
	if delay <= 0 {
		delay = ContestCalendarFirstRoundDelay
	}
	select {
	case <-t.stopCh:
		return
	case <-time.After(delay):
	}
	t.calendar.RunOnce(context.Background())
}
