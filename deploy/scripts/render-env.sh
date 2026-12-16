#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/render-env.sh — 渲染 <APP_ROOT>/conf/.env（greenfield 唯一配置源）
#
# greenfield 进程只读环境变量（不读 YAML）：systemd 通过唯一一份 EnvironmentFile
# 注入 conf/.env（W7-F06：不再叠加 tracker/deploy/.env，避免后者覆盖 HTTP_ADDR）。
# 本脚本：
#   1. 把 deploy/.env 的旧命名（POSTGRES_*/SERVER_HTTP_ADDR）映射成
#      internal/platform/config 实际读取的名字（DATABASE_URL/HTTP_ADDR…）；
#   2. 创建 DATA_DIR / UPLOAD_DIR / EXPORT_DIR 并交给运行账号（服务进程只写数据目录）。
#
# 产出：
#   <APP_ROOT>/conf/.env                0600，systemd 唯一 EnvironmentFile
#   <APP_ROOT>/data{,/uploads,/exports} 运行账号可写（《本地跑起来》）
# 幂等：重复执行覆盖同一文件；值不打印到终端。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

app_root="${APP_ROOT:?APP_ROOT is required}"
if [[ "${app_root}" != /* ]]; then
  echo "ERROR: APP_ROOT 必须是绝对路径（当前 '${app_root}'）" >&2
  exit 1
fi

if [[ "${EUID}" -eq 0 ]]; then
  if [[ -z "${APP_USER:-}" ]]; then
    echo "ERROR: 以 root 运行时必须设置 APP_USER（否则 conf/.env 与数据目录会留在 root 名下）" >&2
    exit 1
  fi
  if ! id -u "${APP_USER}" >/dev/null 2>&1; then
    echo "ERROR: APP_USER '${APP_USER}' 不存在" >&2
    exit 1
  fi
elif [[ "$(id -un)" != "${APP_USER:-}" ]]; then
  # 非 root 部署时，conf/.env 会以当前用户 0600 落盘；与 systemd User 不一致会导致
  # 服务读不到配置。显式失败，避免发布后才在 journal 里发现 permission denied。
  echo "ERROR: 当前用户 $(id -un) 与 APP_USER '${APP_USER:-<unset>}' 不一致；请以 APP_USER 运行部署脚本，或用 root（会 chown）" >&2
  exit 1
fi

# 监听地址：必须是 host:port，端口收口为十进制，主机强制回环（Nginx 同机反代）。
addr="${SERVER_HTTP_ADDR:-127.0.0.1:8000}"
if [[ "${addr}" != *:* ]]; then
  echo "ERROR: SERVER_HTTP_ADDR must look like host:port, got '${addr}'" >&2
  exit 1
fi
addr_host="${addr%:*}"
addr_port="${addr##*:}"
if [[ -z "${addr_host}" ]]; then
  echo "ERROR: SERVER_HTTP_ADDR has an empty host part: '${addr}'" >&2
  exit 1
fi
if ! [[ "${addr_port}" =~ ^[0-9]+$ ]]; then
  echo "ERROR: SERVER_HTTP_ADDR port must be digits only, got '${addr_port}'" >&2
  exit 1
fi
# 10# 前缀：端口可能带前导 0（如 08000），避免被当成八进制解析。
addr_port_num=$((10#${addr_port}))
if (( addr_port_num < 1 || addr_port_num > 65535 )); then
  echo "ERROR: SERVER_HTTP_ADDR port out of range (1-65535): '${addr_port}'" >&2
  exit 1
fi
if [[ "${addr_host}" != "127.0.0.1" ]]; then
  echo "WARN: SERVER_HTTP_ADDR (${addr}) is not 127.0.0.1; forcing 127.0.0.1:${addr_port_num}" >&2
fi
export SERVER_HTTP_ADDR="127.0.0.1:${addr_port_num}"

conf_dir="${app_root}/conf"
env_file="${conf_dir}/.env"
data_dir="${DATA_DIR:-${app_root}/data}"
upload_dir="${UPLOAD_DIR:-${data_dir}/uploads}"
export_dir="${EXPORT_DIR:-${data_dir}/exports}"

# prod 的 DATA_DIR 必须是绝对路径（config.go 的 I-23 fail-fast 前置到这里，
# 避免服务启动/迁移阶段才报错）。
if [[ "${APP_ENV:-prod}" == "prod" && "${data_dir}" != /* ]]; then
  echo "ERROR: APP_ENV=prod 时 DATA_DIR 必须是绝对路径（当前 '${data_dir}'）" >&2
  exit 1
fi

# ensure_dir <dir> <mode>：创建目录、显式权限；root 执行时交给运行账号。
ensure_dir() {
  local dir="$1" mode="$2"
  mkdir -p "${dir}"
  chmod "${mode}" "${dir}"
  if [[ "${EUID}" -eq 0 ]]; then
    chown "${APP_USER}:${APP_USER}" "${dir}"
  fi
}

# conf 目录必须可进入（.env 本身 0600）；data/uploads/exports 按《本地跑起来》的权限约定 0700。
ensure_dir "${conf_dir}" 0755
ensure_dir "${data_dir}" 0700
ensure_dir "${upload_dir}" 0700
ensure_dir "${export_dir}" 0700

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
# internal/platform/config 读取项，口径见 deploy/ENV.md 与 《本地跑起来》。
APP_ENV=${APP_ENV:-prod}
DATABASE_URL=${db_url}
DATA_DIR=${data_dir}
UPLOAD_DIR=${upload_dir}
EXPORT_DIR=${export_dir}
HTTP_ADDR=${SERVER_HTTP_ADDR}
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
  printf 'BOOTSTRAP_ADMIN_PASSWORD=%s\n' "${BOOTSTRAP_ADMIN_PASSWORD}" >> "${tmp}"
fi

# 限时历史语言回填（可选）：deploy/.env 配置了才透传；未配置=关闭。
if [[ -n "${PLUGIN_LANGUAGE_BACKFILL_UNTIL:-}" ]]; then
  printf 'PLUGIN_LANGUAGE_BACKFILL_UNTIL=%s\n' "${PLUGIN_LANGUAGE_BACKFILL_UNTIL}" >> "${tmp}"
fi

install -m 0600 "${tmp}" "${env_file}"
if [[ "${EUID}" -eq 0 ]]; then
  chown "${APP_USER}:${APP_USER}" "${env_file}"
fi

echo "Rendered ${env_file} (mode 0600; values not printed)."
echo "Ensured data dirs: ${data_dir}, ${upload_dir}, ${export_dir} (owner ${APP_USER:-$(id -un)})."
