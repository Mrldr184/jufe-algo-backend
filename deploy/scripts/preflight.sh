#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/preflight.sh — 发布前环境自检（greenfield）
#
# 检查项：命令/权限、PostgreSQL 连通性与「受管库」状态、迁移目录、运行目录可写、
# 客户端 IP 信任开关、D9（洛谷/QOJ 服务端凭据禁止）、备份保留策略、端口提示。
# greenfield 口径：无 Redis / 旧队列组件 / JWT 配置；只有一份 ${APP_ROOT}/conf/.env；
# 迁移在发布窗口执行且幂等（库存在即 migrate，空库也 migrate），不再做旧库改名。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

FRONTEND_DIR="${FRONTEND_DIR:-${APP_ROOT}/frontend}"

errors=0
warnings=0

fail() {
  echo "ERROR: $*"
  errors=$((errors + 1))
}

warn() {
  echo "WARN: $*"
  warnings=$((warnings + 1))
}

ok() {
  echo "OK: $*"
}

check_command() {
  local name="$1"
  if command -v "$name" >/dev/null 2>&1; then
    ok "command ${name}: $(command -v "$name")"
  else
    fail "missing command: ${name}"
  fi
}

require_env_value() {
  local name="$1"
  if [[ -z "${!name:-}" ]]; then
    fail "missing required env: ${name}"
  fi
}

# 关键密钥（数据库密码）不允许为空或沿用示例占位符，直接阻断发布。
require_strong_secret() {
  local name="$1"
  local value="${!name:-}"
  if [[ -z "${value}" ]]; then
    fail "missing required secret: ${name}"
    return
  fi
  if [[ "${value}" == "jufe" || "${value}" == "change-me" || "${value}" == "changeme" || "${value}" == replace-with-* ]]; then
    fail "${name} is a default/placeholder value; set a strong secret before deploying"
  fi
}

check_writable_dir() {
  local dir="$1"
  local label="$2"
  if [[ -d "${dir}" ]]; then
    if [[ -w "${dir}" ]]; then
      ok "${label} is writable: ${dir}"
    else
      fail "${label} is not writable by $(id -un): ${dir}"
    fi
    return
  fi

  local parent
  parent="$(dirname "${dir}")"
  if [[ -d "${parent}" && -w "${parent}" ]]; then
    warn "${label} does not exist yet but parent is writable: ${dir}"
  else
    fail "${label} does not exist and parent is not writable: ${dir}"
  fi
}

check_port_hint() {
  local label="$1"
  local addr="$2"
  local port="${addr##*:}"
  if [[ -z "${port}" || "${port}" == "${addr}" ]]; then
    warn "cannot parse port for ${label}: ${addr}"
    return
  fi
  if command -v ss >/dev/null 2>&1 && ss -ltn "( sport = :${port} )" | tail -n +2 | grep -q .; then
    warn "${label} port ${port} is already listening; this is expected during redeploys"
  fi
}

# 单体进程只应监听本机：render-env 渲染时会强制收口到 127.0.0.1。
check_loopback_addr() {
  local label="$1"
  local addr="$2"
  if [[ -z "${addr}" ]]; then
    return
  fi
  local host="${addr%:*}"
  if [[ "${host}" == "127.0.0.1" ]]; then
    return
  fi
  warn "${label} (${addr}) 未绑定 127.0.0.1；render-env 将强制收口为 127.0.0.1"
}

echo "Running JUFE Algo backend preflight..."
echo "Repository: ${repo_dir}"
echo "Deploy dir: ${deploy_dir}"
echo "App root: ${APP_ROOT:-<unset>}"
echo "Target: jufe-algo (single process) -> ${SERVER_HTTP_ADDR} / db ${POSTGRES_DB}"

# pg_dump/pg_restore/tar 是 backup-db.sh / db-restore.sh 的硬依赖。
for cmd in bash curl docker envsubst go npm psql pg_dump pg_restore tar sudo systemctl; do
  check_command "${cmd}"
done

if command -v docker >/dev/null 2>&1; then
  if docker compose version >/dev/null 2>&1; then
    ok "docker compose is available"
  else
    fail "docker compose plugin is not available"
  fi
  if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-postgres'; then
    ok "database backups will run pg_dump inside the PostgreSQL container (temporary .pgpass, no PGPASSWORD in argv)"
  elif command -v pg_dump >/dev/null 2>&1 && command -v pg_restore >/dev/null 2>&1; then
    warn "PostgreSQL container is not running; database backups will fall back to host pg_dump/pg_restore"
  else
    warn "PostgreSQL container is not running and host pg_dump/pg_restore are missing; database backups will fail"
  fi
fi

