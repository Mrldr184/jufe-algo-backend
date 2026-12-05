package main

// 第 1A 批：双进程（wust-user + wust-core-data + 空转 gateway）合并为单进程模块化单体。
// 唯一二进制 jufe-algo 监听 server.http.addr（默认 127.0.0.1:8000），
// 对外 HTTP 路径 /v1/user/*、/v1/core/*、/v1/agent/* 完全不变。
//
// C0（15 决策 11 / §8、18 D9）：迁移改为发布时一次性执行，启动只校验 schema 版本：
//
//	jufe-algo -conf <配置目录>           正常启动（只校验 goose 版本 + v1 结构签名，不跑迁移）
//	jufe-algo -migrate -conf <配置目录>  只连接数据库执行一次性发布迁移后退出（0/非 0），
//	                                    不初始化 Redis / HTTP / 后台 worker
//
// 本文件不提供任何"启动时自动迁移"的开关或环境变量后门：空库/旧库必须先显式跑 -migrate。
import (
	"flag"
	"fmt"
	"io"
	"os"

	"jufe-algo/app/common/conf"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	// Name is the name of the compiled software.
	Name = "jufe-algo"
	// Version is the name of the compiled software.
	Version = "v1"
	// id 是主机名，只用于日志的 service.id。
	id, _ = os.Hostname()
)

// serverOptions 是 jufe-algo 的命令行启动参数。
type serverOptions struct {
	// configPath 是配置目录或 yaml 文件（-conf），如 /opt/wust-algo/conf/server。
	configPath string
	// migrate 为 true 时只执行一次性发布迁移后退出（发布窗口专用）。
	migrate bool
}

// parseServerFlags 解析命令行参数。
//
// 独立成函数而不是在 init() 里注册全局 flag，便于单测覆盖 -migrate / -conf 解析
// （C0 验收要求「-migrate 参数解析」有单测）。
func parseServerFlags(args []string, output io.Writer) (serverOptions, error) {
	fs := flag.NewFlagSet(Name, flag.ContinueOnError)
	fs.SetOutput(output)
	var opts serverOptions
	fs.StringVar(&opts.configPath, "conf", "./configs", "config path, eg: -conf config.yaml")
	fs.BoolVar(&opts.migrate, "migrate", false,
		"只连接数据库执行一次性发布迁移后退出（发布窗口用；不启动 Redis/HTTP/worker，也不提供启动期自动迁移）")
	if err := fs.Parse(args); err != nil {
		return serverOptions{}, err
	}
	if fs.NArg() > 0 {
		return serverOptions{}, fmt.Errorf("不支持的位置参数: %v", fs.Args())
	}
	return opts, nil
}

func main() {
	opts, err := parseServerFlags(os.Args[1:], os.Stderr)
	if err != nil {
		log.Fatalf("解析启动参数失败: %v", err)
	}

	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)

	bc, err := loadBootstrap(opts.configPath)
	if err != nil {
		log.Fatalf("%v", err)
	}

	// -migrate：发布窗口一次性迁移模式。只连库跑迁移并校验 v1 版本/签名，随后退出；
	// 不初始化 Redis / HTTP / worker。失败时 log.Fatalf 以非 0 退出码结束，发布脚本随之中止。
	if opts.migrate {
		if err := runPublishMigration(bc, logger); err != nil {
			log.Fatalf("发布迁移失败（-migrate）：%v", err)
		}
		return
	}

	app, cleanup, err := newApp(bc, logger)
	if err != nil {
		log.Fatalf("初始化单体失败: %v", err)
	}
	defer cleanup()

	// start and wait for stop signal
	if err := app.Run(); err != nil {
		log.Fatalf("单体运行失败: %v", err)
	}
}

// loadBootstrap 加载并解析配置，正常启动与 -migrate 模式共用。
func loadBootstrap(configPath string) (*conf.Bootstrap, error) {
	c := config.New(
		config.WithSource(
			file.NewSource(configPath),
		),
	)
	defer c.Close()

	if err := c.Load(); err != nil {
		return nil, fmt.Errorf("加载配置失败(%s): %w", configPath, err)
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}
	return &bc, nil
}
