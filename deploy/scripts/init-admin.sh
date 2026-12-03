#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "Usage: $0 <username>"
  exit 1
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env
require_command psql

username="$1"
# 1A 起单库 ${POSTGRES_DB:-algo}（旧库 algo_user / algo_core_data 仅保留供回滚）。
# 角色编号口径（0004 互换后）：0=普通用户 1=教练(教师) 2=管理员，管理员必须写 2。
PGPASSWORD="${POSTGRES_PASSWORD}" psql -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" \
  -v username="${username}" <<'SQL'
UPDATE users SET role_id = 2 WHERE username = :'username';
SQL

echo "Promoted ${username} to admin in database ${POSTGRES_DB}. Log out and log back in on the frontend."
