#!/usr/bin/env bash
# =============================================================================
# ⚠️ LEGACY / 归档脚本：**不得被 deploy-release.sh / deploy-backend.sh 调用**。
#
# greenfield 发布链的唯一迁移入口是 deploy/scripts/migrate-db.sh：
#   - 库存在即 migrate、空库也 migrate；脚本内不含任何库名操作；
#   - 不做旧库改名、不做 v1 探测、不改库名回滚（ADR-016 / 00 §8）。
#
# 本文件只保留给「v1 时代旧库」的人工排查参考，默认行为已被阉割：
#   - 任何会改库名的执行都必须显式传 --i-understand-this-renames-databases；
#   - 旧库分支（非空、非 v1 结构）从 rename_create 改成**报错退出**（宁失败不改库名）。
# 一次性 v1→greenfield 切换请用 deploy/scripts/legacy/cutover-v1-to-greenfield.sh。
#
# 原用途（15 决策 11 / §8，18 D9）：把旧库整体改名保留，再新建同名空库并执行一次性 v1 迁移。
#
# 升级（仅历史参考）：
#   bash deploy/scripts/legacy/rebuild-db-v1.sh --dry-run
#   bash deploy/scripts/legacy/rebuild-db-v1.sh --i-understand-this-renames-databases
#
# 回滚（仅历史参考；greenfield 灾难恢复走 db-restore.sh）：
#   bash deploy/scripts/legacy/rebuild-db-v1.sh --rollback --state-file <状态文件> \
#     --i-understand-this-renames-databases
# =============================================================================
#
# 状态文件（0600，不含密码）：DB_REBUILD_PHASE / NEW_DB / OLD_DB / STAMP / RELEASE_ID / 时间。
# 默认位置 ${APP_ROOT}/backups/db-rebuild-v1.state；deploy-release.sh 会传本次 release 备份目录里的路径。
#
# 安全约束：
#   - 目标库已是 v1 时直接 no-op（后续发布不停服、不改库）；
#   - 非受管非空库 / 版本表与结构不一致的脏库 / 旧库名已存在 → 拒绝，不猜、不覆盖；
#   - 迁移失败自动恢复：已改名时把新库改名保留现场并把旧库改回原名；服务保持停止，由发布脚本回滚；
#   - psql 由 preflight 保证存在（本脚本不装依赖）；库名严格校验为安全标识符。
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scripts_dir="$(cd "${script_dir}/.." && pwd)"
# shellcheck source=lib.sh
source "${scripts_dir}/lib.sh"

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/legacy/rebuild-db-v1.sh --dry-run
      bash deploy/scripts/legacy/rebuild-db-v1.sh --i-understand-this-renames-databases [--yes]
      bash deploy/scripts/legacy/rebuild-db-v1.sh --rollback [--yes] [--state-file PATH] \
        --i-understand-this-renames-databases

  --dry-run         只打印当前库状态、将执行的步骤与失败恢复方式，不做任何修改
  --yes             跳过确认词（自动化用；deploy-release.sh 正常发布仍会要求人工确认）
  --rollback        把库名切回旧库（仅历史参考；greenfield 灾难恢复走 db-restore.sh）
  --i-understand-this-renames-databases
                    LEGACY 安全门：确认知道本脚本会执行库名操作（发布链禁止使用）
  --state-file PATH 状态文件路径（默认 ${APP_ROOT}/backups/db-rebuild-v1.state）
  -h, --help        显示本帮助

确认词：升级为 REBUILD-V1，回滚为 ROLLBACK-V1。
USAGE
}

dry_run=0
assume_yes=0
rollback=0
acknowledge_rename=0
state_file=""

while (( $# > 0 )); do
  case "$1" in
    --dry-run) dry_run=1; shift ;;
    --yes) assume_yes=1; shift ;;
    --rollback) rollback=1; shift ;;
    --i-understand-this-renames-databases) acknowledge_rename=1; shift ;;
    --state-file)
      if [[ $# -lt 2 || -z "$2" ]]; then
        echo "ERROR: --state-file 需要文件路径" >&2
        exit 2
      fi
      state_file="$2"
      shift 2
      ;;
    -h | --help) usage; exit 0 ;;
    *)
      echo "ERROR: 未知参数 $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

