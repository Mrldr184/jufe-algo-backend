#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/db-restore.sh — 从 pg_dump 备份恢复到指定空库/新库（greenfield W7-06）
#
# 用法：
#   bash deploy/scripts/db-restore.sh --dump <algo.dump|db-*.tar.gz|db-*目录> \
#       [--target-db NAME] [--yes] [--allow-production] [--no-verify]
#
# 行为：
#   1. 支持裸 .dump、backup-db.sh 产出的 db-<时间戳>.tar.gz，或解包后的目录；
#   2. 校验 SHA256SUMS（同目录存在时）与 pg_restore --list 可读；
#   3. 目标库默认 <POSTGRES_DB>_restore_<时间戳>（新库）；目标库已存在且非空时
#      必须显式 --yes 才会 DROP+CREATE（生产库见下）；
#   4. pg_restore --single-transaction --exit-on-error --no-owner --no-privileges；
#   5. 同目录有 FINGERPRINTS.tsv（backup-db.sh 生成）时，恢复后逐表
#      「count(*) + 内容指纹」比对，不一致即失败。
#
# 生产库保护（禁止误覆盖）：
#   目标库等于生产库 POSTGRES_DB 时**硬拒绝**；本脚本永远只恢复到新库名，恢复并校验通过后
#   打印人工切换命令（先停服、二次确认后再 rename）。灾难恢复流程见 QUICKSTART §6。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

dump_arg=""
target_db=""
assume_yes=0
verify=1
workdir=""

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/db-restore.sh --dump <algo.dump|db-*.tar.gz|db-*目录>
        [--target-db NAME] [--yes] [--allow-production] [--no-verify]

  --dump PATH          备份文件/目录（必填）
  --target-db NAME     恢复到的目标库（默认 <POSTGRES_DB>_restore_<时间戳>）
  --yes                目标库非空时允许 DROP+CREATE（仅限非生产库；生产库硬拒绝）
  --no-verify          跳过 FINGERPRINTS.tsv 内容指纹比对
  -h, --help           显示本帮助
USAGE
}

while (( $# > 0 )); do
  case "$1" in
    --dump)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --dump 需要路径" >&2; exit 2; }
      dump_arg="$2"; shift 2 ;;
    --target-db)
      [[ $# -ge 2 && -n "$2" ]] || { echo "ERROR: --target-db 需要库名" >&2; exit 2; }
      target_db="$2"; shift 2 ;;
    --yes) assume_yes=1; shift ;;
    --no-verify) verify=0; shift ;;
    -h | --help) usage; exit 0 ;;
    *) echo "ERROR: 未知参数 $1" >&2; usage >&2; exit 2 ;;
  esac
done

fail() {
  echo "ERROR: $*" >&2
  exit 1
}

cleanup() {
  if [[ -n "${workdir}" && -d "${workdir}" ]]; then
    rm -rf -- "${workdir}"
  fi
}
trap cleanup EXIT

require_command psql
require_command pg_restore
require_command sha256sum
require_command find

[[ -n "${dump_arg}" ]] || { usage >&2; fail "--dump 必填"; }
[[ -e "${dump_arg}" ]] || fail "备份路径不存在：${dump_arg}"

# ---------------------------------------------------------------- 解析备份（目录 / tar.gz / .dump）
extract_archive() {
  local archive="$1"
  workdir="$(mktemp -d)"
  tar -xzf "${archive}" -C "${workdir}"
}

resolve_dump() {
  local candidate dir
  if [[ -d "${dump_arg}" ]]; then
    dir="${dump_arg}"
  elif [[ "${dump_arg}" == *.tar.gz ]]; then
    extract_archive "${dump_arg}"
    dir="${workdir}"
  elif [[ -f "${dump_arg}" ]]; then
    dir=""
  else
    fail "不支持的备份路径：${dump_arg}"
  fi

  if [[ -n "${dir}" ]]; then
    candidate="$(find "${dir}" -maxdepth 2 -type f -name '*.dump' | head -n 1)"
    [[ -n "${candidate}" ]] || fail "备份包里没有 *.dump：${dump_arg}"
    dump_path="${candidate}"
  else
    dump_path="${dump_arg}"
  fi
  dump_dir="$(cd "$(dirname "${dump_path}")" && pwd)"
}

dump_path=""
dump_dir=""
resolve_dump
fingerprint_file="${dump_dir}/FINGERPRINTS.tsv"
sums_file="${dump_dir}/SHA256SUMS"

# ---------------------------------------------------------------- 备份完整性校验
echo "Checking dump: ${dump_path}"
[[ -s "${dump_path}" ]] || fail "dump 文件为空：${dump_path}"

