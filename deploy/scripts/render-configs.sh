#!/usr/bin/env bash
set -euo pipefail
umask 077

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

require_command envsubst

# 1A 起只有一个进程、一份配置：${APP_ROOT}/conf/server/config.yaml。
# 进程与 nginx 同机，监听地址只允许本机；服务器上的 .env 不在 git 里，
# 旧 .env 没有 SERVER_HTTP_ADDR，所以默认值在 lib.sh 的 apply_compat_defaults 里补。
addr="${SERVER_HTTP_ADDR}"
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

# 10# 前缀：${addr_port} 可能带前导 0（如 08000），避免被当成八进制解析。
addr_port_num=$((10#${addr_port}))
if (( addr_port_num < 1 || addr_port_num > 65535 )); then
  echo "ERROR: SERVER_HTTP_ADDR port out of range (1-65535): '${addr_port}'" >&2
  exit 1
fi

# 统一按十进制重写端口（去掉前导 0，08000 会让 Go 的 net.Listen 报 invalid port），
# 并把主机部分强制收口到 127.0.0.1。
addr_port="${addr_port_num}"
if [[ "${addr_host}" != "127.0.0.1" ]]; then
  echo "WARN: SERVER_HTTP_ADDR (${addr}) is not 127.0.0.1; forcing 127.0.0.1:${addr_port}" >&2
  addr_host="127.0.0.1"
fi
export SERVER_HTTP_ADDR="${addr_host}:${addr_port}"

# 渲染前先确认必填值非空：envsubst 会把未设置变量替换成空串，
# 配置里出现空 DSN 时进程要到启动后才报错，排查成本更高。
required_env=(
  POSTGRES_HOST
  POSTGRES_PORT
  POSTGRES_USER
  POSTGRES_PASSWORD
  POSTGRES_DB
  REDIS_HOST
  REDIS_PORT
  REDIS_PASSWORD
  JWT_SECRET
)

for name in "${required_env[@]}"; do
  if [[ -z "${!name:-}" ]]; then
    echo "ERROR: missing required env: ${name}" >&2
    exit 1
  fi
done

conf_dir="${APP_ROOT}/conf/server"
config_file="${conf_dir}/config.yaml"

mkdir -p "${conf_dir}"

# 本脚本开头设了 umask 077：以 root 执行时 mkdir 会得到 0700 root:root 的目录，
# 而 systemd 服务以 User=${APP_USER} 启动，连目录都打不开
# （进程报 open /opt/wust-algo/conf/server: permission denied，1A 首次发布已踩）。
# 因此目录显式 0755 并交给服务账号；配置文件本身仍保持 0600。
chmod 0755 "${conf_dir}"
if [[ "${EUID}" -eq 0 && -n "${APP_USER:-}" ]]; then
  chown "${APP_USER}:${APP_USER}" "${conf_dir}"
fi

tmp_config="$(mktemp)"
envsubst < "${deploy_dir}/config/server.config.yaml.tpl" > "${tmp_config}"
install -m 0600 "${tmp_config}" "${config_file}"
rm -f "${tmp_config}"

# 部署脚本以 root 运行时，配置会归 root 所有，而 systemd 服务以 User=${APP_USER} 启动，
# 0600 下服务账号读不到配置。此时显式把属主交回服务账号；非 root 运行时属主本已正确。
if [[ "${EUID}" -eq 0 ]]; then
  if [[ -z "${APP_USER:-}" ]]; then
    echo "ERROR: APP_USER is not set; rendered config would stay root-owned and jufe-algo cannot read it" >&2
    exit 1
  fi
  chown "${APP_USER}:${APP_USER}" "${config_file}"
fi

# 历史做题记录导出（PR2）：异步 ZIP 落盘目录。脚本开头 umask 077 会把 mkdir -p 新建目录建成 0700，
# 而进程以 User=${APP_USER} 启动，因此导出目录显式 0750 并交给服务账号；目录已存在时只补属主/权限，
# 不递归 chown 文件（UPLOAD_DIR 等同级目录保持原状）。
# P2-7：只处理导出目录本身。APP_ROOT/data 根仅在「不存在」时按 0755 创建并交给运行用户，
# 绝不 chmod/chown 已存在的 data 根（避免与 UPLOAD_DIR 等其它 data 子目录的属主策略打架）。
export_dir="${EXPORT_DIR:-${APP_ROOT}/data/exports}"
data_root="$(dirname "${export_dir}")"
if [[ ! -d "${data_root}" ]]; then
  mkdir -p "${data_root}"
  chmod 0755 "${data_root}"
  if [[ "${EUID}" -eq 0 && -n "${APP_USER:-}" ]]; then
    chown "${APP_USER}:${APP_USER}" "${data_root}"
  fi
fi
mkdir -p "${export_dir}"
chmod 0750 "${export_dir}"
if [[ "${EUID}" -eq 0 ]]; then
  if [[ -z "${APP_USER:-}" ]]; then
    echo "ERROR: APP_USER is not set; export dir would stay root-owned and jufe-algo cannot write it" >&2
    exit 1
  fi
  chown "${APP_USER}:${APP_USER}" "${export_dir}"
fi
echo "Ensured export dir: ${export_dir} (mode 0750, owner ${APP_USER:-$(id -un)})"

echo "Rendered config: ${config_file} (listen ${SERVER_HTTP_ADDR}, db ${POSTGRES_DB})"
