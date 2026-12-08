[Unit]
Description=JUFE Algo backend (greenfield monolith, serve subcommand)
Documentation=https://github.com/Mrldr184/jufe-algo-backend
# PostgreSQL 由 docker compose 提供；进程自身 fail-fast，docker 稍慢时靠 Restart 重试。
After=network-online.target docker.service
Wants=network-online.target docker.service

[Service]
Type=simple
User=${APP_USER}
Group=${APP_USER}
# H §9：/opt/jufe-algo 为部署根；二进制、配置、数据、日志全在它下面。
WorkingDirectory=${APP_ROOT}
ExecStart=${APP_ROOT}/bin/jufe-algo serve

# 运行期环境：conf/.env 是部署脚本渲染的 0600 文件（systemd EnvironmentFile）。
# 兼容首次部署尚未渲染 conf/.env 的窗口：用 - 前缀让缺失不致命。
EnvironmentFile=-${APP_ROOT}/conf/.env
EnvironmentFile=-${APP_ROOT}/tracker/deploy/.env

# 停机顺序（W1-C 组合根，03 §1.7）：
#   SIGTERM -> HTTP Shutdown(<=10s) -> River.Stop(<=15s, 超时 StopAndCancel) -> pgxpool.Close
# TimeoutStopSec=40 给足 10+15+池关闭余量；KillSignal 必须是 SIGTERM（不是 SIGKILL）。
TimeoutStopSec=40
KillSignal=SIGTERM
# 优雅停机期间信号传给整个 cgroup；进程内不再派生常驻子进程。
KillMode=mixed

Restart=on-failure
RestartSec=3
# 连接数与上传/导出并发需要较多 fd（H §9）。
LimitNOFILE=65535

# 基础加固（进程只需写 DATA_DIR / 上传目录 / 日志）：
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
