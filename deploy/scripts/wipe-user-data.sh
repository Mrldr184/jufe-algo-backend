#!/usr/bin/env bash
# wipe-user-data.sh —— 二期上线停机窗口「清空用户体系数据」脚本（spec §13.2 / §15.2 / R24、R25）。
#
# 用途：在服务器上清空用户体系数据（账号/组织/团队/任务/文化/提交/比赛参与/插件授权/私信/会话），
# 为二期上线做一次性初始化；公告、比赛、系统配置、迁移版本表**保留**。
#
# 执行前提（顺序红线）：
#   1. 先停旧服务（避免清库期间写入）；
#   2. 先跑 deploy/scripts/backup-db.sh 并确认 dump 可读（本脚本只做「最近备份存在」提示，不代跑备份）；
#   3. 再跑本脚本；最后启动新版二进制（迁移 0007 会 DROP 旧 groups 表，顺序反了会外键失败）。
#
# 用法：
#   bash deploy/scripts/wipe-user-data.sh --dry-run   # 只打印将清空的表/行数/Redis 键数，不改任何数据
#   bash deploy/scripts/wipe-user-data.sh             # 交互输入 CONFIRM 后执行
#
# 安全约束：
#   - 数据库：TRUNCATE 清单内表（不 RESTART IDENTITY；用户 ID 序列继续递增，保留公告作者不撞号）；
#     脚本按 pg_tables 实际存在的表裁剪，兼容「旧库结构（goose=6，尚无 classes/teams/tasks/culture）」；
#   - Redis：只对会话/统计缓存前缀做有限 SCAN + DEL，**禁止 FLUSHDB**（同库还有 asynq 队列）；
#   - 数据库/Redis 连接方式与 lib.sh、deploy/.env、backup-db.sh、status.sh 一致：
#     优先 docker exec 现有容器（wust-algo-postgres / wust-algo-redis），否则回退宿主机 psql/redis-cli；
#   - 不改 Nginx / deploy-release.sh / backup-db.sh。
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

usage() {
  cat <<'USAGE'
用法: bash deploy/scripts/wipe-user-data.sh [--dry-run]

  --dry-run   只打印待清空表/行数与 Redis 键数，不做任何修改
  -h, --help  显示本帮助
USAGE
}

dry_run=0
for arg in "$@"; do
  case "${arg}" in
    --dry-run) dry_run=1 ;;
    -h | --help) usage; exit 0 ;;
    *)
      echo "ERROR: 未知参数 ${arg}" >&2
      usage >&2
      exit 1
      ;;
  esac
done

# 清空清单（顺序仅用于人读；实际用单条 TRUNCATE 由 PostgreSQL 统一处理外键）。
# 旧库结构（goose=6）存在的 groups/group_invites 与新结构缺失的新表都由 pg_tables 实际存在性裁剪。
clear_tables=(
  users
  groups
  group_invites
  direct_message_threads
  direct_messages
  platforms
  spider_sync_statuses
  spider_refresh_jobs
  submit_logs
  user_solved_problems
  contest_participations
  feature_snapshots
  user_platform_stats
  user_platform_daily_stats
  plugin_authorizations
  client_sync_audits
  client_sync_page_receipts
  operation_logs
  classes
  roster_batches
  roster_entries
  teams
  team_members
  team_applications
  tasks
  task_items
  task_targets
  task_item_checks
  task_snapshots
  culture_articles
  culture_likes
  culture_favorites
  culture_honors
  culture_assets
)

# 保留表（R24：公告/比赛/系统配置保留；goose 版本表必须保留）。
preserve_tables=(
  bulletins
  contests
  system_configs
  goose_db_version
)

# Redis 只删「会话 + 统计缓存」前缀，不动 asynq 队列（禁止 FLUSHDB）。
redis_patterns=(
  "scs:session:*"
  "statistic:*"
  "core:submit_log:user:*"
  "core:contest_log:user:*"
  "user:*:lastSubmitTime"
)

db_name="${POSTGRES_DB:-algo}"
use_pg_container=0
use_redis_container=0
use_pgpass=0
pgpass_file=""
container_pgpass="/tmp/wust-algo-wipe.pgpass"

cleanup() {
  if [[ -n "${pgpass_file}" && -f "${pgpass_file}" ]]; then
    rm -f "${pgpass_file}"
  fi
  if [[ "${use_pgpass}" == "1" ]]; then
    docker exec wust-algo-postgres rm -f "${container_pgpass}" >/dev/null 2>&1 || true
  fi
  return 0
}
trap cleanup EXIT

require_command mktemp
require_command grep

if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-postgres'; then
  use_pg_container=1
fi
if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-redis'; then
  use_redis_container=1
fi

# ---------------------------------------------------------------- PostgreSQL 连接（与 backup-db.sh 同款 .pgpass）