# 安全门：本脚本会改库名；非 dry-run 必须显式确认（发布链永远不来这里）。
if (( dry_run == 0 && acknowledge_rename == 0 )); then
  echo "ERROR: legacy 脚本不得用于发布链；确需人工排查请加 --i-understand-this-renames-databases" >&2
  echo "greenfield 迁移请用 deploy/scripts/migrate-db.sh；一次性切换用 deploy/scripts/legacy/cutover-v1-to-greenfield.sh" >&2
  exit 2
fi

load_env

NEW_DB="${POSTGRES_DB:-algo}"
OLD_DB="${NEW_DB}_pre_v1"
STAMP="$(date '+%Y%m%d%H%M%S')"
if [[ -z "${state_file}" && -n "${DB_REBUILD_STATE_FILE:-}" ]]; then
  state_file="${DB_REBUILD_STATE_FILE}"
fi
state_file="${state_file:-${APP_ROOT}/backups/db-rebuild-v1.state}"
RELEASE_ID="${DB_REBUILD_RELEASE_ID:-manual-${STAMP}}"

require_safe_db_identifier "${NEW_DB}" "POSTGRES_DB"
require_safe_db_identifier "${OLD_DB}" "旧库名"
require_command psql
require_command mktemp

# ---------------------------------------------------------------- 库状态探测
# TODO(W0-07): 以下口径原出自旧 app/common/data/migrate/schema.go 的 CheckV1Schema（该文件已随
# 清场删除；现由 cmd/server migrate 的 goose 版本表判定）：
#   goose_db_version 恰 2 行 = (0,true) 哨兵 + (1,true) 基线；且 v1 结构签名成立。
# 旧库 1..11 的 version=1 与 v1 同号，所以这里必须同时看版本 + 签名（A4 复核建议 3）。
# 本脚本的探测/复核逻辑重写归 W1-B27，先只加注释、不改行为。
signature_sql="
SELECT (
  to_regclass('public.contest_calendar') IS NOT NULL
  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id')
  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id_10')
  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'classes' AND column_name = 'term')
  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'submit_logs' AND column_name = 'problem_name')
  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'submit_logs' AND column_name = 'problem')
  AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'user_solved_problems' AND column_name = 'first_ac_time')
  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'user_solved_problems' AND column_name = 'first_ac_at')
  AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'system_configs' AND column_name = 'id')
)"

db_exists() {
  local db="$1"
  [[ "$(psql_admin_query "SELECT count(*) FROM pg_database WHERE datname = '${db}'")" == "1" ]]
}

terminate_connections() {
  local db="$1"
  psql_admin_query "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}' AND pid <> pg_backend_pid()" >/dev/null
}

# probe_db_state <db>：输出 absent|empty|managed_empty|v1|old|dirty|unmanaged_nonempty
probe_db_state() {
  local db="$1"
  local has_goose tables applied_nonzero total max_version v1_rows signature
  if ! db_exists "${db}"; then
    echo "absent"
    return 0
  fi
  has_goose="$(psql_db_query "${db}" "SELECT to_regclass('public.goose_db_version') IS NOT NULL")"
  tables="$(psql_db_query "${db}" "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' AND table_name <> 'goose_db_version'")"
  if [[ "${has_goose}" != "t" ]]; then
    if [[ "${tables}" == "0" ]]; then
      echo "empty"
    else
      echo "unmanaged_nonempty"
    fi
    return 0
  fi
  applied_nonzero="$(psql_db_query "${db}" "SELECT count(*) FROM goose_db_version WHERE is_applied AND version_id <> 0")"
  total="$(psql_db_query "${db}" "SELECT count(*) FROM goose_db_version")"
  max_version="$(psql_db_query "${db}" "SELECT coalesce(max(version_id), -1) FROM goose_db_version")"
  v1_rows="$(psql_db_query "${db}" "SELECT count(*) FROM goose_db_version WHERE is_applied AND version_id = 1")"
  if [[ "${applied_nonzero}" == "0" ]]; then
    if [[ "${tables}" == "0" ]]; then
      echo "managed_empty"
    else
      echo "dirty"
    fi
    return 0
  fi
  signature="$(psql_db_query "${db}" "${signature_sql}")"
  if [[ "${applied_nonzero}" == "1" && "${max_version}" == "1" && "${total}" == "2" && "${v1_rows}" == "1" && "${signature}" == "t" ]]; then
    echo "v1"
  else
    echo "old"
  fi
}

