package agent

// app/agent/module.go 是可选 agent 模块（AI 总结）对 cmd/server 暴露的唯一装配入口。
// 默认 ENABLE_AGENT=0 时本模块不会被构造；ENABLE_AGENT=1 时挂载 /v1/agent/* 路由与
// RabbitMQ summary 消费者。全部代码仍随 go build ./... 编译，保证编译兼容。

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
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 agent 模块的装配结果。
type Module struct {
	summaryService *agentsvc.SummaryService
	consumer       *agentbiz.Consumer

	mu      sync.Mutex
	started bool
}

// NewModule 构造 agent 模块。userBridge / coreBridge 为进程内只读依赖，nil 直接报错。
func NewModule(
	db *gorm.DB,
	rdb *redis.Client,
	mq *event.RabbitMQ,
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
	if mq == nil {
		return nil, fmt.Errorf("agent.NewModule: rabbitmq 为 nil")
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
	summaryService := agentsvc.NewSummaryService(dataSet, mq)

	return &Module{
		summaryService: summaryService,
		consumer:       agentbiz.NewConsumer(mq, summaryUseCase),
	}, nil
}

// RegisterHTTP 把 /v1/agent/* 路由注册到单体唯一 HTTP Server（受同一认证中间件保护）。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	agentserver.BindServices(agentserver.Services{Summary: m.summaryService})
	agentserver.RegisterHTTP(s)
}

// StartWorkers 启动 summary 消费者（幂等）。
func (m *Module) StartWorkers() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return
	}
	m.started = true
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("agent: consumer panic recovered: %v", r)
			}
		}()
		m.consumer.Consume()
	}()
}

// StopWorkers 为对称接口；summary 消费者没有优雅停止通道，随进程退出结束。
func (m *Module) StopWorkers() {}
