package main

// 第 1A 批：双进程（wust-user + wust-core-data + 空转 gateway）合并为单进程模块化单体。
// 唯一二进制 juxfe-algo 监听 server.http.addr（默认 127.0.0.1:8000），
// 对外 HTTP 路径 /v1/user/*、/v1/core/*、/v1/agent/* 完全不变。

import (
	"flag"
	"os"

	"cwxu-algo/app/common/conf"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	// Name is the name of the compiled software.
	Name = "juxfe-algo"
	// Version is the name of the compiled software.
	Version = "v1"
	// flagconf is the config path, e.g. /opt/wust-algo/conf/server (directory) or a yaml file.
	flagconf string

	id, _ = os.Hostname()
)

func init() {
	flag.StringVar(&flagconf, "conf", "./configs", "config path, eg: -conf config.yaml")
}

func main() {
	flag.Parse()
	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)
	c := config.New(
		config.WithSource(
			file.NewSource(flagconf),
		),
	)
	defer c.Close()

	if err := c.Load(); err != nil {
		log.Fatalf("加载配置失败(%s): %v", flagconf, err)
	}

	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		log.Fatalf("解析配置失败: %v", err)
	}

	app, cleanup, err := newApp(&bc, logger)
	if err != nil {
		log.Fatalf("初始化单体失败: %v", err)
	}
	defer cleanup()

	// start and wait for stop signal
	if err := app.Run(); err != nil {
		log.Fatalf("单体运行失败: %v", err)
	}
}
