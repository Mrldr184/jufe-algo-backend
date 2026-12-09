#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/status.sh — JUFE Algo greenfield 巡检（无 Redis / 旧队列）
#
# 两种模式：
#   status.sh          人读全量巡检（unit / 容器 / 端口 / healthz / 磁盘 / timer / 备份）
#   status.sh --cron   定时巡检（deploy/systemd/jufe-algo-healthcheck.timer 调用）：
#                      只输出 WARN，无问题静默退出 0；有问题 exit 1 并写入 journal。
#
# 健康判据（W7-F04，三层一致）：
#   /healthz 必须 HTTP 200 且 JSON status=ok（与 deploy-backend.sh、deploy-release.sh 一致，
#   不能只看数据库连接）；PostgreSQL 用容器 healthcheck / pg_isready；磁盘 >=85% 告警。
# greenfield 口径：无 Redis / 旧队列水位巡检；会话在 PostgreSQL（platform.sessions）。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir="$(cd "${script_dir}/.." && pwd)"
repo_dir="$(cd "${deploy_dir}/.." && pwd)"

# APP_ROOT 默认取仓库父目录（服务器上是 ${APP_ROOT}/tracker）；deploy/.env 存在时以它为准。
APP_ROOT="${APP_ROOT:-$(cd "${repo_dir}/.." && pwd)}"
SERVER_HTTP_ADDR="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"

if [[ -f "${deploy_dir}/.env" ]]; then
  set -a
  # shellcheck disable=SC1090,SC1091
  source "${deploy_dir}/.env"
  set +a
fi
APP_ROOT="${APP_ROOT:-$(cd "${repo_dir}/.." && pwd)}"
health_addr="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"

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

warn_count=0
warn() {
  echo "WARN: $*"
  warn_count=$((warn_count + 1))
}

check_service() {
  local state
  state="$(systemctl is-active jufe-algo.service 2>/dev/null || true)"
  if [[ "${state}" != "active" ]]; then
    warn "jufe-algo.service is ${state:-unknown} (expected active)"
    return 0
  fi
  [[ "${cron_mode}" == "true" ]] || echo "OK: jufe-algo.service is active"
}

check_healthz() {
  if ! command -v curl >/dev/null 2>&1; then
    warn "curl not found; /healthz check skipped"
    return 0
  fi
  local resp code body
  resp="$(curl -s --max-time 5 -w '\n%{http_code}' "http://${health_addr}/healthz" 2>/dev/null || true)"
  code="${resp##*$'\n'}"
  body="${resp%$'\n'*}"
  if [[ "${code}" == "200" ]] && grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' <<<"${body}"; then
    [[ "${cron_mode}" == "true" ]] || echo "OK: /healthz HTTP 200 status=ok (${health_addr})"
    return 0
  fi
  warn "/healthz http://${health_addr}/healthz -> HTTP ${code:-000}, expect HTTP 200 + status=ok; body=${body:0:200}"
}

check_postgres() {
  local health
  if command -v docker >/dev/null 2>&1 \
    && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-postgres'; then
    health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' wust-algo-postgres 2>/dev/null || true)"
    case "${health}" in
      healthy)
        [[ "${cron_mode}" == "true" ]] || echo "OK: PostgreSQL container is healthy"
        ;;
      none)
        if docker exec wust-algo-postgres pg_isready -q >/dev/null 2>&1; then
          [[ "${cron_mode}" == "true" ]] || echo "OK: PostgreSQL is accepting connections (no healthcheck configured)"
        else
          warn "PostgreSQL container is running but pg_isready failed"
        fi
        ;;
      *)
        warn "PostgreSQL container health=${health:-unknown} (expected healthy)"
        ;;
    esac
    return 0
  fi

  # 宿主机 PostgreSQL 回退：用 conf/.env 的 DATABASE_URL 做连接探测（不做认证）。
  if [[ -f "${APP_ROOT}/conf/.env" ]]; then
    set -a
    # shellcheck disable=SC1090,SC1091
    source "${APP_ROOT}/conf/.env"
    set +a
  fi
  if command -v pg_isready >/dev/null 2>&1 && [[ -n "${DATABASE_URL:-}" ]]; then
    if pg_isready -q -d "${DATABASE_URL}" >/dev/null 2>&1; then
      [[ "${cron_mode}" == "true" ]] || echo "OK: PostgreSQL is accepting connections (host)"
    else
      warn "pg_isready failed for PostgreSQL (host)"
    fi
    return 0
  fi
  warn "PostgreSQL container is not running and host pg_isready/DATABASE_URL unavailable"
}

