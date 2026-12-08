#!/usr/bin/env bash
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

warn_placeholder() {
  local name="$1"
  local value="${!name:-}"
  if [[ "${value}" == replace-with-* || "${value}" == "change-me" || "${value}" == "changeme" ]]; then
    warn "${name} still looks like a placeholder"
  fi
}

# 关键密钥（数据库/Redis/JWT）不允许为空或沿用示例占位符，直接阻断发布。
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

# 单体进程只应监听本机：render-configs 渲染时会强制收口到 127.0.0.1。
# 这里只提示 .env 与预期不一致，不 fail。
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
  warn "${label} (${addr}) 未绑定 127.0.0.1；render-configs 将强制收口为 127.0.0.1"
}

echo "Running JUFE Algo backend preflight..."
echo "Repository: ${repo_dir}"
echo "Deploy dir: ${deploy_dir}"
echo "App root: ${APP_ROOT:-<unset>}"
echo "Target: jufe-algo (single process) -> ${SERVER_HTTP_ADDR} / db ${POSTGRES_DB}"

# pg_dump/pg_restore/tar 是 3 批备份加固后 backup-db.sh 的硬依赖（宿主机回退路径
# 与压缩归档都要用）；容器模式仍优先用容器内 pg_dump。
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
  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-consul'; then
    warn "legacy Consul container still exists; deploy-backend.sh will remove it (1A 已下线 Consul)"
  fi
  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-rabbitmq'; then
    warn "legacy RabbitMQ container still exists; deploy-backend.sh will remove it (2A 已下线 RabbitMQ，队列改走 Redis + Asynq)"
  fi
fi

if command -v nginx >/dev/null 2>&1; then
  ok "command nginx: $(command -v nginx)"
else
  warn "nginx is not installed or not in PATH; release health checks may fail on frontend hosts"
fi

required_env=(
  APP_ROOT
  APP_USER
  POSTGRES_HOST
  POSTGRES_PORT
  POSTGRES_USER
  POSTGRES_PASSWORD
  POSTGRES_DB
  REDIS_HOST
  REDIS_PORT
  REDIS_PASSWORD
  SERVER_HTTP_ADDR
  JWT_SECRET
)

for name in "${required_env[@]}"; do
  require_env_value "${name}"
done

for name in POSTGRES_PASSWORD REDIS_PASSWORD JWT_SECRET; do
  require_strong_secret "${name}"
done

