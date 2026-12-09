#!/usr/bin/env bash
# backup-db.sh — PostgreSQL 单库逻辑备份（greenfield）
#
# 产出：${DB_BACKUP_DIR}/db-<时间戳>.tar.gz
#   ├── algo.dump          pg_dump --format=custom --no-owner --no-privileges
#   ├── SHA256SUMS         dump 校验
#   └── FINGERPRINTS.tsv   表级 count(*) + 内容指纹（sum(hashtextextended(row::text,0))）
# 「latest」软链指向最新归档。恢复与指纹比对见 deploy/scripts/db-restore.sh（W7-06）。
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

require_command find
require_command sha256sum
require_command stat
require_command tar
require_command gzip

DB_BACKUP_DIR="${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}"
DB_BACKUP_RETENTION_DAYS="${DB_BACKUP_RETENTION_DAYS:-7}"
DB_BACKUP_KEEP_RECENT="${DB_BACKUP_KEEP_RECENT:-5}"

# 3 批（OPS-04）：保留策略收紧为「最近 5 份 / 7 天」，并压缩归档。
# 服务器旧 .env 里仍是 14/30，这里按上限收敛，避免必须手工改服务器 .env。
DB_BACKUP_RETENTION_DAYS_MAX=7
DB_BACKUP_KEEP_RECENT_MAX=5
if [[ "${DB_BACKUP_KEEP_RECENT}" =~ ^[0-9]+$ ]] && (( DB_BACKUP_KEEP_RECENT > 0 )); then
  if (( DB_BACKUP_KEEP_RECENT > DB_BACKUP_KEEP_RECENT_MAX )); then
    echo "WARN: DB_BACKUP_KEEP_RECENT=${DB_BACKUP_KEEP_RECENT} > ${DB_BACKUP_KEEP_RECENT_MAX}; clamping to ${DB_BACKUP_KEEP_RECENT_MAX} (3 批保留收紧)"
    DB_BACKUP_KEEP_RECENT="${DB_BACKUP_KEEP_RECENT_MAX}"
  fi
else
  echo "DB_BACKUP_KEEP_RECENT must be a positive integer"
  exit 1
fi
if [[ "${DB_BACKUP_RETENTION_DAYS}" =~ ^[0-9]+$ ]]; then
  if (( DB_BACKUP_RETENTION_DAYS > DB_BACKUP_RETENTION_DAYS_MAX )); then
    echo "WARN: DB_BACKUP_RETENTION_DAYS=${DB_BACKUP_RETENTION_DAYS} > ${DB_BACKUP_RETENTION_DAYS_MAX}; clamping to ${DB_BACKUP_RETENTION_DAYS_MAX} (3 批保留收紧)"
    DB_BACKUP_RETENTION_DAYS="${DB_BACKUP_RETENTION_DAYS_MAX}"
  fi
else
  echo "DB_BACKUP_RETENTION_DAYS must be a non-negative integer"
  exit 1
fi

# OSS 上传是可选占位钩子：只有配置 OSS_BUCKET 时才尝试；
# 凭据由 ossutil 自身配置（~/.ossutilconfig）提供，严禁写进 deploy/.env 或日志。
OSS_BUCKET="${OSS_BUCKET:-}"
OSS_PREFIX="${OSS_PREFIX:-algo-db}"
OSS_ENDPOINT="${OSS_ENDPOINT:-}"

# 3 批（OPS-04）：只备份单库（POSTGRES_DB 缺省 algo）；旧库 algo_user/algo_core_data
# 为空库、仅回滚 pre-1a 时才需要，不纳入日常备份。
dump_db="${POSTGRES_DB:-algo}"

timestamp="$(date +%Y%m%d%H%M%S)"
backup_dir="${DB_BACKUP_DIR}/db-${timestamp}"
archive_file="${DB_BACKUP_DIR}/db-${timestamp}.tar.gz"

umask 077
mkdir -p "${backup_dir}"

use_postgres_container=false
if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-postgres'; then
  use_postgres_container=true
fi

# 0600 临时 .pgpass：密码只经文件传给 libpq，不出现在 docker exec / psql 的命令行参数里
# （替代旧的 `docker exec -e PGPASSWORD`）。host/port/db 用通配，容器内与宿主机连接都能匹配。
pgpass_file="$(mktemp)"
chmod 0600 "${pgpass_file}"
container_pgpass="/tmp/wust-algo-db-backup.pgpass"
container_pgpass_ready=0

pgpass_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/:/\\:/g'
}

cleanup() {
  rm -f "${pgpass_file}"
  if [[ "${container_pgpass_ready}" == "1" ]]; then
    docker exec wust-algo-postgres rm -f "${container_pgpass}" >/dev/null 2>&1 || true
  fi
  return 0
}
trap cleanup EXIT

printf '*:*:*:%s:%s\n' "$(pgpass_escape "${POSTGRES_USER}")" "$(pgpass_escape "${POSTGRES_PASSWORD}")" > "${pgpass_file}"

if [[ "${use_postgres_container}" == "true" ]]; then
  echo "Backing up ${dump_db} from PostgreSQL container (0600 temporary .pgpass via stdin)..."
  # 密码只经 stdin 写入容器内 0600 临时文件，命令行里只有路径。
  docker exec -i wust-algo-postgres sh -c "umask 077 && cat > ${container_pgpass}" < "${pgpass_file}"
  container_pgpass_ready=1
