#!/usr/bin/env bash
set -euo pipefail
umask 077

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env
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
