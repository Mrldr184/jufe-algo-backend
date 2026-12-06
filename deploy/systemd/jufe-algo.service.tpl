[Unit]
Description=JUFE Algo (modular monolith)
# PostgreSQL / Redis 跑在 docker compose 里，先等 docker 起来；
# 进程自身带重试，docker 稍慢也不会永久失败。
After=network.target docker.service
Wants=docker.service

[Service]
User=${APP_USER}
WorkingDirectory=${APP_ROOT}/tracker
# 历史做题记录导出（PR2）：EXPORT_DIR 兜底为 APP_ROOT/data/exports（与 render-configs 创建的目录一致），
# deploy/.env 中同名变量由下面的 EnvironmentFile 覆盖（systemd 文档：EnvironmentFile 优先于 Environment=）。
Environment=EXPORT_DIR=${APP_ROOT}/data/exports
# deploy/.env 里的运行期覆盖项通过 systemd 环境传给进程
# （db-backup 单元已经在用同一个 EnvironmentFile）。
EnvironmentFile=-${APP_ROOT}/tracker/deploy/.env
# 洛谷/QOJ 抓取账号（可选）：服务器上从 deploy/oj.env.example 复制为 conf/oj.env 后填写。
# 文件不存在时 systemd 忽略（- 前缀），洛谷/QOJ 返回「账号未配置」，其余平台不受影响。
EnvironmentFile=-${APP_ROOT}/conf/oj.env
# 单一 Kratos HTTP Server，默认监听 127.0.0.1:8000（server.http.addr）。
# 旧 wust-user 也占用 8000，部署脚本必须先停旧服务再启动本单元。
ExecStart=${APP_ROOT}/bin/jufe-algo -conf ${APP_ROOT}/conf/server
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