describe_db_state() {
  case "$1" in
    absent) echo "数据库不存在" ;;
    empty) echo "空库（public schema 无表）" ;;
    managed_empty) echo "受管空库（goose 只有 0 哨兵，无业务表）" ;;
    v1) echo "已是 v1 基线" ;;
    old) echo "旧库/非 v1 结构（需要改名重建）" ;;
    dirty) echo "脏库（版本表只有 0 哨兵但已有业务表）" ;;
    unmanaged_nonempty) echo "非受管非空库（有表但无 goose 版本表）" ;;
    *) echo "未知状态（$1）" ;;
  esac
}

service_active_state() {
  if command -v systemctl >/dev/null 2>&1; then
    systemctl is-active jufe-algo.service 2>/dev/null || true
  else
    echo "unknown"
  fi
}

# ---------------------------------------------------------------- 状态文件
state_value() {
  local key="$1"
  grep -E "^${key}=" "${state_file}" 2>/dev/null | head -n 1 | cut -d= -f2- || true
}

write_state_file() {
  local phase="$1"
  local extra_key="$2"
  local extra_value="$3"
  local tmp
  mkdir -p "$(dirname "${state_file}")"
  tmp="$(mktemp)"
  chmod 0600 "${tmp}"
  {
    echo "DB_REBUILD_PHASE=${phase}"
    echo "DB_REBUILD_NEW_DB=${NEW_DB}"
    echo "DB_REBUILD_OLD_DB=${OLD_DB}"
    echo "DB_REBUILD_STAMP=${STAMP}"
    echo "DB_REBUILD_RELEASE_ID=${RELEASE_ID}"
    echo "DB_REBUILD_AT=$(date '+%Y-%m-%dT%H:%M:%S%z')"
    if [[ -n "${extra_key}" ]]; then
      echo "${extra_key}=${extra_value}"
    fi
  } >"${tmp}"
  mv -f "${tmp}" "${state_file}"
  chmod 0600 "${state_file}"
}

