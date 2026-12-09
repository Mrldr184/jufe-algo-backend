#!/usr/bin/env bash
# =============================================================================
# drop-preserved-db.sh — 到期清理 cutover 保留库（<POSTGRES_DB>_pre_v1[...]）
#
# 背景（Q2）：v1→greenfield 一次性切换后，旧库保留为 <db>_pre_v1；保留到本学期结束，
# **只允许**通过本脚本删除。安全约束：
#   1. 目标库名必须匹配 <POSTGRES_DB>_pre_v1 或 <POSTGRES_DB>_pre_v1_<数字>，且不等于生产库；
#   2. 库名二次确认：--name 与 --confirm 必须完全一致（防手滑/防复制粘贴错库）；
#   3. 最近一次数据库备份必须在 24h 内（${DB_BACKUP_DIR}/latest）；
#   4. 目标库没有其它活动连接（不自动踢连接，有连接就失败）；
#   5. 只删保留库，绝不接受生产库/系统库/任意库名。
#
# 用法：
#   bash deploy/scripts/drop-preserved-db.sh --name algo_pre_v1 --confirm algo_pre_v1
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

prod_db="${POSTGRES_DB:-algo}"
db_name=""
confirm=""

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/drop-preserved-db.sh --name <保留库名> --confirm <同一保留库名>

  --name NAME     要删除的保留库（必须是 <POSTGRES_DB>_pre_v1 或 <POSTGRES_DB>_pre_v1_<数字>）
  --confirm NAME  二次确认，必须与 --name 完全一致
  -h, --help      显示本帮助
USAGE
}

while (( $# > 0 )); do
  case "$1" in
    --name)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --name 需要库名" >&2; exit 2; }
      db_name="$2"; shift 2 ;;
    --confirm)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --confirm 需要库名" >&2; exit 2; }
      confirm="$2"; shift 2 ;;
    -h | --help) usage; exit 0 ;;
    *) echo "ERROR: 未知参数 $1" >&2; usage >&2; exit 2 ;;
  esac
done

fail() {
  echo "ERROR: $*" >&2
  exit 1
}

[[ -n "${db_name}" ]] || { usage >&2; fail "--name 必填"; }
[[ -n "${confirm}" ]] || { usage >&2; fail "--confirm 必填（二次确认）"; }
[[ "${db_name}" == "${confirm}" ]] || fail "--name 与 --confirm 不一致：'${db_name}' != '${confirm}'"
require_safe_db_identifier "${db_name}" "保留库名"
require_safe_db_identifier "${prod_db}" "POSTGRES_DB"

if [[ "${db_name}" == "${prod_db}" ]]; then
  fail "拒绝删除生产库 ${prod_db}"
fi
case "${db_name}" in
  postgres | template0 | template1) fail "拒绝删除系统库 ${db_name}" ;;
esac
if [[ ! "${db_name}" =~ ^${prod_db}_pre_v1(_[0-9]+)?$ ]]; then
  fail "只允许删除 <POSTGRES_DB>_pre_v1 形式的保留库（当前 '${db_name}'，生产库 '${prod_db}'）"
fi

require_command psql
if ! psql_admin_query "SELECT 1" >/dev/null 2>&1; then
  fail "无法连接 PostgreSQL ${POSTGRES_HOST}:${POSTGRES_PORT}"
fi
db_exists "${db_name}" || fail "保留库不存在：${db_name}"

# 24h 内必须有成功备份（latest 软链 mtime）。
latest="${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}/latest"
[[ -e "${latest}" ]] || fail "未找到数据库备份 ${latest}；先跑 backup-db.sh，确认备份可用后再删保留库"
now="$(date +%s)"
mtime="$(stat -Lc %Y "${latest}" 2>/dev/null || true)"
[[ "${mtime}" =~ ^[0-9]+$ ]] || fail "无法读取备份时间：${latest}"
age_hours=$(( (now - mtime) / 3600 ))
if (( age_hours > 24 )); then
  fail "最近备份已 ${age_hours}h（>24h）：${latest}；先重新备份再删保留库"
fi
echo "OK: latest backup is ${age_hours}h old (${latest})"

active="$(psql_admin_query "SELECT count(*) FROM pg_stat_activity WHERE datname = '${db_name}' AND pid <> pg_backend_pid()")"
if [[ "${active}" != "0" ]]; then
  fail "保留库 ${db_name} 仍有 ${active} 个活动连接；先停掉相关进程再重试（本脚本不自动踢连接）"
fi

echo "Dropping preserved database ${db_name}（二次确认已通过，生产库不动）..."
terminate_db_connections "${db_name}"
psql_admin_query "DROP DATABASE \"${db_name}\"" >/dev/null
echo "OK: dropped ${db_name}"