if [[ -f "${sums_file}" ]]; then
  expected_sum="$(awk 'NR==1{print $1}' "${sums_file}")"
  actual_sum="$(sha256sum "${dump_path}" | awk '{print $1}')"
  if [[ -z "${expected_sum}" ]]; then
    echo "WARN: ${sums_file} 为空，跳过 SHA256 校验" >&2
  elif [[ "${expected_sum}" != "${actual_sum}" ]]; then
    fail "SHA256 不匹配（期望 ${expected_sum}，实际 ${actual_sum}）；备份可能损坏"
  else
    echo "OK: SHA256 matches ${sums_file}"
  fi
else
  echo "WARN: 未找到 SHA256SUMS，跳过 SHA256 校验" >&2
fi

pg_restore --list "${dump_path}" >/dev/null || fail "pg_restore 无法读取 dump：${dump_path}"
echo "OK: pg_restore --list readable"

# ---------------------------------------------------------------- 目标库与安全护栏
prod_db="${POSTGRES_DB:-algo}"
if [[ -z "${target_db}" ]]; then
  target_db="${prod_db}_restore_$(date +%Y%m%d%H%M%S)"
fi
require_safe_db_identifier "${target_db}" "目标库名"
case "${target_db}" in
  postgres | template0 | template1) fail "拒绝恢复系统库：${target_db}" ;;
esac

if [[ "${target_db}" == "${prod_db}" ]]; then
  fail "拒绝恢复到生产库 ${prod_db}（误覆盖保护）。本脚本只恢复到新库名；校验通过后按输出的切换命令人工 rename。"
fi

if ! psql_admin_query "SELECT 1" >/dev/null 2>&1; then
  fail "无法连接 PostgreSQL ${POSTGRES_HOST}:${POSTGRES_PORT}"
fi

if db_exists "${target_db}"; then
  target_tables="$(count_user_tables "${target_db}")"
  if [[ "${target_tables}" != "0" ]]; then
    if (( assume_yes == 0 )); then
      fail "目标库 ${target_db} 非空（${target_tables} 张表），需显式 --yes 才会 DROP+CREATE"
    fi
    echo "Target ${target_db} is non-empty; dropping and recreating (explicit --yes)..."
    terminate_db_connections "${target_db}"
    psql_admin_query "DROP DATABASE \"${target_db}\"" >/dev/null
    psql_admin_query "CREATE DATABASE \"${target_db}\"" >/dev/null
  else
    echo "Target ${target_db} exists and is empty; restoring into it."
  fi
else
  echo "Creating target database ${target_db}..."
  psql_admin_query "CREATE DATABASE \"${target_db}\"" >/dev/null
fi

# ---------------------------------------------------------------- 恢复
echo "Restoring ${dump_path} -> ${target_db} ..."
PGPASSWORD="${POSTGRES_PASSWORD}" pg_restore \
  --single-transaction \
  --exit-on-error \
  --no-owner \
  --no-privileges \
  -h "${POSTGRES_HOST}" \
  -p "${POSTGRES_PORT}" \
  -U "${POSTGRES_USER}" \
  -d "${target_db}" \
  "${dump_path}"
echo "OK: restore finished"

# ---------------------------------------------------------------- 指纹校验（W7-06）
if (( verify == 1 )); then
  if [[ -f "${fingerprint_file}" ]]; then
    actual_file="$(mktemp)"
    {
      echo 'table_name|row_count|fingerprint'
      psql_db_query "${target_db}" "$(db_fingerprint_sql)"
    } >"${actual_file}"
    if diff -u "${fingerprint_file}" "${actual_file}"; then
      echo "OK: table-level count + content fingerprint matches ${fingerprint_file}"
    else
      rm -f "${actual_file}"
      fail "恢复库与备份的表级 count/指纹不一致（见上方 diff）；拒绝把该库当作可用备份"
    fi
    rm -f "${actual_file}"
  else
    echo "WARN: 未找到 ${fingerprint_file}，跳过内容指纹校验（备份可能来自旧版 backup-db.sh）" >&2
  fi
fi

echo ""
echo "Restore finished: ${target_db}"
echo ""
echo "版本核对：bash deploy/scripts/migrate-db.sh --check"
echo ""
echo "若这是灾难恢复（需替换生产库），人工确认后按下列顺序切换（本脚本不自动 rename）："
echo "  1) 停服：sudo systemctl stop jufe-algo.service"
restore_old_name="${prod_db}_pre_restore_$(date +%Y%m%d%H%M%S)"
echo "  2) 旧生产库改名保留：psql -d postgres -c 'ALTER DATABASE ${prod_db} RENAME TO ${restore_old_name}'"
echo "  3) 恢复库改名上线：psql -d postgres -c 'ALTER DATABASE ${target_db} RENAME TO ${prod_db}'"
echo "  4) 启动并验证：sudo systemctl start jufe-algo.service && curl -fsS http://127.0.0.1:8000/healthz"
echo ""
echo "若只是恢复演练：确认不是生产库后，在 psql -d postgres 执行 DROP DATABASE ${target_db}"