# ---------------------------------------------------------------- 计划输出
print_plan() {
  local db_state="$1"
  local legacy_exists="$2"
  local legacy_text="否"
  if [[ "${legacy_exists}" == "1" ]]; then
    legacy_text="是"
  fi
  echo ""
  local db_line="数据库: ${POSTGRES_USER}@${POSTGRES_HOST}:${POSTGRES_PORT}/${POSTGRES_DB}"
  if [[ "${db_state}" == "v1" ]]; then
    echo ""
    echo "=== v1 发布迁移库重建计划（no-op）==="
    echo "${db_line}"
    echo "目标库: ${NEW_DB}（已是 v1 基线：goose 恰 2 行、max(version_id)=1、v1 结构签名通过）"
    echo "结论：不停服、不改库、不迁移；直接继续发布。"
    echo ""
    return 0
  fi
  echo "=== v1 发布迁移库重建计划 ==="
  echo "${db_line}"
  echo "目标库: ${NEW_DB}（当前状态：$(describe_db_state "${db_state}")）"
  echo "旧库名: ${OLD_DB}（已存在：${legacy_text}）"
  echo "服务: jufe-algo.service 当前 $(service_active_state)"
  echo "将执行步骤："
  echo "  1) 编译临时迁移二进制 bin/jufe-algo.migrate-${STAMP} 并渲染配置（不停服）"
  echo "  2) systemctl stop jufe-algo.service（只有在运行中才停）"
  case "${db_state}" in
    old)
      echo "  3) ALTER DATABASE ${NEW_DB} RENAME TO ${OLD_DB}（旧库整库保留，不备份、不导数据、不回灌）"
      echo "  4) CREATE DATABASE ${NEW_DB}（新建同名空库）"
      ;;
    absent)
      echo "  3) CREATE DATABASE ${NEW_DB}（目标库不存在，直接新建空库）"
      ;;
    *)
      echo "  3) 目标库不存在/为空：不执行改名，直接在现有空库上迁移"
      ;;
  esac
  echo "  5) bin/jufe-algo.migrate-${STAMP} migrate（一次性建 36 表 v1 基线）"
  echo "  6) psql 复核：goose_db_version 恰 2 行(0,1)、max(version_id)=1、v1 结构签名通过"
  echo "  7) 写状态文件 ${state_file}（0600，不含密码）；服务保持停止，由发布脚本启动新 release"
  echo "失败自动恢复："
  echo "  - 已改名时：未完成的新库改名为 ${NEW_DB}_failed_v1_${STAMP} 保留现场，${OLD_DB} 改回 ${NEW_DB}；不删除任何库"
  echo "  - 未改名时：不删除任何库，只报告失败；服务保持停止"
  echo "回滚（deploy-release 自动钩子 / 手工）："
  echo "  bash deploy/scripts/rebuild-db-v1.sh --rollback --state-file ${state_file}"
  echo "no-op：目标库已是 v1 时不停服、不改库，直接退出 0"
  echo ""
}

