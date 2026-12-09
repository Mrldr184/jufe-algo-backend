#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir="$(cd "${script_dir}/.." && pwd)"
# shellcheck disable=SC2034
repo_dir="$(cd "${deploy_dir}/.." && pwd)"

# 保留调用方 PATH 的优先级（CI 会把 pg_dump/pg_restore 16 shim 放最前），只把
# 系统默认路径补在末尾；否则脚本会把 shim 覆盖成 runner 自带的 PG17 客户端。
export PATH="${PATH:-/usr/local/bin:/usr/bin:/bin}:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"

# 1A 起是单服务（jufe-algo）+ 单库（POSTGRES_DB）。
# 服务器上的 deploy/.env 不在 git 里，旧 .env 里只有 POSTGRES_USER_DB/POSTGRES_CORE_DB，
# 所以新变量一律在这里补默认值，兼容老 .env 且无需在服务器上改文件。
# 旧变量 POSTGRES_USER_DB/POSTGRES_CORE_DB 仅原样保留（回滚 pre-1a 时旧脚本还要用），
# 1A 的脚本不再读取它们。
apply_compat_defaults() {
  export POSTGRES_DB="${POSTGRES_DB:-algo}"
  export SERVER_HTTP_ADDR="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"

  # 3 批：Redis 水位/服务健康巡检 timer 的日历（默认每 10 分钟），渲染进
  # jufe-algo-healthcheck.timer；旧 .env 没有该变量时用这个默认值。
  export HEALTHCHECK_TIMER_ON_CALENDAR="${HEALTHCHECK_TIMER_ON_CALENDAR:-*:0/10}"

  # 导出目录：greenfield 进程只读 EXPORT_DIR（缺省从 DATA_DIR 派生）；部署侧统一落到
  # ${APP_ROOT}/data/exports，保证渲染/预检/进程同一口径。
  export EXPORT_DIR="${EXPORT_DIR:-${APP_ROOT:-/opt/jufe-algo}/data/exports}"
}

load_env() {
  if [[ ! -f "${deploy_dir}/.env" ]]; then
    cp "${deploy_dir}/.env.example" "${deploy_dir}/.env"
    echo "Created ${deploy_dir}/.env from .env.example. Edit it, then rerun this command."
    exit 1
  fi

  set -a
  # shellcheck disable=SC1090,SC1091
  source "${deploy_dir}/.env"
  set +a

  apply_compat_defaults
}

require_command() {
  local name="$1"
  if ! command -v "$name" >/dev/null 2>&1; then
    echo "Missing required command: ${name}"
    exit 1
  fi
}

run_sudo() {
  if [[ -n "${SUDO_PASSWORD:-}" ]]; then
    printf "%s\n" "${SUDO_PASSWORD}" | sudo -S "$@"
  else
    sudo "$@"
  fi
}

sudo_write_template() {
  local src="$1"
  local dst="$2"
  local tmp
  tmp="$(mktemp)"
  envsubst < "$src" > "$tmp"
  run_sudo install -m 0644 "$tmp" "$dst"
  rm -f "$tmp"
}

# 从 ${SERVER_HTTP_ADDR} 里取端口，用于健康检查（进程始终监听 127.0.0.1）。
server_http_port() {
  local addr="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"
  printf '%s' "${addr##*:}"
}

# ---------------------------------------------------------------- C0 发布迁移共用助手
# 数据库名会拼进 SQL（ALTER DATABASE / CREATE DATABASE），必须先按安全标识符校验，
# 防止 deploy/.env 里的异常值造成 SQL 注入或误操作。
require_safe_db_identifier() {
  local name="$1"
  local label="$2"
  if [[ ! "${name}" =~ ^[a-z_][a-z0-9_]*$ ]]; then
    echo "ERROR: ${label} 不是安全的数据库标识符（只允许小写字母/数字/下划线，且不以数字开头）: '${name}'" >&2
    exit 1
  fi
}

# psql_admin_query <sql>：连接 postgres 维护库执行只读/DDL，输出 -tA。
# 密码只通过 PGPASSWORD 环境变量传给 libpq，不进入 argv（ps 看不到）。
psql_admin_query() {
  local sql="$1"
  PGPASSWORD="${POSTGRES_PASSWORD}" psql -X -v ON_ERROR_STOP=1 \
    -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" \
    -d postgres -tA -c "${sql}"
}