if [[ -n "${JWT_SECRET:-}" ]]; then
  if (( ${#JWT_SECRET} < 32 )); then
    fail "JWT_SECRET must be at least 32 characters"
  fi
fi

# 二期 B1：学生不再使用邀请码（改为学号+姓名认领），只保留教师邀请码 TEACHER_INVITE_CODE；
# 旧学生邀请码 REGISTER_INVITE_CODE 已作废，不再要求（残留也不会被后端识别）。
require_env_value TEACHER_INVITE_CODE
if [[ "${TEACHER_INVITE_CODE:-}" == replace-with-* ]]; then
  fail "TEACHER_INVITE_CODE is still a placeholder; set a real teacher invite code before deploying"
fi

# 1B 会话 Cookie：生产（HTTPS）必须 Secure；仅本地 HTTP 联调允许显式 false。
if [[ "${SESSION_COOKIE_SECURE:-true}" != "true" ]]; then
  fail "SESSION_COOKIE_SECURE must be true in production (only local HTTP debugging may set false)"
fi

# 历史做题记录导出（PR2）：deploy/.env 必须显式声明 EXPORT_DIR / EXPORT_ENABLED。
# 旧 .env 缺这两项时进程会回退到 ./data/exports（WorkingDirectory 下），与 render-configs/systemd 的
# ${APP_ROOT}/data/exports 不一致，容易出现「目录不可写 → 异步导出 503」却不报错，因此发布门禁直接 fail。
for name in EXPORT_DIR EXPORT_ENABLED; do
  if ! grep -Eq "^[[:space:]]*(export[[:space:]]+)?${name}=" "${deploy_dir}/.env"; then
    fail "deploy/.env 缺少 ${name}（异步导出目录/开关）；请参考 deploy/.env.example 补齐：EXPORT_DIR=${APP_ROOT}/data/exports、EXPORT_ENABLED=true"
  fi
done

# 旧变量只做提示：1A 脚本不再读取它们，但保留在 .env 里供 3A.5 回滚 pre-1a 使用。
if [[ -n "${POSTGRES_USER_DB:-}" || -n "${POSTGRES_CORE_DB:-}" ]]; then
  warn "legacy POSTGRES_USER_DB/POSTGRES_CORE_DB present; kept for rollback only, 1A uses POSTGRES_DB=${POSTGRES_DB}"
fi
if [[ -n "${CONSUL_HOST:-}" || -n "${GATEWAY_ADDR:-}" ]]; then
  warn "legacy CONSUL_*/GATEWAY_ADDR present in .env; 1A no longer reads them"
fi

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

if command -v systemctl >/dev/null 2>&1; then
  for legacy_unit in wust-user wust-core-data wust-gateway wust-agent; do
    if systemctl is-active --quiet "${legacy_unit}.service" 2>/dev/null; then
      warn "legacy ${legacy_unit}.service is active; it shares port 8000/8001 and deploy-backend.sh will disable it first"
    fi
  done
fi

if [[ -n "${APP_ROOT:-}" ]]; then
  check_writable_dir "${APP_ROOT}" "APP_ROOT"
  check_writable_dir "${APP_ROOT}/bin" "backend bin directory"
  check_writable_dir "${APP_ROOT}/conf" "config directory"
  check_writable_dir "${APP_ROOT}/conf/server" "single-process config directory"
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

# ---------------------------------------------------------------- C0：v1 发布迁移预检
# 复用 rebuild-db-v1.sh --dry-run 的探测逻辑（版本/签名口径一致，避免两处漂移），
# 只报告本次发布会走哪条路径；真正的阻断由 rebuild 脚本执行时兜底。
# TODO(W0-07): 口径原出自旧 app/common/data/migrate/schema.go（该文件已随清场删除，
# 现由 cmd/server migrate 的 goose 版本表判定）；本脚本探测逻辑重写归 W1-B27，先只加注释、不改行为。
# 客户端 IP 信任开关（限流 key）：生产在 Nginx 之后，若为 false/缺失，所有请求的
# RemoteAddr 都是 127.0.0.1 → 登录 5r/m 会变成全站共用一个桶（等同全站封锁）。
# 因此 prod 形态这里选择 FAIL 而不是 WARN：默认值恰好是危险值，告警会被忽略。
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

check_v1_migration_state() {
  local new_db="${POSTGRES_DB:-algo}"
  local dry_run_output dry_run_rc
  if [[ ! "${new_db}" =~ ^[a-z_][a-z0-9_]*$ ]]; then
    fail "POSTGRES_DB 不是安全的数据库标识符: '${new_db}'"
    return
  fi
  if ! command -v psql >/dev/null 2>&1; then
    warn "psql not found; skip v1 migration state precheck"
    return
  fi
  if ! psql_admin_query "SELECT 1" >/dev/null 2>&1; then
    warn "cannot connect PostgreSQL (${POSTGRES_HOST}:${POSTGRES_PORT}); v1 migration precheck skipped; deploy-backend starts containers first"
    return
  fi
  set +e
  dry_run_output="$(bash "${script_dir}/rebuild-db-v1.sh" --dry-run 2>&1)"
  dry_run_rc=$?
  set -e
  if (( dry_run_rc != 0 )); then
    fail "v1 publish migration precheck failed（详见 deploy/scripts/rebuild-db-v1.sh --dry-run）：$(printf '%s' "${dry_run_output}" | tail -n 3 | tr '\n' ' ')"
    return
  fi
  if [[ "${dry_run_output}" == *"无需重建"* ]]; then
    ok "database ${new_db} is already v1 baseline; publish will skip DB rebuild"
  else
    warn "database ${new_db} is not v1 yet; publish will run one-time rebuild/migrate (stop → rename ${new_db}_pre_v1 → create empty ${new_db} → migrate). See plan:"
    printf '%s\n' "${dry_run_output}" | sed 's/^/  /'
  fi
}

check_forwarded_for_trust
check_v1_migration_state

check_port_hint "jufe-algo" "${SERVER_HTTP_ADDR:-}"
check_loopback_addr "jufe-algo" "${SERVER_HTTP_ADDR:-}"

echo "Preflight finished with ${errors} error(s), ${warnings} warning(s)."
if ((errors > 0)); then
  exit 1
fi