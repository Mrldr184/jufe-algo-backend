package task

import (
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

type CronTask struct {
	spider  *SpiderTask
	summary *SummaryTask
	db      *gorm.DB
	cron    *cron.Cron
	stopCh  chan struct{}
	mu      sync.RWMutex
}

func NewCronTask(spider *SpiderTask, data *data.Data, summary *SummaryTask) *CronTask {
	return &CronTask{
		spider:  spider,
		db:      data.DB,
		summary: summary,
		stopCh:  make(chan struct{}),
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

// getUserIds 直接查 platforms 表（单进程单体后不再经过 user 服务 RPC）。
func (t *CronTask) getUserIds() []int64 {
	var userIds []int64
	if err := t.db.Model(&model.Platform{}).
		Distinct("user_id").
		Order("user_id ASC").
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
	_, _ = t.cron.AddFunc("1 * * * *", func() {
		// 增量查询
		// 获取所有platform表中存在的userid
		userIds := t.getUserIds()
		for _, v := range userIds {
			_, _ = t.spider.Do(v, false, "cron", 0, "", false)
		}
	})
	_, _ = t.cron.AddFunc("30 7 * * *", func() {
		// 早7点半进行一次总结
		userIds := t.getUserIds()
		for _, v := range userIds {
			t.summary.Do(v, "PersonalLastDay")
		}
	})
	_, _ = t.cron.AddFunc("1 6,9,12,15,18,21,0 * * *", func() {
		// 每6 9 12 15 18 21 24 进行一次总结
		userIds := t.getUserIds()
		for _, v := range userIds {
			t.summary.Do(v, "PersonalRecent")
		}
	})
	t.cron.Start()
}