# ---------------------------------------------------------------- 回滚
run_rollback() {
  local phase new_db old_db stamp release_id preserved_db preserved_stamp
  local renamed_back=0
  local new_exists=0 old_exists=0
  if [[ ! -f "${state_file}" ]]; then
    echo "ERROR: 状态文件不存在：${state_file}；拒绝猜测，未改动任何数据库。" >&2
    exit 1
  fi
  phase="$(state_value DB_REBUILD_PHASE)"
  new_db="$(state_value DB_REBUILD_NEW_DB)"
  old_db="$(state_value DB_REBUILD_OLD_DB)"
  stamp="$(state_value DB_REBUILD_STAMP)"
  release_id="$(state_value DB_REBUILD_RELEASE_ID)"
  if [[ -z "${new_db}" || -z "${old_db}" ]]; then
    echo "ERROR: 状态文件缺少 NEW_DB/OLD_DB：${state_file}；拒绝猜测，未改动任何数据库。" >&2
    exit 1
  fi
  require_safe_db_identifier "${new_db}" "状态文件里的 NEW_DB"
  require_safe_db_identifier "${old_db}" "状态文件里的 OLD_DB"
  if [[ "${new_db}" != "${NEW_DB}" ]]; then
    echo "ERROR: 状态文件 NEW_DB=${new_db} 与当前 POSTGRES_DB=${NEW_DB} 不一致；拒绝回滚，未改动任何数据库。" >&2
    exit 1
  fi
  case "${phase}" in
    rolled_back)
      echo "OK: 状态文件显示已经回滚过（${state_file}），不重复改库。"
      exit 0
      ;;
    done) ;;
    *)
      echo "ERROR: 状态文件 PHASE='${phase}' 不是 done/rolled_back；状态不明，拒绝回滚，未改动任何数据库。" >&2
      exit 1
      ;;
  esac

  if db_exists "${new_db}"; then
    new_exists=1
  fi
  if db_exists "${old_db}"; then
    old_exists=1
  fi
  if (( new_exists == 0 || old_exists == 0 )); then
    echo "ERROR: 状态不明：期望 ${new_db} 与 ${old_db} 都存在，实际 new_exists=${new_exists} old_exists=${old_exists}。" >&2
    echo "拒绝回滚，未改动任何数据库；请人工核对 DEPLOYMENT.md 回滚步骤。" >&2
    exit 1
  fi

  # 回滚后继续沿用升级时的 STAMP/RELEASE_ID，保证状态文件可追溯到同一次发布。
  if [[ -n "${stamp}" ]]; then
    STAMP="${stamp}"
  fi
  if [[ -n "${release_id}" ]]; then
    RELEASE_ID="${release_id}"
  fi
  preserved_stamp="${STAMP}"
  preserved_db="${new_db}_v1_${preserved_stamp}"
  if db_exists "${preserved_db}"; then
    preserved_db="${preserved_db}_${STAMP}"
  fi

  if (( dry_run == 1 )); then
    echo ""
    echo "=== v1 发布迁移回滚计划（dry-run）==="
    echo "状态文件: ${state_file}"
    echo "将执行步骤："
    echo "  1) 停服（如 jufe-algo.service 在运行）"
    echo "  2) ALTER DATABASE ${new_db} RENAME TO ${preserved_db}（保留 v1 新库现场）"
    echo "  3) ALTER DATABASE ${old_db} RENAME TO ${new_db}（旧库切回原名）"
    echo "  4) 状态文件标记为 rolled_back（再次 --rollback 幂等退出 0）"
    echo "失败恢复：若旧库改名失败，把保留库改回 ${new_db}；不删除任何数据库"
    echo ""
    echo "DRY-RUN：未做任何修改。"
    exit 0
  fi

  if (( assume_yes == 0 )); then
    read -r -p "输入 ROLLBACK-V1 确认把库名切回旧库（其他任何输入取消）: " confirm_text || confirm_text=""
    if [[ "${confirm_text}" != "ROLLBACK-V1" ]]; then
      echo "已取消，未做任何修改。"
      exit 1
    fi
  fi

  # shellcheck disable=SC2329 # 通过 trap 间接调用，shellcheck 看不到直接调用点
  rollback_on_error() {
    local status=$?
    trap - ERR
    set +e
    echo "" >&2
    echo "!!!!!! rebuild-db-v1 --rollback 失败（status=${status}） !!!!!!" >&2
    if [[ "${renamed_back}" == "1" ]] && db_exists "${preserved_db}" && ! db_exists "${new_db}"; then
      if psql_admin_query "ALTER DATABASE \"${preserved_db}\" RENAME TO \"${new_db}\"" >/dev/null; then
        echo "  已把保留库 ${preserved_db} 改回 ${new_db}（保持回滚前状态）" >&2
      else
        echo "  WARN: 自动恢复失败，请人工处理（见 DEPLOYMENT.md 回滚步骤）" >&2
      fi
    fi
    echo "  服务保持停止；库名可能处于中间状态，请人工核对后重试。" >&2
    exit "${status}"
  }
  trap rollback_on_error ERR

  if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet jufe-algo.service 2>/dev/null; then
    echo "Stopping jufe-algo.service..."
    run_sudo systemctl stop jufe-algo.service
  fi
  terminate_connections "${new_db}"
  terminate_connections "${old_db}"

  echo "Renaming ${new_db} -> ${preserved_db}（保留 v1 新库现场）..."
  psql_admin_query "ALTER DATABASE \"${new_db}\" RENAME TO \"${preserved_db}\"" >/dev/null
  renamed_back=1
  echo "Renaming ${old_db} -> ${new_db}（旧库切回原名）..."
  psql_admin_query "ALTER DATABASE \"${old_db}\" RENAME TO \"${new_db}\"" >/dev/null

  write_state_file "rolled_back" "DB_REBUILD_PRESERVED_DB" "${preserved_db}"
  trap - ERR
  echo ""
  echo "OK: 数据库已切回旧库 ${new_db}（v1 新库保留为 ${preserved_db}）。"
  echo "下一步：回退上一 release 并启动服务；deploy-release.sh 回滚会自动完成。"
  echo "手工回滚见 DEPLOYMENT.md「v1 上线 / 回滚」。"
}

