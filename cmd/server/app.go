package main

// 显式构造函数装配（替代 4 套 wire_gen.go，docs/06 §3A.1 第 2 点）。
//
// 装配顺序（零循环依赖）：
//  1. 唯一 *gorm.DB（单库 algo）；C0 起由 initDatabase 与 -migrate 模式共用；
//  2. migrate.CheckV1Schema(ctx, sqlDB) 校验 schema 版本 + v1 结构签名（启动不跑迁移）；
//  3. 唯一 *redis.Client 与会话/队列依赖；
//  4. core_data 模块（此阶段禁止触发任何依赖 user 的调用）；
//  5. user 模块（注入 coreBridge）；
//  6. coreModule.BindUserBridge(userModule.UserBridge())；
//  7. ENABLE_AGENT=1 时才构造可选 agent 模块；
//  8. 启动自检（任一核心依赖缺失即失败并打印名称）；
//  9. 唯一 Kratos HTTP Server：recovery + Session 鉴权中间件（1B 路线 A：
//     HttpOnly Cookie + Redis 会话，全站白名单仅登录/注册/登出），
//     依次注册 user / core_data /（可选）agent 路由；
// 10. 启动后台 Worker，BeforeStop 统一优雅关闭。

import (
	"context"
	"database/sql"
	"fmt"
	nethttp "net/http"
	"os"
	"reflect"
	"sort"
	"strings"

	"jufe-algo/app/agent"
	"jufe-algo/app/common/conf"
	gormdata "jufe-algo/app/common/data/gorm"
	"jufe-algo/app/common/data/migrate"
	redisdata "jufe-algo/app/common/data/redis"
	"jufe-algo/app/common/event"
	authutil "jufe-algo/app/common/utils/auth"
	"jufe-algo/app/common/utils/session"
	coredata "jufe-algo/app/core_data"
	"jufe-algo/app/user"
	"jufe-algo/migrations"

	"github.com/alexedwards/scs/v2"
	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/middleware/selector"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// newApp 装配模块化单体并返回 Kratos App 与资源清理函数。
func newApp(bc *conf.Bootstrap, logger log.Logger) (*kratos.App, func(), error) {
	if err := validateAppBootstrap(bc); err != nil {
		return nil, func() {}, err
	}

	// 1. 唯一 gorm.DB / 底层 sql.DB（与 -migrate 模式共用 initDatabase）。
	db, sqlDB, dbCleanup, err := initDatabase(bc)
	if err != nil {
		return nil, func() {}, err
	}

	cleanups := make([]func(), 0, 6)
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	cleanups = append(cleanups, dbCleanup)

	// 2. 启动只校验 schema 版本 + v1 结构签名，不再执行迁移（C0；15 决策 11 / §8、18 D9）。
	//    校验失败必须 fail-fast：缺失/落后/结构与 v1 不符时打印当前版本与差异，并提示
	//    -migrate / deploy/scripts/rebuild-db-v1.sh（见 migrate.CheckV1Schema 报错文案）。
	if err := migrate.CheckV1Schema(context.Background(), sqlDB); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("数据库 schema 校验失败，服务拒绝启动（启动期不再自动迁移）: %w", err)
	}

	// 2.1 初始管理员引导（spec §6.3 / R24）：BOOTSTRAP_ADMIN_USERNAME/PASSWORD 幂等创建 role2；
	//     未配置时安静跳过，日志不打印密码。
	if err := user.EnsureBootstrapAdmin(context.Background(), db, os.Getenv("BOOTSTRAP_ADMIN_USERNAME"), os.Getenv("BOOTSTRAP_ADMIN_PASSWORD"), logger); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("初始管理员创建失败: %w", err)
	}

	rdb := redisdata.InitRedis(bc.Data)
	cleanups = append(cleanups, func() { _ = rdb.Close() })

	// 2.5 单体唯一的服务端会话管理器（存储复用同一个 Redis 客户端，前缀 auth:sess:）。
	sm := session.NewSessionManager(rdb)

	// 2.6 asynq（Redis 队列）连接参数：与业务缓存复用同一个 Redis（DB 0），替代 RabbitMQ。
	// asynq client / server 均由模块内部按需创建，StopWorkers 负责释放连接。
	asynqRedisOpt := event.RedisOptFromConf(bc.Data)

	// 3. core_data 先构造（不启动 Worker）。
	coreModule, err := coredata.NewModule(db, rdb, asynqRedisOpt)
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}

	// 4. user 注入 coreBridge 与会话管理器。
	userModule, err := user.NewModule(db, rdb, sm, coreModule.CoreBridge())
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
			db, rdb, asynqRedisOpt,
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
		{name: "sessionManager", value: sm},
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

	// 8. 唯一 HTTP Server（recovery + Session 鉴权）。
	srv := newHTTPServer(bc, sm, rdb)
	userModule.RegisterHTTP(srv)
	coreModule.RegisterHTTP(srv)
	if agentModule != nil {
		agentModule.RegisterHTTP(srv)
	}

	// 9. 后台 Worker。asynq.Server 启动失败必须 fatal：
	//    否则 HTTP 已经对外服务但队列无人消费，健康检查会误判为正常。
	if err := coreModule.StartWorkers(); err != nil {
		cleanup()
		return nil, func() {}, err
	}
	if agentModule != nil {
		if err := agentModule.StartWorkers(); err != nil {
			coreModule.StopWorkers()
			cleanup()
			return nil, func() {}, err
		}
	}
	// cleanup 在 app.Run 返回后执行：此时 worker 已由 BeforeStop 优雅停止，这里只释放 asynq 连接。
	cleanups = append(cleanups, func() {
		coreModule.Close()
		if agentModule != nil {
			agentModule.Close()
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

// validateAppBootstrap 校验正常启动所需的配置段。
// -migrate 模式不需要 server/redis 配置（只连库），因此单独拆开，不拖累发布迁移。
func validateAppBootstrap(bc *conf.Bootstrap) error {
	if bc == nil {
		return fmt.Errorf("配置为空：无法解析 Bootstrap")
	}
	if bc.Server == nil {
		return fmt.Errorf("配置缺失：server")
	}
	if bc.Data == nil {
		return fmt.Errorf("配置缺失：data")
	}
	if bc.Data.Database == nil {
		return fmt.Errorf("配置缺失：data.database")
	}
	if bc.Data.Redis == nil {
		return fmt.Errorf("配置缺失：data.redis")
	}
	return nil
}

// initDatabase 初始化唯一 *gorm.DB 与其底层 *sql.DB，不初始化 Redis / HTTP / worker。
//
// 正常启动（newApp）与发布迁移（runPublishMigration）共用；调用方负责执行返回的 cleanup。
// gormdata.InitGorm 以 panic 表达连接/配置失败，这里 recover 成普通 error，
// 让 -migrate 模式能用非 0 退出码干净失败、不打印堆栈。
func initDatabase(bc *conf.Bootstrap) (db *gorm.DB, sqlDB *sql.DB, cleanup func(), err error) {
	cleanup = func() {}
	defer func() {
		if r := recover(); r != nil {
			db, sqlDB, cleanup, err = nil, nil, func() {}, fmt.Errorf("初始化数据库连接失败: %v", r)
		}
	}()
	if bc == nil {
		return nil, nil, cleanup, fmt.Errorf("配置为空：无法解析 Bootstrap")
	}
	if bc.Data == nil {
		return nil, nil, cleanup, fmt.Errorf("配置缺失：data")
	}
	if bc.Data.Database == nil {
		return nil, nil, cleanup, fmt.Errorf("配置缺失：data.database")
	}

	db = gormdata.InitGorm(bc.Data)
	sqlDB, err = db.DB()
	if err != nil {
		return nil, nil, cleanup, fmt.Errorf("获取底层 sql.DB 失败: %w", err)
	}
	cleanup = func() { _ = sqlDB.Close() }
	return db, sqlDB, cleanup, nil
}

// runPublishMigration 是 -migrate 模式的唯一入口（发布窗口）：
//   - 只连接数据库，不初始化 Redis / HTTP / 后台 worker；
//   - 前置断言只允许空库 / 受管空库 / 已恰为 v1 的库，旧库明确失败；
//   - 执行 0001 v1 基线迁移后再次校验版本 + 签名，失败返回 error（main 以非 0 退出）。
func runPublishMigration(bc *conf.Bootstrap, logger log.Logger) error {
	// logger 已由 main 带上 service.id/name/version，这里不再重复追加（避免日志字段重复）。
	helper := log.NewHelper(logger)
	helper.Info("-migrate 模式：只连接数据库执行一次性发布迁移，不启动 Redis/HTTP/worker")

	_, sqlDB, cleanup, err := initDatabase(bc)
	if err != nil {
		return err
	}
	defer cleanup()

	if err := migrate.RunPublishMigration(context.Background(), sqlDB, migrations.FS); err != nil {
		return err
	}
	helper.Info("发布迁移完成：goose 已应用迁移恰为 version=1，v1 结构签名校验通过，可以启动服务")
	return nil
}

// newHTTPServer 构造单体唯一 Kratos HTTP Server。
// 默认监听 127.0.0.1:8000（安全默认值）；实际地址由 server.http.addr 决定。
//
// 1B 路线 A 挂载顺序：
//  1. http.Filter(csrfProt.Handler, sm.LoadAndSave)：CSRF（Go 标准库 Fetch Metadata/Origin
//     校验）+ 从 Cookie 加载/保存服务端会话（scs，Redis 存储）；
//  2. http.Middleware(recovery, selector(SessionAuthMiddleware))：全站强制登录，
//     白名单仅 Login/Register/Logout 三个 operation。
func newHTTPServer(bc *conf.Bootstrap, sm *scs.SessionManager, rdb *redis.Client) *khttp.Server {
	addr := "127.0.0.1:8000"
	var network string
	// Go 1.25+ 标准库 CSRF 防护：安全方法（GET/HEAD/OPTIONS）一律放行，
	// 浏览器跨站请求按 Sec-Fetch-Site / Origin 拒绝，非浏览器客户端（curl 等）无跨站语义照常放行。
	csrfProt := nethttp.NewCrossOriginProtection()
	// 阶段 2（v5 §6.10）：三条无 Cookie 的插件 POST 接口必须精确豁免 CSRF。
	// pattern 必须是后端真实 /v1/... 路径（Nginx 已把 /api/ 重写成 /v1/，写 /api/ 永不命中）；
	// status 是 GET 安全方法，自动放行。pattern 与 operation 白名单互不替代。
	for _, pattern := range csrfBypassPatterns() {
		csrfProt.AddInsecureBypassPattern(pattern)
	}
	opts := []khttp.ServerOption{
		khttp.Filter(csrfProt.Handler, sm.LoadAndSave),
		khttp.Middleware(
			recovery.Recovery(),
			selector.Server(authutil.SessionAuthMiddleware(sm, rdb)).Match(authWhiteListMatcher()).Build(),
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

// csrfBypassPatterns 返回 CSRF 精确豁免的 3 条插件 POST 接口（v5 §6.10 第 2 条）。
// 必须使用后端真实 /v1/... 路径；新增/修改时同步改 TestCSRFBypassPatterns。
func csrfBypassPatterns() []string {
	return []string{
		"POST /v1/user/plugin/luogu/token",
		"POST /v1/core/spider/luogu-sync/start",
		"POST /v1/core/spider/luogu-sync/page",
	}
}

// authWhiteListOperations 返回全站鉴权白名单 operation 集合（恰好 9 项）：
// 登录 / 注册(教师) / 学生认领注册 / 登出 4 个公开接口 + 插件 Token + claim-code 兜底 + B3 三个同步接口
// （ClientSyncStart/Status/Page）。占位项先入白名单而不挂路由是安全的：没有路由就匹配不到 operation，
// 不会放行任何真实请求；接线时必须复用 auth 包的同一组常量，避免拼错导致 401。
func authWhiteListOperations() map[string]struct{} {
	return map[string]struct{}{
		authutil.OperationLogin:            {},
		authutil.OperationRegister:         {},
		authutil.OperationClaimRegister:    {},
		authutil.OperationLogout:           {},
		authutil.OperationPluginToken:      {},
		authutil.OperationPluginClaimCode:  {},
		authutil.OperationClientSyncStart:  {},
		authutil.OperationClientSyncStatus: {},
		authutil.OperationClientSyncPage:   {},
	}
}

// authWhiteListMatcher 返回全站鉴权白名单匹配器。
// 白名单只放行 9 个 operation（4 个公开登录/注册 + 插件 Token + claim-code + 3 个同步接口）；
// 其余 /v1/user/*、/v1/core/*、/v1/agent/* 路由全部要求有效会话。
// 注意：匹配依据是 http.SetOperation 写入的 operation 名，不是 URL 路径。
func authWhiteListMatcher() selector.MatchFunc {
	whiteList := authWhiteListOperations()
	return func(_ context.Context, operation string) bool {
		_, ok := whiteList[operation]
		return !ok
	}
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
