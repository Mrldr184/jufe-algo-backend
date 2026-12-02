package main

// 显式构造函数装配（替代 4 套 wire_gen.go，docs/06 §3A.1 第 2 点）。
//
// 装配顺序（零循环依赖）：
//  1. 唯一 *gorm.DB（单库 algo）与唯一 *redis.Client；
//  2. migrate.RunUp(ctx, sqlDB, migrations.FS) 执行版本化迁移；
//  3. core_data 模块（此阶段禁止触发任何依赖 user 的调用）；
//  4. user 模块（注入 coreBridge）；
//  5. coreModule.BindUserBridge(userModule.UserBridge())；
//  6. ENABLE_AGENT=1 时才构造可选 agent 模块；
//  7. 启动自检（任一核心依赖缺失即失败并打印名称）；
//  8. 唯一 Kratos HTTP Server：recovery + 现有 JWT 中间件（1B 换 Session），
//     依次注册 user / core_data /（可选）agent 路由；
//  9. 启动后台 Worker，BeforeStop 统一优雅关闭。

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"cwxu-algo/app/agent"
	"cwxu-algo/app/common/conf"
	gormdata "cwxu-algo/app/common/data/gorm"
	"cwxu-algo/app/common/data/migrate"
	redisdata "cwxu-algo/app/common/data/redis"
	"cwxu-algo/app/common/event"
	authutil "cwxu-algo/app/common/utils/auth"
	coredata "cwxu-algo/app/core_data"
	"cwxu-algo/app/user"
	"cwxu-algo/migrations"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// newApp 装配模块化单体并返回 Kratos App 与资源清理函数。