# ---------------------------------------------------------------- 主流程
# 回滚分支先于库状态探测：库里状态不明（脏库/半改名）时也必须能按状态文件回滚，
# 不能被下面「拒绝自动重建」的前置检查挡住。
if (( rollback == 1 )); then
  run_rollback
  exit 0
fi

db_state="$(probe_db_state "${NEW_DB}")"
legacy_exists=0
if db_exists "${OLD_DB}"; then
  legacy_exists=1
fi

case "${db_state}" in
  v1) plan="noop" ;;
  absent | empty | managed_empty) plan="create" ;;
  old)
    echo "ERROR: 目标库 ${NEW_DB} 是旧结构/非 v1；本 legacy 脚本已禁止改名重建。" >&2
    echo "请改用一次性切换脚本（保留旧库，不原地改名）：" >&2
    echo "  bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm ${NEW_DB} --dry-run" >&2
    echo "  bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm ${NEW_DB}" >&2
    exit 1
    ;;
  dirty)
    echo "ERROR: 目标库 ${NEW_DB} 是脏库（goose 版本表只有 0 哨兵但已有业务表），版本记录与结构不一致。" >&2
    echo "拒绝自动重建；请按 DEPLOYMENT.md 人工确认数据价值后处理。" >&2
    exit 1
    ;;
  unmanaged_nonempty)
    echo "ERROR: 目标库 ${NEW_DB} 非空且没有 goose_db_version（非受管库），拒绝自动重建。" >&2
    echo "请人工确认后先改名/清理，再按 DEPLOYMENT.md 执行。" >&2
    exit 1
    ;;
  *)
    echo "ERROR: 无法识别目标库 ${NEW_DB} 的状态 '${db_state}'，拒绝继续。" >&2
    exit 1
    ;;
esac

if [[ "${plan}" != "noop" && "${legacy_exists}" == "1" ]]; then
  echo "ERROR: 旧库名 ${OLD_DB} 已存在，无法安全改名重建。" >&2
  echo "请先人工确认该库（可能是上次失败保留的现场），处理后再发布。" >&2
  exit 1
fi

print_plan "${db_state}" "${legacy_exists}"

if [[ "${plan}" == "noop" ]]; then
  echo "OK: ${NEW_DB} 已是 v1 基线（goose 恰 2 行、max(version_id)=1、v1 结构签名通过），无需重建；继续发布。"
  exit 0
fi

if (( dry_run == 1 )); then
  echo "DRY-RUN：未做任何修改。去掉 --dry-run 并输入 REBUILD-V1 后才会停服、改库、迁移。"
  exit 0
fi

if (( assume_yes == 0 )); then
  read -r -p "输入 REBUILD-V1 确认执行（其他任何输入取消）: " confirm_text || confirm_text=""
  if [[ "${confirm_text}" != "REBUILD-V1" ]]; then
    echo "已取消，未做任何修改。"
    exit 1
  fi
fi

require_command go
migrate_bin="${APP_ROOT}/bin/jufe-algo.migrate-${STAMP}"
cleanup_migrate_binary() {
  if [[ -n "${migrate_bin:-}" && -f "${migrate_bin}" ]]; then
    rm -f "${migrate_bin}" || true
  fi
}
trap cleanup_migrate_binary EXIT

mkdir -p "${APP_ROOT}/bin"
echo "Building temporary migration binary: ${migrate_bin}"
(
  cd "${repo_dir}"
  go build -o "${migrate_bin}" ./cmd/server
)
echo "Rendering conf/.env for migrate..."
bash "${scripts_dir}/render-env.sh"
load_conf_env

service_stopped=0
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet jufe-algo.service 2>/dev/null; then
  echo "Stopping jufe-algo.service..."
  run_sudo systemctl stop jufe-algo.service
  service_stopped=1