# psql_db_query <db> <sql>：连接指定业务库执行只读查询，输出 -tA。
psql_db_query() {
  local db="$1"
  local sql="$2"
  # PGTZ=UTC：让 timestamptz 的 t::text 输出与会话时区无关；备份/恢复指纹比对
  # 可能发生在不同时区的服务器上，必须固定成 UTC（否则会被误判为内容不一致）。
  PGTZ=UTC PGPASSWORD="${POSTGRES_PASSWORD}" psql -X -v ON_ERROR_STOP=1 \
    -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" \
    -d "${db}" -tA -c "${sql}"
}

# ---------------------------------------------------------------- 部署链共用助手（greenfield）
# load_conf_env：把 render-env.sh 生成的 ${APP_ROOT}/conf/.env 读进当前进程环境。
# 用于「不经过 systemd」的一次性命令（migrate / seed）；值不打印到终端。
load_conf_env() {
  local file="${1:-${APP_ROOT}/conf/.env}"
  if [[ ! -f "${file}" ]]; then
    echo "ERROR: 缺少 ${file}（先运行 deploy/scripts/render-env.sh）" >&2
    return 1
  fi
  set -a
  # shellcheck disable=SC1090,SC1091
  source "${file}"
  set +a
}

# db_exists <db>：维护库上判断目标数据库是否存在。
db_exists() {
  local db="$1"
  [[ "$(psql_admin_query "SELECT count(*) FROM pg_database WHERE datname = '${db}'")" == "1" ]]
}

# terminate_db_connections <db>：DROP/恢复前踢掉目标库上的其它连接。
terminate_db_connections() {
  local db="$1"
  psql_admin_query "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}' AND pid <> pg_backend_pid()" >/dev/null
}

# count_user_tables <db>：统计库里非系统 schema 的普通表数量（含 goose 表）。
count_user_tables() {
  local db="$1"
  psql_db_query "${db}" "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')"
}

# assert_migratable_db <db>：只允许「空库」或「已有 goose 版本表的受管库」跑 migrate。
# greenfield 不兼容旧库：非空但没有 goose 表的库必须人工处理，绝不混入 greenfield schema。
assert_migratable_db() {
  local db="$1"
  require_safe_db_identifier "${db}" "POSTGRES_DB"
  if ! db_exists "${db}"; then
    echo "ERROR: 数据库 ${db} 不存在；先创建数据库（deploy-backend.sh 会自动建库）" >&2
    return 1
  fi
  local has_goose tables
  has_goose="$(psql_db_query "${db}" "SELECT to_regclass('public.goose_db_version') IS NOT NULL")"
  tables="$(count_user_tables "${db}")"
  if [[ "${has_goose}" != "t" && "${tables}" != "0" ]]; then
    echo "ERROR: 数据库 ${db} 非空（${tables} 张表）且没有 goose 版本表（非受管库）。" >&2
    echo "greenfield 不兼容旧库结构：请先备份，并按 OPERATIONS 手册把旧库改名/清理后再发布。" >&2
    return 1
  fi
  return 0
}

# db_fingerprint_sql：表级「行数 + 内容指纹」SQL（备份/恢复校验共用，PG11+）。
# 指纹 = sum(hashtextextended(行文本, 0))；空表记 0。输出格式为 psql -tA 的
# schema.table|row_count|fingerprint，供 diff 逐行比对。
db_fingerprint_sql() {
  cat <<'SQL'
SELECT n.nspname || '.' || c.relname || '|' ||
       ((xpath('/row/c/text()', q.xml))[1])::text || '|' ||
       ((xpath('/row/h/text()', q.xml))[1])::text
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL (
  SELECT query_to_xml(
    format('SELECT count(*)::bigint AS c, coalesce(sum(hashtextextended(t::text, 0)), 0)::text AS h FROM %I.%I t',
           n.nspname, c.relname),
    false, true, '') AS xml
) q
WHERE c.relkind = 'r'
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname NOT LIKE 'pg_toast%'
ORDER BY 1;
SQL
}
