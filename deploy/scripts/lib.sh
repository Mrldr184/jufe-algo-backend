#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
deploy_dir="$(cd "${script_dir}/.." && pwd)"
# shellcheck disable=SC2034
repo_dir="$(cd "${deploy_dir}/.." && pwd)"

export PATH="/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:${PATH}"

# 1A 起是单服务（jufe-algo）+ 单库（POSTGRES_DB）。
# 服务器上的 deploy/.env 不在 git 里，旧 .env 里只有 POSTGRES_USER_DB/POSTGRES_CORE_DB，
# 所以新变量一律在这里补默认值，兼容老 .env 且无需在服务器上改文件。
# 旧变量 POSTGRES_USER_DB/POSTGRES_CORE_DB 仅原样保留（回滚 pre-1a 时旧脚本还要用），
# 1A 的脚本不再读取它们。
apply_compat_defaults() {
  export POSTGRES_DB="${POSTGRES_DB:-algo}"
  export SERVER_HTTP_ADDR="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"

  # agent 开关会渲染进 systemd 单元（Environment=ENABLE_AGENT=...），必须始终有值。
  export ENABLE_AGENT="${ENABLE_AGENT:-0}"

  # agent/smtp 是配置模板里的可选段：默认关闭时给空值/0，保证渲染出的 YAML 合法；
  # ENABLE_AGENT=0 时进程根本不构造 agent 模块，这些值不参与任何逻辑。
  export AI_MODEL="${AI_MODEL:-}"
  export AI_API_KEY="${AI_API_KEY:-}"
  export SMTP_HOST="${SMTP_HOST:-}"
  export SMTP_PORT="${SMTP_PORT:-0}"
  export SMTP_USERNAME="${SMTP_USERNAME:-}"
  export SMTP_PASSWORD="${SMTP_PASSWORD:-}"
  export SMTP_FROM="${SMTP_FROM:-}"

  # 3 批：Redis 水位/服务健康巡检 timer 的日历（默认每 10 分钟），渲染进
  # jufe-algo-healthcheck.timer；旧 .env 没有该变量时用这个默认值。
  export HEALTHCHECK_TIMER_ON_CALENDAR="${HEALTHCHECK_TIMER_ON_CALENDAR:-*:0/10}"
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
  PGPASSWORD="${POSTGRES_PASSWORD}" psql -X -v ON_ERROR_STOP=1 \
    -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" \
    -d "${db}" -tA -c "${sql}"
}