fi
echo "Service stopped=${service_stopped}（手工执行时失败后服务保持停止，发布脚本会负责回滚重启）"

renamed=0
restore_on_error() {
  local status=$?
  local failed_db
  trap - ERR
  set +e
  cleanup_migrate_binary
  echo "" >&2
  echo "!!!!!! rebuild-db-v1 失败（status=${status}），开始恢复数据库 !!!!!!" >&2
  if [[ "${renamed}" == "1" ]]; then
    terminate_connections "${NEW_DB}" || true
    terminate_connections "${OLD_DB}" || true
    failed_db="${NEW_DB}_failed_v1_${STAMP}"
    if db_exists "${NEW_DB}"; then
      if db_exists "${failed_db}"; then
        failed_db="${failed_db}_${STAMP}"
      fi
      if psql_admin_query "ALTER DATABASE \"${NEW_DB}\" RENAME TO \"${failed_db}\"" >/dev/null; then
        echo "  已把未完成的新库改名为 ${failed_db}（保留现场，可人工检查后 DROP）" >&2
      else
        echo "  WARN: 新库改名失败，请人工处理（见 DEPLOYMENT.md）" >&2
      fi
    fi
    if db_exists "${OLD_DB}"; then
      if psql_admin_query "ALTER DATABASE \"${OLD_DB}\" RENAME TO \"${NEW_DB}\"" >/dev/null; then
        echo "  已把旧库 ${OLD_DB} 改回 ${NEW_DB}" >&2
      else
        echo "  WARN: 旧库改回失败；请人工执行 ALTER DATABASE ${OLD_DB} RENAME TO ${NEW_DB}" >&2
      fi
    fi
  else
    echo "  未执行库改名：不删除任何数据库；若新建的 ${NEW_DB} 是空库，可人工确认后 DROP 再重试" >&2
  fi
  echo "  服务保持停止（发布脚本会回滚上一 release；手工场景请核对后启动服务）。" >&2
  exit "${status}"
}
trap restore_on_error ERR

if [[ "${plan}" == "rename_create" ]]; then
  terminate_connections "${NEW_DB}"
  echo "Renaming ${NEW_DB} -> ${OLD_DB}（旧库整库保留）..."
  psql_admin_query "ALTER DATABASE \"${NEW_DB}\" RENAME TO \"${OLD_DB}\"" >/dev/null
  renamed=1
fi
if ! db_exists "${NEW_DB}"; then
  echo "Creating empty database ${NEW_DB}..."
  psql_admin_query "CREATE DATABASE \"${NEW_DB}\"" >/dev/null
fi

echo "Running one-time publish migration（migrate 子命令，失败则中止）..."
# greenfield CLI：migrate 是子命令（env 驱动）；始终显式传 -migrations，不依赖 cwd。
"${migrate_bin}" migrate -migrations "${repo_dir}/migrations"

final_state="$(probe_db_state "${NEW_DB}")"
if [[ "${final_state}" != "v1" ]]; then
  echo "ERROR: 迁移命令退出码为 0，但迁移后库状态为 ${final_state}（期望 v1），拒绝继续。" >&2
  false
fi

if [[ "${renamed}" == "1" ]]; then
  write_state_file "done" "" ""
  echo "State file written: ${state_file}（0600，不含密码；rollback 依赖它）"
else
  echo "未执行库改名（目标库此前不存在/为空），无需 rollback 状态文件。"
fi

trap - ERR
cleanup_migrate_binary
echo ""
echo "OK: ${NEW_DB} 已重建为 v1 基线（36 表）。"
if [[ "${renamed}" == "1" ]]; then
  echo "旧库保留：${OLD_DB}（回滚=把库名切回 + 回退上一 release）"
  echo "回滚命令：bash deploy/scripts/rebuild-db-v1.sh --rollback --state-file ${state_file}"
fi
echo "服务当前保持停止；deploy-backend.sh 会安装新二进制并启动服务。"