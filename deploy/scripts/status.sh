#!/usr/bin/env bash
set -euo pipefail

# 状态巡检：systemctl / docker / ss，原则上不依赖 deploy/.env。
# 两种模式：
#   status.sh          人读全量巡检（单元/容器/端口/Redis 水位/asynq 概览）
#   status.sh --cron   定时巡检（deploy/systemd/juxfe-algo-healthcheck.timer 调用）：
#                      只输出问题（WARN），无问题静默退出 0；有问题 exit 1 并写入 journal。
# 2A 起 Redis 同时承载缓存 / SCS 会话 / Asynq 任务队列，水位与 asynq 概览需要
# REDIS_PASSWORD，因此仅在 deploy/.env 存在时读取；缺 .env 时跳过而不是整脚本失败。
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir="$(cd "${script_dir}/.." && pwd)"

cron_mode=false
case "${1:-}" in
  "") ;;
  --cron) cron_mode=true ;;
  -h | --help)
    echo "usage: $0 [--cron]"
    echo "  --cron  只输出 WARN 并在有问题时返回非 0（供 systemd timer 调用）"
    exit 0
    ;;
  *)
    echo "usage: $0 [--cron]" >&2
    exit 2
    ;;
esac

redis_password=""
if [[ -f "${deploy_dir}/.env" ]]; then
  set -a
  # shellcheck disable=SC1090,SC1091
  source "${deploy_dir}/.env"
  set +a
  redis_password="${REDIS_PASSWORD:-}"
fi

warn_count=0
warn() {
  echo "WARN: $*"
  warn_count=$((warn_count + 1))
}

if [[ "${cron_mode}" == "true" ]]; then
  backend_state="$(systemctl is-active juxfe-algo.service 2>/dev/null || true)"
  if [[ "${backend_state}" != "active" ]]; then
    warn "juxfe-algo.service is ${backend_state:-unknown} (expected active)"
  fi
else
  systemctl --no-pager --full status juxfe-algo.service || true
  systemctl --no-pager --full status wust-db-backup.timer || true

  echo "---- legacy units (should be inactive/disabled after 1A) ----"
  for old_unit in wust-user.service wust-core-data.service wust-gateway.service wust-agent.service; do
    state="$(systemctl is-active "${old_unit}" 2>/dev/null || true)"
    enabled="$(systemctl is-enabled "${old_unit}" 2>/dev/null || true)"
    echo "${old_unit}: active=${state:-unknown} enabled=${enabled:-unknown}"
  done
fi

redis_ready=false
if command -v docker >/dev/null 2>&1; then
  if [[ "${cron_mode}" == "false" ]]; then
    echo "---- containers (2A target: wust-algo-postgres + wust-algo-redis only) ----"
    docker ps --filter "name=wust-algo" || true
  fi

  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-rabbitmq'; then
    warn "legacy wust-algo-rabbitmq container still exists; deploy-backend.sh 会幂等清理（2A 已下线 RabbitMQ）"
  fi

  if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-redis'; then
    redis_ready=true
  fi
else
  if [[ "${cron_mode}" == "true" ]]; then
    warn "docker not found; Redis watermark check skipped"
  else
    echo "---- containers: SKIP (docker not found) ----"
  fi
fi

if [[ "${cron_mode}" == "false" ]]; then
  echo "---- listening ports (8000 only; 8001/8500/15672/18080 were retired) ----"
  if command -v ss >/dev/null 2>&1; then
    ss -ltn
  fi
fi

redis_cli() {
  docker exec wust-algo-redis redis-cli --no-auth-warning -a "${redis_password}" "$@" 2>/dev/null
}

# 2A/3 批：noeviction 写满会直接拒绝写入（登录会话写不进 = 登录死锁），80% 水位必须告警。
check_redis_memory() {
  if [[ "${redis_ready}" != "true" ]]; then
    if [[ "${cron_mode}" == "true" ]]; then
      warn "wust-algo-redis container is not running; Redis memory watermark unknown"
    else
      echo "SKIP: wust-algo-redis container is not running"
    fi
    return 0
  fi
  if [[ -z "${redis_password}" ]]; then
    if [[ "${cron_mode}" == "true" ]]; then
      warn "REDIS_PASSWORD unavailable (deploy/.env missing); Redis memory watermark unknown"
    else
      echo "SKIP: deploy/.env missing or REDIS_PASSWORD unset"
    fi
    return 0
  fi

  local memory_info used_memory max_memory policy percent
  memory_info="$(redis_cli INFO memory || true)"
  used_memory="$(printf '%s\n' "${memory_info}" | awk -F: '/^used_memory:/{print $2}' | tr -d '\r')"
  max_memory="$(printf '%s\n' "${memory_info}" | awk -F: '/^maxmemory:/{print $2}' | tr -d '\r')"
  policy="$(redis_cli CONFIG GET maxmemory-policy || true)"

  if ! [[ "${used_memory}" =~ ^[0-9]+$ && "${max_memory}" =~ ^[0-9]+$ ]]; then
    warn "cannot parse Redis INFO memory output"
  elif (( max_memory == 0 )); then
    warn "Redis maxmemory=0 (unlimited); expected 512mb from docker-compose.infra.yml"
  else
    percent=$(( used_memory * 100 / max_memory ))
    if (( percent >= 80 )); then
      warn "Redis memory ${percent}% used (used_memory=${used_memory} maxmemory=${max_memory})"
      warn "已超 80% 水位：清理统计缓存/排查大 key，noeviction 写满会导致登录会话写入失败"
    elif [[ "${cron_mode}" == "false" ]]; then
      echo "OK: Redis memory ${percent}% used (used_memory=${used_memory} maxmemory=${max_memory})"
    fi
  fi

  if [[ "${cron_mode}" == "false" && -n "${policy}" ]]; then
    printf '%s\n' "${policy}" | sed 's/^/  /'
  fi
  return 0
}

# 2A：asynq 队列概览，只用 redis-cli --scan 统计键数，不依赖 Go 进程（仅人读模式输出）。
show_asynq_queues() {
  if [[ "${cron_mode}" == "true" ]]; then
    return 0
  fi
  if [[ "${redis_ready}" != "true" ]]; then
    echo "SKIP: wust-algo-redis container is not running"
    return 0
  fi
  if [[ -z "${redis_password}" ]]; then
    echo "SKIP: deploy/.env missing or REDIS_PASSWORD unset"
    return 0
  fi
  local total state count
  total="$(redis_cli --scan --pattern 'asynq:*' | wc -l | tr -d ' ' || true)"
  echo "asynq keys total: ${total:-0}"
  for queue in spider summary; do
    for state in pending active scheduled retry archived; do
      count="$(redis_cli --scan --pattern "asynq:{${queue}}:${state}*" | wc -l | tr -d ' ' || true)"
      echo "  queue=${queue} state=${state}: ${count:-0}"
    done
  done
  return 0
}

if [[ "${cron_mode}" == "false" ]]; then
  echo "---- redis memory watermark (WARN at >=80%) ----"
fi
check_redis_memory

if [[ "${cron_mode}" == "false" ]]; then
  echo "---- asynq queues (spider / summary) ----"
fi
show_asynq_queues

if [[ "${cron_mode}" == "true" ]]; then
  if (( warn_count > 0 )); then
    echo "healthcheck: ${warn_count} warning(s) found (journal: journalctl -u juxfe-algo-healthcheck)"
    exit 1
  fi
  exit 0
fi

echo "---- status check finished (${warn_count} warning(s)) ----"
