[Unit]
Description=JUFE Algo backend (greenfield monolith, serve subcommand)
Documentation=https://github.com/Mrldr184/jufe-algo-backend
# PostgreSQL 由 docker compose 提供；进程自身 fail-fast，docker 稍慢时靠 Restart 重试。
After=network-online.target docker.service
Wants=network-online.target docker.service
# 防抖（W7-F05）：启动失败/被 kill 后最多每 60s 重启 10 次，避免崩溃循环打满日志与磁盘。
StartLimitIntervalSec=60
StartLimitBurst=10

[Service]
Type=simple
User=${APP_USER}
Group=${APP_USER}
# 《本地跑起来》：/opt/jufe-algo 为部署根；二进制、配置、数据、日志全在它下面。
WorkingDirectory=${APP_ROOT}
ExecStart=${APP_ROOT}/bin/jufe-algo serve

# 运行期环境：conf/.env 是部署脚本渲染的 0600 文件，也是唯一 EnvironmentFile。
# 兼容首次部署尚未渲染 conf/.env 的窗口：用 - 前缀让缺失不致命（随后 serve 会 fail-fast）。
# 注意：不要再叠加 tracker/deploy/.env —— 后加载的文件会覆盖 HTTP_ADDR 等键（W7-F06）。
EnvironmentFile=-${APP_ROOT}/conf/.env

# 停机顺序（W1-C 组合根，《代码怎么组织》）：
#   SIGTERM -> HTTP Shutdown(<=10s) -> River.Stop(<=15s, 超时 StopAndCancel) -> pgxpool.Close
# TimeoutStopSec=60 = 10+15s 预算 + 余量（W7-F05：40s 对最坏停机零余量）。
TimeoutStopSec=60
KillSignal=SIGTERM
# 优雅停机期间信号传给整个 cgroup；进程内不再派生常驻子进程。
KillMode=mixed

# Restart=on-failure 已覆盖「进程非 0 退出 / 被信号杀死 / 启动超时」等场景（systemd 语义），
# 保持 on-failure；配合上面的 StartLimit 防抖（W7-F05，不改 always）。
Restart=on-failure
RestartSec=3
# 连接数与上传/导出并发需要较多 fd（《本地跑起来》）。
LimitNOFILE=65535

# 基础加固（进程只需写 DATA_DIR / 上传目录 / 日志）：
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
