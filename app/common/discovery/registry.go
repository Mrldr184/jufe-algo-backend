package discovery

import (
	"cwxu-algo/app/common/conf"

	"github.com/go-kratos/kratos/contrib/registry/consul/v2"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/google/wire"
	"github.com/hashicorp/consul/api"
)

type Register struct {
	Reg registry.Registrar
}

func NewConsulRegister(data *conf.Server) *Register {
	client, err := api.NewClient(&api.Config{Address: data.RegDsn})
	if err != nil {
		panic("注册中心链接失败" + err.Error())
	}
	// app 服务端口绑定 127.0.0.1，而 Consul 运行在独立容器中：
	// 默认的 TCP 健康检查会从容器内 dial 127.0.0.1:<port> 并误判为 critical，
	// 服务发现 passingOnly=true 时将拿不到任何实例，导致 user->core_data 等 gRPC 调用超时。
	// 关闭 TCP 检查，仅保留 Kratos 默认的 TTL heartbeat（应用存活时持续续期，
	// 进程退出后停止续期会自动变为 critical 并被摘除）。
	return &Register{Reg: consul.New(client, consul.WithHealthCheck(false))}
}

var ProvideSet = wire.NewSet(NewConsulRegister)
