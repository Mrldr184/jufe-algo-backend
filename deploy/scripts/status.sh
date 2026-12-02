#!/usr/bin/env bash
set -euo pipefail

# 状态巡检：systemctl / docker / ss，原则上不依赖 deploy/.env。
# 2A 起 Redis 同时承载缓存 / SCS 会话 / Asynq 任务队列，Redis 内存水位与 asynq 队列
# 概览需要 REDIS_PASSWORD，因此仅在 deploy/.env 存在时读取；缺 .env 时跳过这两项，
# 不让整脚本失败（新机器还没配 .env 也能做基础巡检）。
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir="$(cd "${script_dir}/.." && pwd)"

redis_password=""
if [[ -f "${deploy_dir}/.env" ]]; then
  set -a
  # shellcheck disable=SC1090,SC1091
  source "${deploy_dir}/.env"
  set +a
  redis_password="${REDIS_PASSWORD:-}"
fi

systemctl --no-pager --full status juxfe-algo.service || true
systemctl --no-pager --full status wust-db-backup.timer || true

echo "---- legacy units (should be inactive/disabled after 1A) ----"
for old_unit in wust-user.service wust-core-data.service wust-gateway.service wust-agent.service; do
  state="$(systemctl is-active "${old_unit}" 2>/dev/null || true)"
  enabled="$(systemctl is-enabled "${old_unit}" 2>/dev/null || true)"
  echo "${old_unit}: active=${state:-unknown} enabled=${enabled:-unknown}"
done

redis_ready=false
if command -v docker >/dev/null 2>&1; then
  echo "---- containers (2A target: wust-algo-postgres + wust-algo-redis only) ----"
  docker ps --filter "name=wust-algo" || true

  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-rabbitmq'; then
    echo "WARN: legacy wust-algo-rabbitmq container still exists; deploy-backend.sh 会幂等清理（2A 已下线 RabbitMQ）"
  fi

  if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-redis'; then
    redis_ready=true
  fi
else
  echo "---- containers: SKIP (docker not found) ----"
fi

echo "---- listening ports (8000 only; 8001/8500/15672/18080 were retired) ----"
if command -v ss >/dev/null 2>&1; then
  ss -ltn
fi

redis_cli() {
  docker exec wust-algo-redis redis-cli --no-auth-warning -a "${redis_password}" "$@" 2>/dev/null
}

# 2A：noeviction 写满会直接拒绝写入（登录会话写不进 = 登录死锁），80% 水位必须告警。
echo "---- redis memory watermark (2A: WARN at >=80%) ----"
if [[ "${redis_ready}" != "true" ]]; then
  echo "SKIP: wust-algo-redis container is not running"
elif [[ -z "${redis_password}" ]]; then
  echo "SKIP: deploy/.env missing or REDIS_PASSWORD unset"
else
  memory_info="$(redis_cli INFO memory || true)"
  used_memory="$(printf '%s\n' "${memory_info}" | awk -F: '/^used_memory:/{print $2}' | tr -d '\r')"
  max_memory="$(printf '%s\n' "${memory_info}" | awk -F: '/^maxmemory:/{print $2}' | tr -d '\r')"
  policy="$(redis_cli CONFIG GET maxmemory-policy || true)"

  if ! [[ "${used_memory}" =~ ^[0-9]+$ && "${max_memory}" =~ ^[0-9]+$ ]]; then
    echo "WARN: cannot parse Redis INFO memory output"
  elif (( max_memory == 0 )); then
    echo "WARN: Redis maxmemory=0 (unlimited); expected 512mb from docker-compose.infra.yml"
  else
    percent=$(( used_memory * 100 / max_memory ))
    if (( percent >= 80 )); then
      echo "WARN: Redis memory ${percent}% used (used_memory=${used_memory} maxmemory=${max_memory})"
      echo "WARN: 已超 80% 水位：清理统计缓存/排查大 key，noeviction 写满会导致登录会话写入失败"
    else
      echo "OK: Redis memory ${percent}% used (used_memory=${used_memory} maxmemory=${max_memory})"
    fi
  fi

  if [[ -n "${policy}" ]]; then
    printf '%s\n' "${policy}" | sed 's/^/  /'
  fi
fi

# 2A：asynq 队列概览，只用 redis-cli --scan 统计键数，不依赖 Go 进程。
echo "---- asynq queues (spider / summary) ----"
if [[ "${redis_ready}" != "true" ]]; then
  echo "SKIP: wust-algo-redis container is not running"
elif [[ -z "${redis_password}" ]]; then
  echo "SKIP: deploy/.env missing or REDIS_PASSWORD unset"
else
  total="$(redis_cli --scan --pattern 'asynq:*' | wc -l | tr -d ' ' || true)"
  echo "asynq keys total: ${total:-0}"
  for queue in spider summary; do
    for state in pending active scheduled retry archived; do
      count="$(redis_cli --scan --pattern "asynq:{${queue}}:${state}*" | wc -l | tr -d ' ' || true)"
      echo "  queue=${queue} state=${state}: ${count:-0}"
    done
  done
fi