setup_pgpass() {
  pgpass_file="$(mktemp)"
  chmod 0600 "${pgpass_file}"
  # 密码只经 0600 临时文件传给 libpq，不出现在 docker exec / psql 命令行参数里。
  printf '*:*:*:%s:%s\n' "$(printf '%s' "${POSTGRES_USER}" | sed -e 's/\\/\\\\/g' -e 's/:/\\:/g')" \
    "$(printf '%s' "${POSTGRES_PASSWORD}" | sed -e 's/\\/\\\\/g' -e 's/:/\\:/g')" > "${pgpass_file}"
  if [[ "${use_pg_container}" == "1" ]]; then
    docker exec -i wust-algo-postgres sh -c "umask 077 && cat > ${container_pgpass}" < "${pgpass_file}"
    use_pgpass=1
  else
    require_command psql
  fi
}

# psql_exec <sql>：执行只读/写入 SQL，返回 -tA 文本输出。
psql_exec() {
  local sql="$1"
  if [[ "${use_pg_container}" == "1" ]]; then
    # /dev/null 重定向：避免 docker exec -i 抢走脚本自身 stdin（后面的 CONFIRM 输入）.
    docker exec -i wust-algo-postgres env PGPASSFILE="${container_pgpass}" psql \
      -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER}" -d "${db_name}" -tA -c "${sql}" < /dev/null
  else
    PGPASSFILE="${pgpass_file}" psql -X -v ON_ERROR_STOP=1 \
      -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d "${db_name}" -tA -c "${sql}"
  fi
}

# existing_tables <候选表...>：返回当前 public schema 中实际存在的表名（每行一个）。
existing_tables() {
  local candidates="$1"
  psql_exec "SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename = ANY (ARRAY[${candidates}]);"
}

# join_sql_list <表名...>：生成 'a','b' 形式的 SQL 字符串字面量列表。
join_sql_list() {
  local first=1 item
  for item in "$@"; do
    if [[ "${first}" == "1" ]]; then
      first=0
    else
      printf ','
    fi
    printf "'%s'" "${item}"
  done
}

# count_rows <表名...>：输出「表名|行数」列表（单条 SQL，多表 UNION ALL）。
count_rows() {
  local union="" first=1 table_name
  for table_name in "$@"; do
    if [[ "${first}" == "1" ]]; then
      first=0
      union="SELECT '${table_name}' AS table_name, COUNT(*) AS row_count FROM ${table_name}"
    else
      union="${union} UNION ALL SELECT '${table_name}', COUNT(*) FROM ${table_name}"
    fi
  done
  [[ -z "${union}" ]] && return 0
  psql_exec "${union} ORDER BY table_name;"
}

# ---------------------------------------------------------------- Redis 连接（与 status.sh 同款 -a；--no-auth-warning）

redis_exec() {
  local -a auth_args=()
  if [[ -n "${REDIS_PASSWORD:-}" ]]; then
    auth_args=(-a "${REDIS_PASSWORD}" --no-auth-warning)
  fi
  if [[ "${use_redis_container}" == "1" ]]; then
    docker exec wust-algo-redis redis-cli "${auth_args[@]}" "$@"
  else
    require_command redis-cli
    redis-cli -h "${REDIS_HOST:-127.0.0.1}" -p "${REDIS_PORT:-6379}" "${auth_args[@]}" "$@"
  fi
}

# scan_keys <pattern>：有限 SCAN 输出键名（每行一个）。
scan_keys() {
  local pattern="$1"
  redis_exec --scan --pattern "${pattern}" 2>/dev/null || true
}

# ---------------------------------------------------------------- 主流程

echo "=== 清空用户体系数据（dry-run=${dry_run}）==="
echo "DB: ${POSTGRES_USER}@${POSTGRES_HOST}:${POSTGRES_PORT}/${db_name}（容器模式=${use_pg_container}）"

setup_pgpass

candidate_sql="$(join_sql_list "${clear_tables[@]}")"
# 命令替换失败（连不上库）时 set -e 直接退出，避免把连接错误伪装成「没有待清空表」。
existing_clear_output="$(existing_tables "${candidate_sql}")"
mapfile -t existing_clear <<< "${existing_clear_output}"
if [[ "${#existing_clear[@]}" -eq 0 || -z "${existing_clear_output}" ]]; then
  echo "ERROR: 数据库里没有找到任何待清空表（空库/连错库？拒绝继续）" >&2
  exit 1
fi

# 待清空表按 clear_tables 顺序重排，方便输出与 SQL 可读（pg_tables 返回顺序不稳定）。
ordered_clear=()
for table_name in "${clear_tables[@]}"; do
  for existing in "${existing_clear[@]}"; do
    if [[ "${existing}" == "${table_name}" ]]; then
      ordered_clear+=("${table_name}")
      break
    fi
  done
done

