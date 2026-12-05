package server

import (
	"jufe-algo/api/agent/v1/summary"
	"jufe-algo/app/agent/internal/service"
	"sync/atomic"

	"github.com/go-kratos/kratos/v2/transport/http"
)

// Services 汇总 agent 模块装配好的 HTTP 服务实现。
type Services struct {
	Summary *service.SummaryService
}

var boundServices atomic.Pointer[Services]

// BindServices 登记 agent 的 HTTP 服务集合；必须在 RegisterHTTP 之前调用。
func BindServices(services Services) {
	boundServices.Store(&services)
}

// RegisterHTTP 把 /v1/agent/* 路由注册到单体唯一 HTTP Server。
// recovery 与 Cookie 会话中间件由 cmd/server 统一挂载，agent 路由天然受同一认证中间件保护。
func RegisterHTTP(s *http.Server) {
	services := boundServices.Load()
	if services == nil {
		panic("agent: 调用 server.RegisterHTTP 之前必须先 server.BindServices(server.Services{...})")
	}
	summary.RegisterSummaryHTTPServer(s, services.Summary)
}