else
  echo "Backing up ${dump_db} from ${POSTGRES_HOST}:${POSTGRES_PORT} (host pg_dump/pg_restore + .pgpass)..."
  require_command pg_dump
  require_command pg_restore
  # 指纹查询走宿主机 psql（容器模式用容器内 psql）。
  require_command psql
fi

dump_file="${backup_dir}/${dump_db}.dump"
echo "Dumping ${dump_db}..."
if [[ "${use_postgres_container}" == "true" ]]; then
  docker exec wust-algo-postgres env PGPASSFILE="${container_pgpass}" pg_dump \
    -U "${POSTGRES_USER}" \
    --format=custom \
    --no-owner \
    --no-privileges \
    -d "${dump_db}" > "${dump_file}"
  docker exec -i wust-algo-postgres pg_restore --list < "${dump_file}" >/dev/null
else
  PGPASSFILE="${pgpass_file}" pg_dump \
    -h "${POSTGRES_HOST}" \
    -p "${POSTGRES_PORT}" \
    -U "${POSTGRES_USER}" \
    --format=custom \
    --no-owner \
    --no-privileges \
    -d "${dump_db}" \
    -f "${dump_file}"
  PGPASSFILE="${pgpass_file}" pg_restore --list "${dump_file}" >/dev/null
fi

if [[ ! -s "${dump_file}" ]]; then
  echo "ERROR: dump file is empty: ${dump_file}" >&2
  exit 1
fi
sha256sum "${dump_file}" > "${backup_dir}/SHA256SUMS"

# 表级 count + 内容指纹（W7-F09 / W7-06）：备份内容的「可复算」基线。
# db-restore.sh 恢复后重算同一 SQL 并逐行 diff；不一致即判定恢复不可用。
# 说明：先 dump 后指纹，备份窗口内的写入可能造成极小偏差；生产备份安排在低峰执行。
echo "Recording table-level counts and content fingerprints..."
fingerprints_file="${backup_dir}/FINGERPRINTS.tsv"
{
  echo 'table_name|row_count|fingerprint'
  # PGTZ=UTC：timestamptz 的 t::text 与会话时区无关，恢复库在不同时区也能比对。
  if [[ "${use_postgres_container}" == "true" ]]; then
    docker exec wust-algo-postgres env PGPASSFILE="${container_pgpass}" PGTZ=UTC psql \
      -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER}" -d "${dump_db}" -tA \
      -c "$(db_fingerprint_sql)"
  else
    PGTZ=UTC PGPASSFILE="${pgpass_file}" psql \
      -X -v ON_ERROR_STOP=1 \
      -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" \
      -d "${dump_db}" -tA -c "$(db_fingerprint_sql)"
  fi
} > "${fingerprints_file}"
if [[ "$(wc -l < "${fingerprints_file}")" -le 1 ]]; then
  echo "ERROR: fingerprints file contains no table rows: ${fingerprints_file}" >&2
  exit 1
fi
echo "Fingerprints: ${fingerprints_file} ($(( $(wc -l < "${fingerprints_file}") - 1 )) table(s))"

# 压缩归档：一个 db-<时间戳>.tar.gz 对应一次备份，方便保留清理与后续 OSS 单对象上传。
echo "Compressing database backup: ${archive_file}"
rm -f "${pgpass_file}"
tar -czf "${archive_file}" -C "${DB_BACKUP_DIR}" "db-${timestamp}"
tar -tzf "${archive_file}" >/dev/null
rm -rf -- "${backup_dir}"
ln -sfn "${archive_file}" "${DB_BACKUP_DIR}/latest"

if [[ -n "${OSS_BUCKET}" ]]; then
  if command -v ossutil >/dev/null 2>&1; then
    oss_args=(cp -f "${archive_file}" "oss://${OSS_BUCKET}/${OSS_PREFIX}/$(basename "${archive_file}")")
    if [[ -n "${OSS_ENDPOINT}" ]]; then
      oss_args+=(-e "${OSS_ENDPOINT}")
    fi
    echo "Uploading backup to oss://${OSS_BUCKET}/${OSS_PREFIX}/ ..."
    if ossutil "${oss_args[@]}"; then
      echo "OSS upload finished: oss://${OSS_BUCKET}/${OSS_PREFIX}/$(basename "${archive_file}")"
    else
      echo "WARN: OSS upload failed; local archive kept at ${archive_file}（本机备份不受影响）" >&2
    fi
  else
    echo "WARN: OSS_BUCKET is set but ossutil is not installed; skipping OSS upload (local archive kept)" >&2
  fi
else
  echo "OSS upload skipped: OSS_BUCKET not configured (local archive kept at ${archive_file})"
fi

# 保留策略：最近 N 份之外、且超过 RETENTION_DAYS 的备份删除（同时兼容旧的未压缩目录）。
mapfile -t backup_entries < <(find "${DB_BACKUP_DIR}" -mindepth 1 -maxdepth 1 \( -type d -o -type f \) -name 'db-*' -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)
now="$(date +%s)"
index=0
for entry in "${backup_entries[@]}"; do
  index=$((index + 1))
  if (( index <= DB_BACKUP_KEEP_RECENT )); then
    continue
  fi
  mtime="$(stat -c %Y "${entry}")"
  age_days=$(((now - mtime) / 86400))
  if (( age_days >= DB_BACKUP_RETENTION_DAYS )); then
    echo "Removing expired database backup: ${entry}"
    rm -rf -- "${entry}"
  fi
done

echo "Database backup finished: ${archive_file}"
