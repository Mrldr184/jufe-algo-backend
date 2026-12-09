#!/usr/bin/env bash
# =============================================================================
# cutover-v1-to-greenfield.sh — 一次性 v1 → greenfield 切换（人工窗口执行，LEGACY 目录）
#
# ⚠️ 本脚本**不属于发布链**：deploy-release.sh / deploy-backend.sh / systemd 永不调用它。
# greenfield 是空库基线，v1 旧库不能原地升级（goose version=1 同号）；本脚本只做一次：
#   1. 前置校验：旧库存在、<db>_pre_v1 不存在、旧库不是 greenfield、记录行数；
#   2. 创建运行账号（默认 jufe）与 /opt/jufe-algo 目录属主（Q6）；
#   3. 停 jufe-algo（若在跑）；
#   4. 旧库改名为 <db>_pre_v1（整库保留，不导出/不回灌/不删除）；
#   5. 新建同名空库；
#   6. render-env + 新二进制 migrate -migrations；
#   7. 打印 seed 与后续发布命令（不自动 seed、不自动启动服务）。
#
# 用法：
#   bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo --dry-run
#   bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo
#
# 失败语义：改名前失败 = 无副作用；改名后失败 = 旧库仍完整保留在 <db>_pre_v1，
# 脚本打印人工恢复建议，**不会自动改回库名**（避免二次误操作）。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scripts_dir="$(cd "${script_dir}/.." && pwd)"
# shellcheck source=lib.sh
source "${scripts_dir}/lib.sh"

load_env

db_name="${POSTGRES_DB:-algo}"
preserved_db="${db_name}_pre_v1"
app_user="${APP_USER:-jufe}"
app_root="${APP_ROOT:-/opt/jufe-algo}"
confirm=""
dry_run=0

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm <POSTGRES_DB> [--dry-run]

  --confirm NAME  必须与 POSTGRES_DB 完全一致（防手滑）
  --dry-run       只打印前置校验与将执行步骤，不改库/不建用户/不停服
  -h, --help      显示本帮助

前置：本脚本需 root 执行；旧库可连；<db>_pre_v1 不存在；旧库不是 greenfield。
USAGE
}

while (( $# > 0 )); do
  case "$1" in
    --confirm)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --confirm 需要库名" >&2; exit 2; }
      confirm="$2"; shift 2 ;;
    --dry-run) dry_run=1; shift ;;
    -h | --help) usage; exit 0 ;;
    *) echo "ERROR: 未知参数 $1" >&2; usage >&2; exit 2 ;;
  esac
done

fail() {
  echo "ERROR: $*" >&2
  exit 1
}

[[ -n "${confirm}" ]] || { usage >&2; fail "--confirm 必填"; }
[[ "${confirm}" == "${db_name}" ]] || fail "--confirm '${confirm}' 与 POSTGRES_DB '${db_name}' 不一致；拒绝执行"
require_safe_db_identifier "${db_name}" "POSTGRES_DB"
require_safe_db_identifier "${preserved_db}" "保留库名"

for cmd in psql go systemctl useradd chown; do
  require_command "${cmd}"
done
if [[ "${EUID}" -ne 0 ]]; then
  fail "需要 root 执行（创建运行账号、chown、systemctl stop）"
fi

if ! psql_admin_query "SELECT 1" >/dev/null 2>&1; then
  fail "无法连接 PostgreSQL ${POSTGRES_HOST}:${POSTGRES_PORT}"
fi
db_exists "${db_name}" || fail "旧库 ${db_name} 不存在；这是首次部署，不需要 cutover（直接跑 deploy-release.sh）"
if db_exists "${preserved_db}"; then
  fail "保留库 ${preserved_db} 已存在；请人工确认上次 cutover 结果，不要覆盖"
fi

is_greenfield="$(psql_db_query "${db_name}" "SELECT to_regclass('iam.users') IS NOT NULL")"
[[ "${is_greenfield}" != "t" ]] || fail "数据库 ${db_name} 已是 greenfield（iam.users 存在）；拒绝重复 cutover"

tables="$(count_user_tables "${db_name}")"
if [[ "${tables}" == "0" ]]; then
  fail "数据库 ${db_name} 为空（无业务表）；不需要 cutover，直接跑 deploy-release.sh 建基线"
fi

