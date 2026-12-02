#!/usr/bin/env bash
set -euo pipefail

# 状态巡检不需要 deploy/.env：只用 systemctl / docker / ss，
# 因此不 source lib.sh，避免在还没配 .env 的新机器上直接失败。
# 1A 起只有一个后端服务 + 备份定时器；旧 wust-* 单元已 disable（保留在磁盘供回滚）。
systemctl --no-pager --full status juxfe-algo.service || true
systemctl --no-pager --full status wust-db-backup.timer || true

echo "---- legacy units (should be inactive/disabled after 1A) ----"
for old_unit in wust-user.service wust-core-data.service wust-gateway.service wust-agent.service; do
  state="$(systemctl is-active "${old_unit}" 2>/dev/null || true)"
  enabled="$(systemctl is-enabled "${old_unit}" 2>/dev/null || true)"
  echo "${old_unit}: active=${state:-unknown} enabled=${enabled:-unknown}"
done

echo "---- containers ----"
docker ps --filter "name=wust-algo"

echo "---- listening ports (8000 only; 8001/8500/18080 are retired in 1A) ----"
if command -v ss >/dev/null 2>&1; then
  ss -ltn
fi
