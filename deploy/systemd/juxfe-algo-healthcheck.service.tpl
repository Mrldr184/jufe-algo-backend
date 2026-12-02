[Unit]
Description=JUXFE Algo health check (service status + Redis memory watermark)
# 只读巡检：status.sh --cron 不修改任何状态，只在发现问题时打印 WARN 并返回非 0，
# 由 journalctl -u juxfe-algo-healthcheck 记录告警日志。
After=docker.service network.target
Wants=docker.service

[Service]
Type=oneshot
User=${APP_USER}
WorkingDirectory=${APP_ROOT}/tracker
EnvironmentFile=-${APP_ROOT}/tracker/deploy/.env
ExecStart=${APP_ROOT}/tracker/deploy/scripts/status.sh --cron
PrivateTmp=true
NoNewPrivileges=true