echo "=== v1 -> greenfield cutover 计划（dry-run=${dry_run}）==="
echo "database : ${POSTGRES_USER}@${POSTGRES_HOST}:${POSTGRES_PORT}/${db_name}"
echo "preserved: ${preserved_db}（整库保留，不导出/不回灌/不删除）"
echo "tables   : ${tables}（旧库现状）"
echo "app_user : ${app_user}（systemd User）"
echo "app_root : ${app_root}"
echo "steps    :"
echo "  1) 校验通过后停 jufe-algo.service（若在跑）"
echo "  2) 创建运行账号 ${app_user}（若不存在）并把 ${app_root} 交给它"
echo "  3) ALTER DATABASE ${db_name} RENAME TO ${preserved_db}"
echo "  4) CREATE DATABASE ${db_name}"
echo "  5) render-env.sh + bin/jufe-algo migrate -migrations ${repo_dir}/migrations"
echo "  6) 打印 seed 与 deploy-release.sh 命令（不自动 seed/不自动启动）"
echo ""

if (( dry_run == 1 )); then
  echo "DRY-RUN：未做任何修改。去掉 --dry-run 后才会执行。"
  exit 0
fi

if [[ ! -d "${app_root}/tracker" ]]; then
  echo "WARN: ${app_root}/tracker 不存在；请确认新仓库已 clone 到 ${app_root}/tracker（当前 repo=${repo_dir}）" >&2
fi

if systemctl is-active --quiet jufe-algo.service 2>/dev/null; then
  echo "Stopping jufe-algo.service..."
  systemctl stop jufe-algo.service
fi

if ! id -u "${app_user}" >/dev/null 2>&1; then
  echo "Creating service account ${app_user}..."
  useradd -m -s /bin/bash "${app_user}"
fi
if getent group docker >/dev/null 2>&1; then
  usermod -aG docker "${app_user}"
fi
mkdir -p "${app_root}"
chown -R "${app_user}:${app_user}" "${app_root}"

renamed=0
cutover_on_error() {
  local status=$?
  trap - ERR
  set +e
  echo "" >&2
  echo "!!!!!! cutover 失败（status=${status}） !!!!!!" >&2
  if (( renamed == 1 )); then
    echo "旧库已完整保留为 ${preserved_db}；新库 ${db_name} 可能为空或迁移到一半。" >&2
    echo "人工恢复建议（确认无误后再执行）：" >&2
    echo "  1) 停服：systemctl stop jufe-algo.service" >&2
    echo "  2) 如需回退：先停服，把当前 ${db_name} 改名保留，再把 ${preserved_db} 改回 ${db_name}（人工核对，脚本不自动改名）" >&2
    echo "  3) 修复后重跑本脚本或 deploy-release.sh" >&2
  else
    echo "尚未改名，旧库 ${db_name} 未受影响。" >&2
  fi
  exit "${status}"
}
trap cutover_on_error ERR

terminate_db_connections "${db_name}"
echo "Renaming ${db_name} -> ${preserved_db}（旧库整库保留）..."
psql_admin_query "ALTER DATABASE \"${db_name}\" RENAME TO \"${preserved_db}\"" >/dev/null
renamed=1

echo "Creating empty database ${db_name}..."
psql_admin_query "CREATE DATABASE \"${db_name}\"" >/dev/null

echo "Rendering runtime env..."
bash "${scripts_dir}/render-env.sh"

echo "Building binary and applying greenfield baseline..."
mkdir -p "${app_root}/bin"
(
  cd "${repo_dir}"
  go build -o "${app_root}/bin/jufe-algo" ./cmd/server
)
chown -R "${app_user}:${app_user}" "${app_root}/bin"

load_conf_env
"${app_root}/bin/jufe-algo" migrate -migrations "${repo_dir}/migrations"

trap - ERR
echo ""
echo "OK: cutover finished. 旧库保留为 ${preserved_db}（本学期结束前不要删除）。"
echo ""
echo "下一步（按顺序人工执行）："
echo "  1) 建初始管理员（密码读 conf/.env 的 BOOTSTRAP_ADMIN_PASSWORD）："
echo "     sudo -u ${app_user} bash -c 'set -a; . ${app_root}/conf/.env; set +a; ${app_root}/bin/jufe-algo seed'"
echo "  2) 发布并启动："
echo "     bash ${repo_dir}/deploy/scripts/preflight.sh"
echo "     bash ${repo_dir}/deploy/scripts/deploy-release.sh"
echo "  3) 保留库清理（到期后）："
echo "     bash ${repo_dir}/deploy/scripts/drop-preserved-db.sh --name ${preserved_db} --confirm ${preserved_db}"
