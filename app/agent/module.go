package agent

// app/agent/module.go 是可选 agent 模块（AI 总结）对 cmd/server 暴露的唯一装配入口。
// 默认 ENABLE_AGENT=0 时本模块不会被构造（零 asynq 连接/协程）；ENABLE_AGENT=1 时挂载
// /v1/agent/* 路由与 asynq summary 消费者。全部代码仍随 go build ./... 编译，保证编译兼容。

import (
	"fmt"
	"sync"

	"cwxu-algo/app/agent/internal/agent"
	agentbiz "cwxu-algo/app/agent/internal/biz/service"
	agentdata "cwxu-algo/app/agent/internal/data"
	agentserver "cwxu-algo/app/agent/internal/server"
	agentsvc "cwxu-algo/app/agent/internal/service"
	"cwxu-algo/app/common/conf"
	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/event"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 agent 模块的装配结果。
type Module struct {
	summaryService *agentsvc.SummaryService
	consumer       *agentbiz.Consumer
	asynq          *asynq.Client

	mu      sync.Mutex
	started bool
	stopped bool
	closed  bool
}

// NewModule 构造 agent 模块。userBridge / coreBridge 为进程内只读依赖，nil 直接报错。
// asynq client 在此创建（summary 生产端），server 只在 StartWorkers 启动；StopWorkers 负责释放。
func NewModule(
	db *gorm.DB,
	rdb *redis.Client,
	redisOpt asynq.RedisClientOpt,
	userBridge contracts.UserBridge,
	coreBridge contracts.AgentCoreBridge,
	smtp *conf.SMTP,
	agentConf *conf.Agent,
) (*Module, error) {
	if db == nil {
		return nil, fmt.Errorf("agent.NewModule: db 为 nil")
	}
	if rdb == nil {
		return nil, fmt.Errorf("agent.NewModule: rdb 为 nil")
	}
	if userBridge == nil {
		return nil, fmt.Errorf("agent.NewModule: UserBridge 为 nil")
	}
	if coreBridge == nil {
		return nil, fmt.Errorf("agent.NewModule: AgentCoreBridge 为 nil")
	}

	dataSet := &agentdata.Data{DB: db, RDB: rdb}
	chat := agent.NewChat(agentConf)
	summaryUseCase := agentbiz.NewSummaryUseCase(chat, smtp, userBridge, coreBridge, dataSet)
	asynqClient := event.NewAsynqClient(redisOpt)
	summaryService := agentsvc.NewSummaryService(dataSet, asynqClient)

	return &Module{
		summaryService: summaryService,
		consumer:       agentbiz.NewConsumer(redisOpt, summaryUseCase),
		asynq:          asynqClient,
	}, nil
}

// RegisterHTTP 把 /v1/agent/* 路由注册到单体唯一 HTTP Server（受同一认证中间件保护）。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	agentserver.BindServices(agentserver.Services{Summary: m.summaryService})
	agentserver.RegisterHTTP(s)
}

// StartWorkers 启动 asynq summary 消费者（幂等）；失败返回给 cmd/server 转 fatal。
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

	if err := m.consumer.Start(); err != nil {
		m.mu.Lock()
		m.started = false
		m.mu.Unlock()
		return err
	}
	return nil
}

// StopWorkers 优雅停机（幂等）：关闭 asynq consumer（等待在途 AI 任务完成）。
// 由 Kratos BeforeStop 调用；连接释放见 Close。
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

	if started && m.consumer != nil {
		m.consumer.Shutdown()
	}
}

// Close 释放 asynq client（幂等）。由 cmd/server 的 resources cleanup 在 app.Run 返回后调用。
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

	if m.asynq != nil {
		if err := m.asynq.Close(); err != nil {
			log.Errorf("agent: 关闭 asynq client 失败: %v", err)
		}
	}
}
