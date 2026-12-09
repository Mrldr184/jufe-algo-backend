[Unit]
Description=JUFE Algo health check (healthz status=ok + PostgreSQL + disk + timers)
# 只读巡检：status.sh --cron 不修改任何状态，只在发现问题时打印 WARN 并返回非 0，
# 由 journalctl -u jufe-algo-healthcheck 记录告警日志。greenfield 无 Redis / 旧队列水位巡检。
After=docker.service network-online.target
Wants=docker.service

[Service]
Type=oneshot
User=${APP_USER}
WorkingDirectory=${APP_ROOT}/tracker
# 不再注入 EnvironmentFile：status.sh 自己读 deploy/.env（若存在），缺失也能降级运行，
# 避免第二份环境文件覆盖进程配置（W7-F06）。
ExecStart=${APP_ROOT}/tracker/deploy/scripts/status.sh --cron
PrivateTmp=true
NoNewPrivileges=true