if command -v nginx >/dev/null 2>&1; then
  ok "command nginx: $(command -v nginx)"
else
  warn "nginx is not installed or not in PATH; release health checks may fail on frontend hosts"
fi

# HTTPS 站点：render-nginx 只在两项都配置且文件存在时启用 443；否则安装明文站点。
# 生产缺证书必须显式告警（不阻断首次引导，但要让发布者看到）。
if [[ -z "${SSL_CERT_PATH:-}" || -z "${SSL_KEY_PATH:-}" ]]; then
  warn "SSL_CERT_PATH/SSL_KEY_PATH 未配置；render-nginx.sh 会安装明文站点（生产必须配置 HTTPS）"
else
  for cert_file in "${SSL_CERT_PATH}" "${SSL_KEY_PATH}"; do
    if [[ ! -f "${cert_file}" ]]; then
      fail "HTTPS 证书文件不存在：${cert_file}"
    fi
  done
  ok "HTTPS certificate/key configured: ${SSL_CERT_PATH}"
fi

# 示例 = 校验 = 代码读取：只要求 internal/platform/config 与部署脚本真正使用的键。
required_env=(
  APP_ROOT
  APP_USER
  POSTGRES_HOST
  POSTGRES_PORT
  POSTGRES_USER
  POSTGRES_PASSWORD
  POSTGRES_DB
  SERVER_HTTP_ADDR
)

for name in "${required_env[@]}"; do
  require_env_value "${name}"
done

require_strong_secret POSTGRES_PASSWORD

# 非 root 部署时，conf/.env 与数据目录会以当前用户落盘；与 systemd User 不一致会让
# 服务读不到配置。提前失败（render-env 也会再校验一次）。
if [[ "${EUID}" -ne 0 && "$(id -un)" != "${APP_USER:-}" ]]; then
  fail "当前用户 $(id -un) 与 APP_USER '${APP_USER:-<unset>}' 不一致；请以 APP_USER 运行部署脚本，或用 root"
fi

# 示例=校验=代码读取：v1 死配置已从 .env.example/preflight 删除（清单见 deploy/ENV.md §5）。

# 3 批（OPS-04）：备份保留收紧为「最近 5 份 / 7 天」，旧 .env 的 14/30 会被 backup-db.sh
# 收敛到上限；这里提示一次，方便后续把 deploy/.env 也改小。
if [[ "${DB_BACKUP_KEEP_RECENT:-}" =~ ^[0-9]+$ ]] && (( DB_BACKUP_KEEP_RECENT > 5 )); then
  warn "DB_BACKUP_KEEP_RECENT=${DB_BACKUP_KEEP_RECENT} > 5; backup-db.sh will clamp to 5 (3 批保留收紧)"
fi
if [[ "${DB_BACKUP_RETENTION_DAYS:-}" =~ ^[0-9]+$ ]] && (( DB_BACKUP_RETENTION_DAYS > 7 )); then
  warn "DB_BACKUP_RETENTION_DAYS=${DB_BACKUP_RETENTION_DAYS} > 7; backup-db.sh will clamp to 7 (3 批保留收紧)"
fi

# OSS 备份上传是可选占位钩子：未配置 OSS_BUCKET 时不校验，也不阻断发布。
if [[ -n "${OSS_BUCKET:-}" ]]; then
  if command -v ossutil >/dev/null 2>&1; then
    ok "OSS backup upload enabled: oss://${OSS_BUCKET}/${OSS_PREFIX:-algo-db}/ (ossutil found)"
  else
    warn "OSS_BUCKET is set but ossutil is not installed; backup-db.sh will skip OSS upload"
  fi
fi

if [[ -n "${APP_ROOT:-}" ]]; then
  check_writable_dir "${APP_ROOT}" "APP_ROOT"
  check_writable_dir "${APP_ROOT}/bin" "backend bin directory"
  check_writable_dir "${APP_ROOT}/conf" "config directory"
  check_writable_dir "${DATA_DIR:-${APP_ROOT}/data}" "data directory"
  check_writable_dir "${UPLOAD_DIR:-${APP_ROOT}/data/uploads}" "upload directory"
  check_writable_dir "${EXPORT_DIR:-${APP_ROOT}/data/exports}" "export directory"
  check_writable_dir "${APP_ROOT}/infra" "infra directory"
  check_writable_dir "${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}" "database backup directory"
fi

if [[ -n "${FRONTEND_DIR:-}" ]]; then
  if [[ -d "${FRONTEND_DIR}" ]]; then
    ok "FRONTEND_DIR exists: ${FRONTEND_DIR}"
  else
    fail "FRONTEND_DIR does not exist: ${FRONTEND_DIR}"
  fi
fi

