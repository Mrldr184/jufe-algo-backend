package core_data

// app/core_data/module.go 是 core_data 模块对 cmd/server 暴露的唯一装配入口。
// 网络层（HTTP）与后台 Worker（asynq 消费者、cron）都在这里挂载，
// 但模块本身不启动任何协程，直到 StartWorkers 被显式调用。

import (
	"fmt"
	"sync"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/biz/service"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	coreserver "jufe-algo/app/core_data/internal/server"
	coresvc "jufe-algo/app/core_data/internal/service"
	"jufe-algo/app/core_data/task"

	_ "jufe-algo/app/core_data/internal/spider/calendar"
	_ "jufe-algo/app/core_data/internal/spider/platform"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 core_data 模块的装配结果。
type Module struct {
	userBridge     *userBridgeHolder
	coreBridge     *coreBridge
	consumer       *service.Consumer
	exportConsumer *service.ExportConsumer
	cronTask       *task.CronTask
	asynq          *asynq.Client
	inspector      *asynq.Inspector

	submitLogService  *coresvc.SubmitLogService
	spiderService     *coresvc.SpiderService
	statisticService  *coresvc.StatisticService
	contestLogService *coresvc.ContestLogService
	bulletinService   *coresvc.BulletinService
	clientSyncService *coresvc.ClientSyncService
	taskService       *coresvc.TaskService
	cultureService    *coresvc.CultureService
	contestCalendar   *coresvc.ContestCalendarService
	exportService     *coresvc.ExportService

	mu      sync.Mutex
	started bool
	stopped bool
	closed  bool
}

// NewModule 使用进程内共享的 *gorm.DB / *redis.Client 与 asynq 连接参数构造 core_data 模块。
// asynq client / inspector / server 全部在模块内部按需创建（server 只在 StartWorkers 时启动），
// 因此构造阶段零后台协程；调用方必须在模块生命周期结束时调用 StopWorkers 释放 Redis 连接。
func NewModule(db *gorm.DB, rdb *redis.Client, redisOpt asynq.RedisClientOpt) (*Module, error) {
	if db == nil {
		return nil, fmt.Errorf("core_data.NewModule: db 为 nil")
	}
	if rdb == nil {
		return nil, fmt.Errorf("core_data.NewModule: rdb 为 nil")
	}

	dataSet := &data.Data{DB: db, RDB: rdb}
	holder := &userBridgeHolder{}
	asynqClient := event.NewAsynqClient(redisOpt)
	asynqInspector := event.NewAsynqInspector(redisOpt)

	spiderTask := task.NewSpiderTask(asynqClient, dataSet)
	spiderService := coresvc.NewSpiderService(dataSet, spiderTask, asynqInspector)
	spiderDal := dal.NewSpiderDal(dataSet)
	submitLogService := coresvc.NewSubmitLogService(spiderDal, dataSet)
	statisticDal := dal.NewStatisticDal(db, rdb)
	statisticUseCase := service.NewStatisticUseCase(statisticDal, rdb)
	statisticService := coresvc.NewStatistic(statisticUseCase, dataSet, holder)
	contestLogService := coresvc.NewContestLogService(spiderDal, dataSet, holder)
	bulletinDal := dal.NewBulletinDal(dataSet)
	bulletinService := coresvc.NewBulletinService(bulletinDal)

	spiderUseCase := service.NewSpiderUseCase(dataSet)
	// 阶段 2 插件同步：validator=userBridgeHolder（B2 的 ValidatePluginToken），importer=spiderUseCase。
	clientSyncService := coresvc.NewClientSyncService(db, rdb, holder, spiderUseCase)
	spiderService.BindClientSyncPurger(clientSyncService)
	// 二期 B3 任务系统：组织成员解析通过延迟绑定的 contracts.UserBridge（user 模块尚未构造）。
	taskService := coresvc.NewTaskService(dataSet, holder)
	// 二期 B4 文化板块：作者名/荣誉成员展示名走延迟绑定的 contracts.UserBridge。
	cultureService := coresvc.NewCultureService(dataSet, holder)
	// C3 平台赛历：contest_calendar 查询 + CF/AtCoder/力扣 cron（抓取器由 calendar 包 init 注册）。
	contestCalendarDal := dal.NewContestCalendarDal(dataSet)
	contestCalendarService := coresvc.NewContestCalendarService(contestCalendarDal)
	contestCalendarTask := task.NewContestCalendarTask(contestCalendarDal)
	// 历史做题记录导出：成员/学号解析走延迟绑定的 contracts.OrgBridge（holder 实现 UserBridge 内嵌 OrgBridge）；
	// 异步任务用 Redis hash + EXPORT_DIR 文件（零迁移），独立 asynq.Server 并发 1。
	exportJobStore := coresvc.NewExportJobStore(rdb)
	exportService := coresvc.NewExportService(dataSet, holder, asynqClient, exportJobStore)
	exportConsumer := service.NewExportConsumer(redisOpt, exportService)
	consumer := service.NewConsumer(redisOpt, spiderUseCase, db)
	cronTask := task.NewCronTask(spiderTask, dataSet, contestCalendarTask, exportService)

	return &Module{
		userBridge: holder,
		coreBridge: &coreBridge{
			db:         db,
			rdb:        rdb,
			submitLog:  submitLogService,
			spider:     spiderService,
			clientSync: clientSyncService,
		},
		consumer:          consumer,
		exportConsumer:    exportConsumer,
		cronTask:          cronTask,
		asynq:             asynqClient,
		inspector:         asynqInspector,
		submitLogService:  submitLogService,
		spiderService:     spiderService,
		statisticService:  statisticService,
		contestLogService: contestLogService,
		bulletinService:   bulletinService,
		clientSyncService: clientSyncService,
		taskService:       taskService,
		cultureService:    cultureService,
		contestCalendar:   contestCalendarService,
		exportService:     exportService,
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

// RegisterHTTP 把 core_data 全部 /v1/core/* 路由注册到单体唯一 HTTP Server。
// 服务实例由模块注入，避免 server 包持有全局可变状态。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	// B3 约定的固定签名 RegisterHTTP(s) 通过 BindCoreServices 注入服务实例。
	coreserver.BindCoreServices(coreserver.CoreServices{
		SubmitLog:       m.submitLogService,
		Spider:          m.spiderService,
		Statistic:       m.statisticService,
		ContestLog:      m.contestLogService,
		Bulletin:        m.bulletinService,
		ClientSync:      m.clientSyncService,
		Task:            m.taskService,
		Culture:         m.cultureService,
		ContestCalendar: m.contestCalendar,
		Export:          m.exportService,
	})
	coreserver.RegisterHTTP(s)
}

// StartWorkers 启动 asynq spider 消费者与 cron（幂等）。
// asynq.Server 启动失败必须返回错误，由 cmd/server 转为 fatal（避免"HTTP 起来了但队列没人消费"的假健康）。
func (m *Module) StartWorkers() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.started || m.stopped {
		m.mu.Unlock()
		return nil
	}
	m.started = true
	m.mu.Unlock()

	// 启动先清一次 EXPORT_DIR（停机期间可能堆积过期文件；03 §7.5）。
	if m.exportService != nil {
		if removed, err := m.exportService.CleanupExportFiles(); err != nil {
			log.Warnf("core_data: 启动清理导出文件失败（不影响启动）: %v", err)
		} else if removed > 0 {
			log.Infof("core_data: 启动清理过期导出文件 %d 个", removed)
		}
	}

	if err := m.consumer.Start(); err != nil {
		m.mu.Lock()
		m.started = false
		m.mu.Unlock()
		return err
	}

	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		// 与 StopWorkers 竞争：已进入停机流程，立刻关掉刚启动的消费者。
		m.consumer.Shutdown()
		return nil
	}

	// 导出消费者启动失败不 fatal（03 §16 第 2 条）：记 error 并把异步接口降级为 503，
	// 不能因为新增能力拖垮主站；EXPORT_ENABLED=false 时直接跳过。
	if m.exportConsumer != nil {
		if m.exportService != nil {
			if err := m.exportService.AsyncAvailable(); err != nil {
				log.Warnf("core_data: 异步导出不可用（EXPORT_ENABLED=false 或 EXPORT_DIR 不可写），跳过导出消费者")
			} else if err := m.exportConsumer.Start(); err != nil {
				log.Errorf("core_data: 导出消费者启动失败，异步导出降级 503: %v", err)
				m.exportService.MarkAsyncUnavailable(err)
			}
		} else if err := m.exportConsumer.Start(); err != nil {
			log.Errorf("core_data: 导出消费者启动失败，异步导出降级 503: %v", err)
		}
	}

	m.mu.Lock()
	stopped = m.stopped
	m.mu.Unlock()
	if stopped {
		if m.exportConsumer != nil {
			m.exportConsumer.Shutdown()
		}
		m.consumer.Shutdown()
		return nil
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("core_data: cron panic recovered: %v", r)
			}
		}()
		m.cronTask.Do()
	}()
	return nil
}

// StopWorkers 优雅停机（幂等）：先停 cron，再关 asynq consumer（等待在途任务完成）。
// 由 Kratos BeforeStop 调用；此时 HTTP 仍在收尾，因此不释放 asynq 连接（见 Close）。
func (m *Module) StopWorkers() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	started := m.started
	m.mu.Unlock()

	if started {
		if m.cronTask != nil {
			m.cronTask.Stop()
		}
		if m.exportConsumer != nil {
			m.exportConsumer.Shutdown()
		}
		if m.consumer != nil {
			m.consumer.Shutdown()
		}
	}
}

// Close 释放 asynq 连接（幂等）。由 cmd/server 的 resources cleanup 在 app.Run 返回后调用。
func (m *Module) Close() {
	if m == nil {
		return
	}
	m.StopWorkers()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()

	if m.inspector != nil {
		_ = m.inspector.Close()
	}
	if m.asynq != nil {
		if err := m.asynq.Close(); err != nil {
			log.Errorf("core_data: 关闭 asynq client 失败: %v", err)
		}
	}
}
