package core_data

// app/core_data/module.go 是 core_data 模块对 cmd/server 暴露的唯一装配入口。
// 网络层（HTTP）与后台 Worker（RabbitMQ 消费者、cron）都在这里挂载，
// 但模块本身不启动任何协程，直到 StartWorkers 被显式调用。

import (
	"fmt"
	"sync"

	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/event"
	"cwxu-algo/app/core_data/internal/biz/service"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/dal"
	coreserver "cwxu-algo/app/core_data/internal/server"
	coresvc "cwxu-algo/app/core_data/internal/service"
	"cwxu-algo/app/core_data/task"

	_ "cwxu-algo/app/core_data/internal/spider/platform"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 core_data 模块的装配结果。
type Module struct {
	userBridge *userBridgeHolder
	coreBridge *coreBridge
	consumer   *service.Consumer
	cronTask   *task.CronTask

	submitLogService  *coresvc.SubmitLogService
	spiderService     *coresvc.SpiderService
	statisticService  *coresvc.StatisticService
	contestLogService *coresvc.ContestLogService
	bulletinService   *coresvc.BulletinService

	mu      sync.Mutex
	started bool
	stopped bool
}

// NewModule 使用进程内共享的 *gorm.DB / *redis.Client / RabbitMQ 构造 core_data 模块。
// 此时不启动任何 Worker，也不允许在 BindUserBridge 之前触发依赖 user 的调用。
func NewModule(db *gorm.DB, rdb *redis.Client, mq *event.RabbitMQ) (*Module, error) {
	if db == nil {
		return nil, fmt.Errorf("core_data.NewModule: db 为 nil")
	}
	if rdb == nil {
		return nil, fmt.Errorf("core_data.NewModule: rdb 为 nil")
	}
	if mq == nil {
		return nil, fmt.Errorf("core_data.NewModule: rabbitmq 为 nil")
	}

	dataSet := &data.Data{DB: db, RDB: rdb}
	holder := &userBridgeHolder{}

	spiderTask := task.NewSpiderTask(mq, dataSet)
	spiderService := coresvc.NewSpiderService(dataSet, spiderTask)
	spiderDal := dal.NewSpiderDal(dataSet)
	submitLogService := coresvc.NewSubmitLogService(spiderDal, dataSet)
	statisticDal := dal.NewStatisticDal(db, rdb)
	statisticUseCase := service.NewStatisticUseCase(statisticDal, rdb)
	statisticService := coresvc.NewStatistic(statisticUseCase, dataSet)
	contestLogService := coresvc.NewContestLogService(spiderDal, dataSet, holder)
	bulletinDal := dal.NewBulletinDal(dataSet)
	bulletinService := coresvc.NewBulletinService(bulletinDal)

	spiderUseCase := service.NewSpiderUseCase(dataSet)
	consumer := service.NewConsumer(mq, spiderUseCase)
	summaryTask := task.NewSummaryTask(mq)
	cronTask := task.NewCronTask(spiderTask, dataSet, summaryTask)

	return &Module{
		userBridge: holder,
		coreBridge: &coreBridge{
			db:        db,
			rdb:       rdb,
			submitLog: submitLogService,
			spider:    spiderService,
			statistic: statisticService,
		},
		consumer:          consumer,
		cronTask:          cronTask,
		submitLogService:  submitLogService,
		spiderService:     spiderService,
		statisticService:  statisticService,
		contestLogService: contestLogService,
		bulletinService:   bulletinService,
	}, nil
}

// BindUserBridge 注入 user 模块实现；nil 直接报错，保证装配阶段尽早失败。
func (m *Module) BindUserBridge(bridge contracts.UserBridge) error {
	if m == nil || m.userBridge == nil {
		return fmt.Errorf("core_data.BindUserBridge: 模块未初始化")
	}
	return m.userBridge.bind(bridge)
}

// CoreBridge 返回供 user 模块进程内调用的 core_data 能力。
func (m *Module) CoreBridge() contracts.CoreBridge {
	if m == nil {
		return nil
	}
	return m.coreBridge
}

// AgentCoreBridge 返回供可选 agent 模块读取统计数据的只读扩展。
func (m *Module) AgentCoreBridge() contracts.AgentCoreBridge {
	if m == nil {
		return nil
	}
	return m.coreBridge
}

// RegisterHTTP 把 core_data 全部 /v1/core/* 路由注册到单体唯一 HTTP Server。
// 服务实例由模块注入，避免 server 包持有全局可变状态。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	// B3 约定的固定签名 RegisterHTTP(s) 通过 BindCoreServices 注入服务实例。
	coreserver.BindCoreServices(coreserver.CoreServices{
		SubmitLog:  m.submitLogService,
		Spider:     m.spiderService,
		Statistic:  m.statisticService,
		ContestLog: m.contestLogService,
		Bulletin:   m.bulletinService,
	})
	coreserver.RegisterHTTP(s)
}

// StartWorkers 启动 RabbitMQ 消费者与 cron（幂等）。
func (m *Module) StartWorkers() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started || m.stopped {
		return
	}
	m.started = true

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("core_data: consumer panic recovered: %v", r)
			}
		}()
		m.consumer.Consume()
	}()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("core_data: cron panic recovered: %v", r)
			}
		}()
		m.cronTask.Do()
	}()
}

// StopWorkers 停止 cron（幂等）。RabbitMQ 消费者随连接关闭 / 进程退出结束。
func (m *Module) StopWorkers() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return
	}
	m.stopped = true
	if m.started && m.cronTask != nil {
		m.cronTask.Stop()
	}
}