# D9：洛谷/QOJ 服务端抓取已下线，conf/oj.env 禁止残留它们的历史凭据。
oj_env_file="${APP_ROOT:-}/conf/oj.env"
if [[ -n "${APP_ROOT:-}" && -f "${oj_env_file}" ]]; then
  if grep -Eq '^[[:space:]]*(LUOGU_USERNAME|LUOGU_PASSWORD|QOJ_USERNAME|QOJ_PASSWORD)[[:space:]]*=' "${oj_env_file}"; then
    fail "conf/oj.env still configures LuoGu/QOJ credentials; server-side sync is disabled (D9). Remove LUOGU_*/QOJ_* entries."
  else
    ok "conf/oj.env has no LuoGu/QOJ credentials (D9)"
  fi
fi

# 客户端 IP 信任开关（限流 key）：生产在 Nginx 之后，若为 false/缺失，所有请求的
# RemoteAddr 都是 127.0.0.1 → 登录 5r/m 会变成全站共用一个桶（等同全站封锁）。
check_forwarded_for_trust() {
  local app_env="${APP_ENV:-prod}"
  local trust="${TRUST_FORWARDED_FOR:-}"

  # 模板回归护栏：覆盖语义一旦被改回追加，应用侧的「最左值」就会被伪造。
  local proxy_tpl="${repo_dir}/deploy/nginx/algo-proxy.inc.tpl"
  if [[ -f "${proxy_tpl}" ]]; then
    if grep -Fq "X-Forwarded-For \$remote_addr;" "${proxy_tpl}" \
      && ! grep -Fq "X-Forwarded-For \$proxy_add_x_forwarded_for;" "${proxy_tpl}"; then
      ok "nginx template overwrites X-Forwarded-For with the real peer address"
    else
      fail "deploy/nginx/algo-proxy.inc.tpl 必须用 'X-Forwarded-For \$remote_addr;' 覆盖（禁止 \$proxy_add_x_forwarded_for 追加语义：客户端可伪造最左值绕过限流）"
    fi
  fi

  if [[ "${app_env}" == "prod" ]]; then
    if [[ "${trust}" == "true" ]]; then
      ok "TRUST_FORWARDED_FOR=true（Nginx 之后；限流按真实客户端 IP 计）"
    else
      fail "APP_ENV=prod 时 TRUST_FORWARDED_FOR 必须显式设为 true（当前 '${trust:-<unset>}'）。原因：生产在 Nginx 后面，所有请求 RemoteAddr 都是 127.0.0.1，false 会让登录 5r/m 变成全站共用一个桶。修复：在 deploy/.env 增加 TRUST_FORWARDED_FOR=true 后重跑本脚本。"
    fi
  else
    if [[ "${trust}" == "true" ]]; then
      warn "TRUST_FORWARDED_FOR=true 但 APP_ENV=${app_env}（非生产）：本机直连时该值会让伪造的 X-Forwarded-For 生效，建议设为 false"
    else
      ok "TRUST_FORWARDED_FOR=false（直连形态：只信 RemoteAddr）"
    fi
  fi
}

# 迁移状态预检（唯一入口 migrate-db.sh --check）：
#   behind → WARN（发布时会补迁移）；ahead → FAIL（库比代码新，必须用匹配的 release）；
#   连不上数据库 → WARN（deploy-backend 会先启动 PostgreSQL 容器）。
check_migration_state() {
  local out rc status_line
  set +e
  out="$(bash "${script_dir}/migrate-db.sh" --check 2>&1)"
  rc=$?
  set -e
  if (( rc == 3 )); then
    warn "cannot connect PostgreSQL (${POSTGRES_HOST}:${POSTGRES_PORT}); migration precheck skipped; deploy-backend starts containers first"
    return
  fi
  printf '%s\n' "${out}" | sed 's/^/  /'
  if (( rc != 0 )); then
    fail "migration precheck failed（见上方 migrate-db.sh --check 输出）"
    return
  fi
  status_line="$(printf '%s\n' "${out}" | grep -E '^status=' | tail -n 1)"
  case "${status_line}" in
    status=behind) warn "database schema is behind the repository; publish will apply the remaining migrations (idempotent)" ;;
    status=ahead) fail "database schema is ahead of the repository; refusing to publish" ;;
    *) ok "migration precheck ok (${status_line#status=})" ;;
  esac
}

check_forwarded_for_trust
check_migration_state

check_port_hint "jufe-algo" "${SERVER_HTTP_ADDR:-}"
check_loopback_addr "jufe-algo" "${SERVER_HTTP_ADDR:-}"

echo "Preflight finished with ${errors} error(s), ${warnings} warning(s)."
if ((errors > 0)); then
  exit 1
fi
