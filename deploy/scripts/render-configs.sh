#!/usr/bin/env bash
set -euo pipefail
umask 077

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

# app 服务端口收口：nginx 与 consul 都跑在本机，user/core_data/agent 不需要对外监听。
# 服务器上的 deploy/.env 不在 git 里，无法靠改 .env 收口，因此渲染时统一把主机部分
# 强制为 127.0.0.1，只保留原有端口。空值或解析不出端口时保持原样，避免产出非法地址。
loopback_addr_names=(
  USER_HTTP_ADDR
  USER_GRPC_ADDR
  CORE_HTTP_ADDR
  CORE_GRPC_ADDR
  AGENT_HTTP_ADDR
  AGENT_GRPC_ADDR
)
for addr_name in "${loopback_addr_names[@]}"; do
  addr_value="${!addr_name:-}"
  if [[ -z "${addr_value}" ]]; then
    continue
  fi
  addr_port="${addr_value##*:}"
  if [[ -z "${addr_port}" ]]; then
    continue
  fi
  printf -v "${addr_name}" '%s' "127.0.0.1:${addr_port}"
done
export USER_HTTP_ADDR USER_GRPC_ADDR CORE_HTTP_ADDR CORE_GRPC_ADDR AGENT_HTTP_ADDR AGENT_GRPC_ADDR

require_command envsubst

mkdir -p "${APP_ROOT}/conf/user" "${APP_ROOT}/conf/core_data" "${APP_ROOT}/conf/agent" "${APP_ROOT}/conf/gateway"

envsubst < "${deploy_dir}/config/user.config.yaml.tpl" > "${APP_ROOT}/conf/user/config.yaml"
envsubst < "${deploy_dir}/config/core_data.config.yaml.tpl" > "${APP_ROOT}/conf/core_data/config.yaml"
envsubst < "${deploy_dir}/config/agent.config.yaml.tpl" > "${APP_ROOT}/conf/agent/config.yaml"
envsubst < "${deploy_dir}/config/gateway.config.yaml.tpl" > "${APP_ROOT}/conf/gateway/config.yaml"

config_files=(
  "${APP_ROOT}/conf/user/config.yaml"
  "${APP_ROOT}/conf/core_data/config.yaml"
  "${APP_ROOT}/conf/agent/config.yaml"
  "${APP_ROOT}/conf/gateway/config.yaml"
)

for config_file in "${config_files[@]}"; do
  if [[ ! -f "${config_file}" ]]; then
    echo "ERROR: rendered config is missing: ${config_file}" >&2
    exit 1
  fi
done

chmod 0600 "${config_files[@]}"

# 部署脚本以 root 运行时，配置会归 root 所有，而 systemd 服务以 User=${APP_USER} 启动，
# 0600 下服务账号读不到配置。此时显式把属主交回服务账号；非 root 运行时属主本已正确。
if [[ "${EUID}" -eq 0 ]]; then
  if [[ -z "${APP_USER:-}" ]]; then
    echo "ERROR: APP_USER is not set; rendered configs would stay root-owned and the services cannot read them" >&2
    exit 1
  fi
  chown "${APP_USER}:${APP_USER}" "${config_files[@]}"
fi

echo "Rendered configs under ${APP_ROOT}/conf"