func newApp(bc *conf.Bootstrap, logger log.Logger) (*kratos.App, func(), error) {
	if bc == nil {
		return nil, func() {}, fmt.Errorf("配置为空：无法解析 Bootstrap")
	}
	if bc.Server == nil {
		return nil, func() {}, fmt.Errorf("配置缺失：server")
	}
	if bc.Data == nil {
		return nil, func() {}, fmt.Errorf("配置缺失：data")
	}
	if bc.Data.Database == nil {
		return nil, func() {}, fmt.Errorf("配置缺失：data.database")
	}
	if bc.Data.Redis == nil {
		return nil, func() {}, fmt.Errorf("配置缺失：data.redis")
	}
	jwtSecret, err := authutil.JWTSecretBytes(bc.Server)
	if err != nil {
		return nil, func() {}, fmt.Errorf("JWT 配置无效: %w", err)
	}

	// 1. 唯一 gorm.DB / 底层 sql.DB。
	db := gormdata.InitGorm(bc.Data)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, func() {}, fmt.Errorf("获取底层 sql.DB 失败: %w", err)
	}

	cleanups := make([]func(), 0, 6)
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	cleanups = append(cleanups, func() { _ = sqlDB.Close() })

	// 2. 版本化迁移（唯一入口；业务代码内不再 AutoMigrate / 各自 RunUp）。
	if err := migrate.RunUp(context.Background(), sqlDB, migrations.FS); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("数据库迁移失败: %w", err)
	}

	rdb := redisdata.InitRedis(bc.Data)
	cleanups = append(cleanups, func() { _ = rdb.Close() })

	rabbitMQ, mqCleanup, err := event.NewRabbitMQ(bc.Server)
	if err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("RabbitMQ 初始化失败: %w", err)
	}
	cleanups = append(cleanups, mqCleanup)

	// 3. core_data 先构造（不启动 Worker）。
	coreModule, err := coredata.NewModule(db, rdb, rabbitMQ)
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}

	// 4. user 注入 coreBridge。
	userModule, err := user.NewModule(db, rdb, bc.Server, coreModule.CoreBridge())
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}

	// 5. 立即绑定 userBridge（核心数据侧此后才允许调用用户能力）。
	if err := coreModule.BindUserBridge(userModule.UserBridge()); err != nil {
		cleanup()
		return nil, func() {}, err
	}

	// 6. 可选 agent 模块。
	var agentModule *agent.Module
	if enableAgent() {
		agentModule, err = agent.NewModule(
			db, rdb, rabbitMQ,
			userModule.UserBridge(),
			coreModule.AgentCoreBridge(),
			bc.Smtp, bc.Agent,
		)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
	}

	// 7. 启动自检（移除 Wire 后用运行时断言兜底漏注入）。
	deps := []dependency{
		{name: "db", value: db},
		{name: "rdb", value: rdb},
		{name: "rabbitmq", value: rabbitMQ},
		{name: "coreModule", value: coreModule},
		{name: "userModule", value: userModule},
		{name: "coreModule.CoreBridge()", value: coreModule.CoreBridge()},
		{name: "coreModule.AgentCoreBridge()", value: coreModule.AgentCoreBridge()},
		{name: "userModule.UserBridge()", value: userModule.UserBridge()},
	}
	if agentModule != nil {
		deps = append(deps, dependency{name: "agentModule", value: agentModule})
	}
	if missing := missingDependencies(deps); len(missing) > 0 {
		cleanup()
		return nil, func() {}, fmt.Errorf("启动自检失败：核心依赖缺失 %s", strings.Join(missing, ", "))
	}

	// 8. 唯一 HTTP Server（recovery + JWT）。
	srv := newHTTPServer(bc, jwtSecret)
	userModule.RegisterHTTP(srv)
	coreModule.RegisterHTTP(srv)
	if agentModule != nil {
		agentModule.RegisterHTTP(srv)
	}

	// 9. 后台 Worker。
	coreModule.StartWorkers()
	if agentModule != nil {
		agentModule.StartWorkers()
	}
	cleanups = append(cleanups, func() {
		coreModule.StopWorkers()
		if agentModule != nil {
			agentModule.StopWorkers()
		}
	})

	app := kratos.New(
		kratos.ID(fmt.Sprintf("%s-%s-%s", id, Name, Version)),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Metadata(map[string]string{}),
		kratos.Logger(logger),
		kratos.Server(srv),
		kratos.BeforeStop(func(ctx context.Context) error {
			log.Info("stopping background workers...")
			coreModule.StopWorkers()
			if agentModule != nil {
				agentModule.StopWorkers()
			}
			return nil
		}),
	)
	return app, cleanup, nil
}

// newHTTPServer 构造单体唯一 Kratos HTTP Server。
// 默认监听 127.0.0.1:8000（安全默认值）；实际地址由 server.http.addr 决定。
func newHTTPServer(bc *conf.Bootstrap, jwtSecret []byte) *khttp.Server {
	addr := "127.0.0.1:8000"
	var network string
	opts := []khttp.ServerOption{
		khttp.Middleware(
			recovery.Recovery(),
			user.HTTPMiddleware(jwtSecret),
		),
	}
	if httpConf := bc.Server.GetHttp(); httpConf != nil {
		if httpConf.GetNetwork() != "" {
			network = httpConf.GetNetwork()
		}
		if httpConf.GetAddr() != "" {
			addr = httpConf.GetAddr()
		}
		if httpConf.GetTimeout() != nil {
			opts = append(opts, khttp.Timeout(httpConf.GetTimeout().AsDuration()))
		}
	}
	if network != "" {
		opts = append(opts, khttp.Network(network))
	}
	opts = append(opts, khttp.Address(addr))
	return khttp.NewServer(opts...)
}

// enableAgent 开关只认环境变量 ENABLE_AGENT（默认关闭）。
func enableAgent() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENABLE_AGENT"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

type dependency struct {
	name  string
	value any
}

func isNilValue(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func missingDependencies(deps []dependency) []string {
	missing := make([]string, 0)
	for _, dep := range deps {
		if isNilValue(dep.value) {
			missing = append(missing, dep.name)
		}
	}
	sort.Strings(missing)
	return missing
}