preserve_sql="$(join_sql_list "${preserve_tables[@]}")"
existing_preserve_output="$(existing_tables "${preserve_sql}")"
mapfile -t existing_preserve <<< "${existing_preserve_output}"
if [[ -z "${existing_preserve_output}" ]]; then
  existing_preserve=()
fi

echo ""
echo "--- 将清空（${#ordered_clear[@]} 张表）---"
count_rows "${ordered_clear[@]}" | sed 's/^/  /'

echo ""
echo "--- 保留（${#existing_preserve[@]} 张表）---"
if [[ "${#existing_preserve[@]}" -gt 0 ]]; then
  count_rows "${existing_preserve[@]}" | sed 's/^/  /'
fi

echo ""
echo "--- Redis 待删除前缀（SCAN + DEL，不 FLUSHDB）---"
redis_total=0
declare -A redis_seen=()
redis_keys=()
for pattern in "${redis_patterns[@]}"; do
  pattern_count=0
  while IFS= read -r key; do
    [[ -z "${key}" ]] && continue
    if [[ -n "${redis_seen[${key}]:-}" ]]; then
      continue
    fi
    redis_seen["${key}"]=1
    redis_keys+=("${key}")
    pattern_count=$((pattern_count + 1))
  done < <(scan_keys "${pattern}")
  redis_total=$((redis_total + pattern_count))
  echo "  ${pattern}: ${pattern_count} 个键"
done
echo "  合计 ${redis_total} 个键"

if [[ "${dry_run}" == "1" ]]; then
  echo ""
  echo "DRY-RUN：未做任何修改。去掉 --dry-run 并输入 CONFIRM 后才会清空。"
  exit 0
fi

# 备份提示：不代跑备份（避免与 deploy-release 流程重复），只提示最近备份是否存在。
latest_backup="${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}/latest"
if [[ -e "${latest_backup}" ]]; then
  echo ""
  echo "最近数据库备份: ${latest_backup}"
else
  echo ""
  echo "WARN: 未发现最近数据库备份（${latest_backup}）；上线前请先执行 bash deploy/scripts/backup-db.sh 并校验 dump 可读" >&2
fi

echo ""
echo "即将 TRUNCATE 上述 ${#ordered_clear[@]} 张表（不 RESTART IDENTITY），并删除 ${redis_total} 个 Redis 键。"
echo "公告/比赛/系统配置/迁移版本表保留；UPLOAD_DIR 文化图片文件不在本脚本处理范围。"
read -r -p "输入 CONFIRM 确认执行（其他任何输入取消）: " confirm_text || confirm_text=""
if [[ "${confirm_text}" != "CONFIRM" ]]; then
  echo "已取消，未做任何修改。"
  exit 1
fi

echo ""
echo "开始 TRUNCATE ..."
truncate_sql=""
for table_name in "${ordered_clear[@]}"; do
  if [[ -n "${truncate_sql}" ]]; then
    truncate_sql="${truncate_sql}, "
  fi
  truncate_sql="${truncate_sql}${table_name}"
done
# 单条 TRUNCATE 由 PostgreSQL 统一处理清单内表之间的外键；故意不 RESTART IDENTITY（R24 用户 ID 序列保留）。
psql_exec "TRUNCATE TABLE ${truncate_sql};"
echo "TRUNCATE 完成。"
# 注：system_configs 属于保留表（R24），本脚本不删除其中任何行；旧键 register_invite_code
# 已不被后端读取（B1 改为只认 register.invite_code.teacher），如需清理请在上线后由管理员显式处理。

echo ""
echo "开始删除 Redis 会话/统计缓存键 ..."
deleted_keys=0
if [[ "${#redis_keys[@]}" -gt 0 ]]; then
  batch=()
  for key in "${redis_keys[@]}"; do
    batch+=("${key}")
    if [[ "${#batch[@]}" -ge 100 ]]; then
      deleted_keys=$((deleted_keys + $(redis_exec DEL "${batch[@]}" | tr -d '[:space:]')))
      batch=()
    fi
  done
  if [[ "${#batch[@]}" -gt 0 ]]; then
    deleted_keys=$((deleted_keys + $(redis_exec DEL "${batch[@]}" | tr -d '[:space:]')))
  fi
fi
echo "Redis 已删除 ${deleted_keys} 个键（asynq 队列与其它键未动）。"

echo ""
echo "--- 清空后校验（待清空表应为 0 行）---"
count_rows "${ordered_clear[@]}" | sed 's/^/  /'
echo ""
echo "--- 保留表行数 ---"
if [[ "${#existing_preserve[@]}" -gt 0 ]]; then
  count_rows "${existing_preserve[@]}" | sed 's/^/  /'
fi

echo ""
echo "完成。下一步：按 DEPLOYMENT.md 发布流程启动新版二进制（v1 基线由 -migrate 一次性执行，启动只校验 schema）→ 用 BOOTSTRAP_ADMIN_* 建初始管理员 → 导入名单。"
