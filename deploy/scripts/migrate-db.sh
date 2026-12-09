#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/migrate-db.sh — 唯一数据库迁移入口（greenfield）
#
# 用法：
#   bash deploy/scripts/migrate-db.sh            # 建库（若不存在）→ migrate（幂等）
#   bash deploy/scripts/migrate-db.sh --check    # 只读：库存在 / goose 版本 / 本地最高版本 / behind|ahead
#   bash deploy/scripts/migrate-db.sh --dry-run  # 同 --check
#   bash deploy/scripts/migrate-db.sh --binary PATH --migrations DIR
#
# 约定（W7-F01/F08）：
#   - 这是发布链唯一迁移入口；deploy-backend.sh 调用本脚本，deploy-release.sh 不直接迁移。
#   - 迁移目录默认 ${repo_dir}/migrations，始终显式传 -migrations，不依赖 cwd。
#   - 默认流程：数据库不存在就建库（名字先按安全标识符校验），再执行新二进制的 migrate；
#     已存在且为空库/受管库照常 migrate；非空且无 goose 表的库直接拒绝。
#   - 连续执行第二次是 no-op：goose/river 均 0 条，退出 0；二次发布安全。
#   - **本脚本不做任何库名操作**（不改名、不删库）：发布链永远不含库级动作，
#     一次性 v1→greenfield 切换走 deploy/scripts/legacy/cutover-v1-to-greenfield.sh。
#   - --check 输出 status=current|behind|ahead|absent|unmanaged|unreachable：
#     behind 只说明有未应用迁移（preflight 仅 WARN），ahead（库比代码新）必须 FAIL。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

migrations_dir="${MIGRATIONS_DIR:-${repo_dir}/migrations}"
binary="${MIGRATE_BINARY:-${APP_ROOT}/bin/jufe-algo}"
db_name="${POSTGRES_DB:-algo}"
check_only=0

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/migrate-db.sh [--check|--dry-run] [--binary PATH] [--migrations DIR]

  --check, --dry-run   只读检查：库存在/goose 版本/本地最高版本/status=current|behind|ahead
  --binary PATH        迁移用的二进制（默认 <APP_ROOT>/bin/jufe-algo）
  --migrations DIR     迁移目录（默认 <repo>/migrations）
  -h, --help           显示本帮助
USAGE
}

while (( $# > 0 )); do
  case "$1" in
    --check | --dry-run) check_only=1; shift ;;
    --binary)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --binary 需要路径" >&2; exit 2; }
      binary="$2"; shift 2 ;;
    --migrations)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --migrations 需要目录" >&2; exit 2; }
      migrations_dir="$2"; shift 2 ;;
    -h | --help) usage; exit 0 ;;
    *) echo "ERROR: 未知参数 $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_command psql
require_safe_db_identifier "${db_name}" "POSTGRES_DB"

if [[ ! -d "${migrations_dir}" ]]; then
  echo "ERROR: 迁移目录不存在：${migrations_dir}" >&2
  exit 1
fi
local_version="$(find "${migrations_dir}" -maxdepth 1 -type f -name '*.sql' -printf '%f\n' \
  | sed -nE 's/^0*([0-9]+)_.*/\1/p' | sort -n | tail -n 1)"
if [[ -z "${local_version}" ]]; then
  echo "ERROR: 迁移目录没有可识别的 0NNNN_*.sql 文件：${migrations_dir}" >&2
  exit 1
fi

print_state() {
  local exists="$1" managed="$2" goose_version="$3" status="$4"
  echo "database: ${POSTGRES_USER}@${POSTGRES_HOST}:${POSTGRES_PORT}/${db_name}"
  echo "exists=${exists}"
  echo "managed=${managed}"
  echo "goose_version=${goose_version}"
  echo "local_version=${local_version}"
  echo "status=${status}"
}

# 只读探测；连不上 PostgreSQL 时输出 status=unreachable 并退出 3（preflight 归为 WARN）。
if ! psql_admin_query "SELECT 1" >/dev/null 2>&1; then
  print_state "unknown" "unknown" "unknown" "unreachable"
  echo "ERROR: 无法连接 PostgreSQL ${POSTGRES_HOST}:${POSTGRES_PORT}（deploy-backend 会先启动容器）" >&2
  exit 3
fi

if ! db_exists "${db_name}"; then
  if (( check_only == 1 )); then
    print_state "no" "no" "none" "absent"
    echo "NOTE: 数据库不存在；默认执行会先 CREATE DATABASE 再 migrate（本检查不改库）。"
    exit 0
  fi
  echo "Creating database ${db_name}..."
  psql_admin_query "CREATE DATABASE \"${db_name}\"" >/dev/null
fi

has_goose="$(psql_db_query "${db_name}" "SELECT to_regclass('public.goose_db_version') IS NOT NULL")"
tables="$(count_user_tables "${db_name}")"
if [[ "${has_goose}" != "t" ]]; then
  if [[ "${tables}" != "0" ]]; then
    print_state "yes" "no" "none" "unmanaged"
    echo "ERROR: 数据库 ${db_name} 非空（${tables} 张表）且没有 goose 版本表（非受管库）。" >&2
    echo "greenfield 不兼容旧库结构：请走 deploy/scripts/legacy/cutover-v1-to-greenfield.sh（保留旧库）后再发布。" >&2
    exit 1
  fi
  goose_version=0
else
  goose_version="$(psql_db_query "${db_name}" "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied")"
fi

if (( goose_version < local_version )); then
  status="behind"
elif (( goose_version > local_version )); then
  status="ahead"
else
  status="current"
fi
managed="no"
if [[ "${has_goose}" == "t" ]]; then
  managed="yes"
fi
print_state "yes" "${managed}" "${goose_version}" "${status}"

if (( check_only == 1 )); then
  case "${status}" in
    current) echo "OK: schema is current (goose=${goose_version}, local=${local_version})" ;;
    behind) echo "WARN: schema is behind: goose=${goose_version}, local=${local_version}; publish will migrate" ;;
    ahead)
      echo "ERROR: schema is ahead of the repository: goose=${goose_version}, local=${local_version}" >&2
      exit 1
      ;;
  esac
  exit 0
fi

if [[ "${status}" == "ahead" ]]; then
  echo "ERROR: 数据库 schema（${goose_version}）比仓库迁移（${local_version}）新，拒绝继续；请使用匹配的 release。" >&2
  exit 1
fi

if [[ ! -x "${binary}" ]]; then
  echo "ERROR: 迁移二进制不存在或不可执行：${binary}" >&2
  echo "先运行 deploy-backend.sh（它会构建新二进制），或显式传 --binary。" >&2
  exit 1
fi

load_conf_env
assert_migratable_db "${db_name}"

echo "Running migrate (idempotent; -migrations ${migrations_dir})..."
"${binary}" migrate -migrations "${migrations_dir}"

final_version="$(psql_db_query "${db_name}" "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied")"
echo "Done. goose_version=${final_version} (local=${local_version})."