check_disk() {
  if ! command -v df >/dev/null 2>&1; then
    warn "df not found; disk usage check skipped"
    return 0
  fi
  if [[ ! -d "${APP_ROOT}" ]]; then
    warn "APP_ROOT does not exist: ${APP_ROOT}"
    return 0
  fi
  local usage
  usage="$(df -Pk "${APP_ROOT}" | awk 'NR==2 {gsub(/%/, "", $5); print $5}')"
  if [[ ! "${usage}" =~ ^[0-9]+$ ]]; then
    warn "cannot parse disk usage for ${APP_ROOT}"
    return 0
  fi
  if (( usage >= 85 )); then
    warn "disk usage ${usage}% on ${APP_ROOT} (>=85%); clean backups/logs before it fills up"
  else
    [[ "${cron_mode}" == "true" ]] || echo "OK: disk usage ${usage}% on ${APP_ROOT}"
  fi
}

check_timers() {
  local unit state
  for unit in jufe-algo-healthcheck.timer wust-db-backup.timer; do
    state="$(systemctl is-active "${unit}" 2>/dev/null || true)"
    if [[ "${state}" != "active" ]]; then
      warn "${unit} is ${state:-unknown} (expected active)"
    else
      [[ "${cron_mode}" == "true" ]] || echo "OK: ${unit} is active"
    fi
  done
}

check_latest_backup() {
  local latest age_hours now mtime
  latest="${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}/latest"
  if [[ ! -e "${latest}" ]]; then
    warn "no database backup found at ${latest}"
    return 0
  fi
  now="$(date +%s)"
  mtime="$(stat -Lc %Y "${latest}" 2>/dev/null || true)"
  if [[ ! "${mtime}" =~ ^[0-9]+$ ]]; then
    warn "cannot stat latest database backup: ${latest}"
    return 0
  fi
  age_hours=$(( (now - mtime) / 3600 ))
  if (( age_hours > 26 )); then
    warn "latest database backup is ${age_hours}h old (>26h): ${latest}"
  else
    [[ "${cron_mode}" == "true" ]] || echo "OK: latest database backup ${age_hours}h old"
  fi
}

if [[ "${cron_mode}" == "false" ]]; then
  echo "==== units ===="
  systemctl --no-pager --full status jufe-algo.service || true
  systemctl --no-pager --full status wust-db-backup.timer || true

  if command -v docker >/dev/null 2>&1; then
    echo "==== containers (greenfield: PostgreSQL only) ===="
    docker ps --filter "name=wust-algo" || true
  else
    echo "==== containers: SKIP (docker not found) ===="
  fi

  echo "==== listening ports ===="
  if command -v ss >/dev/null 2>&1; then
    ss -ltn
  fi

  echo "==== health / postgres / disk / timers / backup ===="
fi

check_service
check_healthz
check_postgres
check_disk
check_timers
check_latest_backup

if [[ "${cron_mode}" == "true" ]]; then
  if (( warn_count > 0 )); then
    echo "healthcheck: ${warn_count} warning(s) found (journal: journalctl -u jufe-algo-healthcheck)"
    exit 1
  fi
  exit 0
fi

echo "==== status check finished (${warn_count} warning(s)) ===="
