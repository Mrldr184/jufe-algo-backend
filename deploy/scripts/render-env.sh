#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/render-env.sh — 渲染 <APP_ROOT>/conf/.env（W1-B27 / H §9）
#
# greenfield 进程只读环境变量（不读 YAML）：systemd 通过 EnvironmentFile 注入
# conf/.env。本脚本把 deploy/.env 里的旧命名（POSTGRES_*/SERVER_HTTP_ADDR）
# 映射成 internal/platform/config 实际读取的名字（DATABASE_URL/HTTP_ADDR…）。
#
# 产出：<APP_ROOT>/conf/.env（0600，属主 APP_USER）；值不打印到终端。
# 幂等：重复执行覆盖同一文件。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

conf_dir="${APP_ROOT}/conf"
env_file="${conf_dir}/.env"

mkdir -p "${conf_dir}"
chmod 0755 "${conf_dir}"

# 由 POSTGRES_* 组合 DSN；密码可能含特殊字符，用 URL 编码（%XX）后再拼。
urlencode() {
  local raw="$1" out="" c i
  for (( i=0; i<${#raw}; i++ )); do
    c="${raw:i:1}"
    case "${c}" in
      [a-zA-Z0-9.~_-]) out+="${c}" ;;
      *) out+="$(printf '%%%02X' "'${c}")" ;;
    esac
  done
  printf '%s' "${out}"
}

db_url="postgres://$(urlencode "${POSTGRES_USER}"):$(urlencode "${POSTGRES_PASSWORD}")@${POSTGRES_HOST}:${POSTGRES_PORT}/${POSTGRES_DB}?sslmode=disable"

umask 077
tmp="$(mktemp)"
trap 'rm -f "${tmp}"' EXIT

cat > "${tmp}" <<ENVEOF
# 由 deploy/scripts/render-env.sh 渲染；源：deploy/.env（不要手改本文件）。
# internal/platform/config 读取项，口径见 deploy/ENV.md 与 H §6。
APP_ENV=${APP_ENV:-prod}
# 客户端 IP 信任开关（cmd/server 限流用；见 deploy/ENV.md §6 与 nginx 模板注释）。
# 默认 false 是安全侧默认：直连时忽略 X-Forwarded-For；生产必须由 deploy/.env 显式设 true。
TRUST_FORWARDED_FOR=${TRUST_FORWARDED_FOR:-false}
DATABASE_URL=${db_url}
DATA_DIR=${DATA_DIR:-${APP_ROOT}/data}
UPLOAD_DIR=${UPLOAD_DIR:-${APP_ROOT}/data/uploads}
EXPORT_DIR=${EXPORT_DIR:-${APP_ROOT}/data/exports}
HTTP_ADDR=${SERVER_HTTP_ADDR:-127.0.0.1:8000}
METRICS_ADDR=${METRICS_ADDR:-127.0.0.1:9090}
LOG_LEVEL=${LOG_LEVEL:-info}
SESSION_COOKIE_NAME=${SESSION_COOKIE_NAME:-jufe_sid}
PLUGIN_MIN_PROTOCOL=${PLUGIN_MIN_PROTOCOL:-1}
BOOTSTRAP_ADMIN_USERNAME=${BOOTSTRAP_ADMIN_USERNAME:-jufe_admin}
BOOTSTRAP_ADMIN_NAME=${BOOTSTRAP_ADMIN_NAME:-管理员}
DB_MAX_CONNS=${DB_MAX_CONNS:-10}
DB_MIN_CONNS=${DB_MIN_CONNS:-1}
DB_LOCK_TIMEOUT=${DB_LOCK_TIMEOUT:-4s}
ENVEOF

# 仅 seed 读取；存在才写，避免空密码落盘（seed 子命令用一次）。
if [[ -n "${BOOTSTRAP_ADMIN_PASSWORD:-}" ]]; then
  printf 'BOOTSTRAP_ADMIN_PASSWORD=%s
' "${BOOTSTRAP_ADMIN_PASSWORD}" >> "${tmp}"
fi

install -m 0600 "${tmp}" "${env_file}"
if [[ "${EUID}" -eq 0 ]]; then
  chown "${APP_USER}:${APP_USER}" "${env_file}"
fi

echo "Rendered ${env_file} (mode 0600; values not printed)."
