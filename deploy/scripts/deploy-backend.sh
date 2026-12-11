#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/deploy-backend.sh — 后端发布（greenfield 单进程）
#
# 流程：PostgreSQL(compose) -> 建库 -> 渲染 conf/.env -> 构建二进制
#       -> 停旧进程 -> migrate（新二进制 + 显式 -migrations）-> seed（幂等）
#       -> 安装 systemd -> 启动 -> /healthz HTTP 200 且 status=ok
#
# greenfield 口径（W7-F01/F04/F08）：
#   - 基础设施只有 PostgreSQL（docker compose 或宿主机），无 Redis / 旧队列组件；
#     进程配置只有一份 ${APP_ROOT}/conf/.env（由 render-env.sh 渲染）。
#   - 发布链不再做「旧库改名 / 建空库 / v1 探测」：数据库存在就 migrate，
#     缺失或空库同样 migrate（deploy-backend 负责把库建出来）。
#   - migrate 幂等：连续发布两次时第二次 goose/river 都是 0 条（no-op），
#     不会重复建表、不会改数据；二次发布安全。
#   - 迁移必须显式传 -migrations <repo>/migrations，不依赖 cwd（F08）。
#   - 迁移失败/健康门禁失败均为非 0：deploy-release.sh 的 ERR trap 会回滚上一
#     release 的二进制/配置；数据库保持最后一次成功迁移的版本，不做库改名
#     （greenfield 无旧数据兼容、不承诺回滚旧版本，失败修复后重发）。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

require_safe_db_identifier "${POSTGRES_DB}" "POSTGRES_DB"

# 3 批：备份保留收紧为最近 5 份 / 7 天（backup-db.sh 里再按上限收敛旧 .env 的 14/30）。
DB_BACKUP_DIR="${DB_BACKUP_DIR:-${APP_ROOT}/backups/database}"
DB_BACKUP_RETENTION_DAYS="${DB_BACKUP_RETENTION_DAYS:-7}"
DB_BACKUP_KEEP_RECENT="${DB_BACKUP_KEEP_RECENT:-5}"
DB_BACKUP_TIMER_ON_CALENDAR="${DB_BACKUP_TIMER_ON_CALENDAR:-daily}"
export DB_BACKUP_DIR DB_BACKUP_RETENTION_DAYS DB_BACKUP_KEEP_RECENT DB_BACKUP_TIMER_ON_CALENDAR

require_command curl
require_command docker
require_command envsubst
require_command go
require_command psql
require_command sudo
require_command systemctl

mkdir -p "${APP_ROOT}/bin" "${APP_ROOT}/infra" "${DB_BACKUP_DIR}"
chmod 700 "${DB_BACKUP_DIR}"

echo "Installing infrastructure compose file (PostgreSQL only)..."
install -m 0644 "${deploy_dir}/docker-compose.infra.yml" "${APP_ROOT}/infra/docker-compose.yml"
install -m 0600 "${deploy_dir}/.env" "${APP_ROOT}/infra/.env"

echo "Starting PostgreSQL..."
docker compose --env-file "${APP_ROOT}/infra/.env" -f "${APP_ROOT}/infra/docker-compose.yml" up -d

# 3 批（OPS-03）：等待 PostgreSQL 就绪必须有上限，否则 PG 起不来时部署脚本永远挂住。
PG_WAIT_TIMEOUT="${PG_WAIT_TIMEOUT:-60}"
echo "Waiting up to ${PG_WAIT_TIMEOUT}s for PostgreSQL..."
pg_ready=0
pg_deadline=$((SECONDS + PG_WAIT_TIMEOUT))
while (( SECONDS < pg_deadline )); do
  if psql_admin_query "SELECT 1" >/dev/null 2>&1; then
    pg_ready=1
    break
  fi
  sleep 2
done
if (( pg_ready != 1 )); then
  echo "ERROR: PostgreSQL is not ready after ${PG_WAIT_TIMEOUT}s (${POSTGRES_HOST}:${POSTGRES_PORT})" >&2
  docker logs --tail 40 wust-algo-postgres 2>&1 | sed 's/^/  pg| /' || true
  exit 1
fi

# greenfield 进程只读环境变量：conf/.env 是唯一配置源（systemd EnvironmentFile）。
echo "Rendering runtime env (${APP_ROOT}/conf/.env)..."
bash "${script_dir}/render-env.sh"

# 构建版本：优先 tag，没有 tag 用短 hash；工作树有未提交改动时带 -dirty。
# 读不到版本说明源码不是 git 检出，此时拒绝构建，避免 healthz 永远显示 dev。
build_version="$(git -C "${repo_dir}" describe --tags --always --dirty 2>/dev/null || true)"
if [[ -z "${build_version}" ]]; then
  echo "ERROR: 无法从 git 读取构建版本（git describe）；拒绝构建 version=dev 的二进制" >&2
  exit 1
fi

echo "Building jufe-algo (single monolith binary, version ${build_version})..."
cd "${repo_dir}"
go mod download
go build -ldflags "-X main.version=${build_version}" -o "${APP_ROOT}/bin/jufe-algo" ./cmd/server

# 迁移前停旧进程：避免旧二进制在新 schema 上继续读写，也避免 DDL 与线上请求抢锁。
# 失败时脚本非 0 退出，deploy-release.sh 的回滚会恢复上一 release 并重启它。
if systemctl is-active --quiet jufe-algo.service 2>/dev/null; then
  echo "Stopping jufe-algo.service before migrations..."
  run_sudo systemctl stop jufe-algo.service
fi

# 唯一迁移入口：migrate-db.sh 负责建库（若不存在）+ 幂等 migrate；脚本内不含库名操作。
echo "Running database migrations (unique entry: deploy/scripts/migrate-db.sh)..."
bash "${script_dir}/migrate-db.sh"

# seed 需要 conf/.env 的 DATABASE_URL：migrate-db.sh 在自己的子进程里加载 conf/.env，
# 不会污染父 shell，所以这里必须显式再加载一次（否则 seed 会报 DATABASE_URL is required）。
load_conf_env

# 初始管理员：seed 幂等（已存在则 no-op）。只有 deploy/.env 提供了 BOOTSTRAP_ADMIN_PASSWORD
# 时 render-env 才会把该键写进 conf/.env；空库首次部署必须提供，否则 serve 会 fail-fast。
if [[ -n "${BOOTSTRAP_ADMIN_PASSWORD:-}" ]]; then
  echo "Seeding initial ADMIN (idempotent; existing ADMIN => no-op)..."
  "${APP_ROOT}/bin/jufe-algo" seed
else
  echo "WARN: BOOTSTRAP_ADMIN_PASSWORD 未设置；跳过 seed（已有 ADMIN 时服务可启动，空库首次部署必须先设置）"
fi

echo "Installing systemd units..."
sudo_write_template "${deploy_dir}/systemd/jufe-algo.service.tpl" /etc/systemd/system/jufe-algo.service
sudo_write_template "${deploy_dir}/systemd/wust-db-backup.service.tpl" /etc/systemd/system/wust-db-backup.service
sudo_write_template "${deploy_dir}/systemd/wust-db-backup.timer.tpl" /etc/systemd/system/wust-db-backup.timer
sudo_write_template "${deploy_dir}/systemd/jufe-algo-healthcheck.service.tpl" /etc/systemd/system/jufe-algo-healthcheck.service
sudo_write_template "${deploy_dir}/systemd/jufe-algo-healthcheck.timer.tpl" /etc/systemd/system/jufe-algo-healthcheck.timer

run_sudo systemctl daemon-reload
run_sudo systemctl enable --now wust-db-backup.timer
run_sudo systemctl enable --now jufe-algo-healthcheck.timer

echo "Starting jufe-algo..."
run_sudo systemctl enable jufe-algo.service
run_sudo systemctl restart jufe-algo.service

# 健康门禁（W7-F04）：HTTP 200 且 JSON status=ok，不能只看「有响应」。
health_addr="127.0.0.1:$(server_http_port)"
echo "Waiting up to 30s for jufe-algo /healthz -> HTTP 200 + status=ok (${health_addr})..."
ready=0
code=""
body=""
for _ in $(seq 1 30); do
  resp="$(curl -s -k --max-time 2 -w '\n%{http_code}' "http://${health_addr}/healthz" 2>/dev/null || true)"
  code="${resp##*$'\n'}"
  body="${resp%$'\n'*}"
  if [[ "${code}" == "200" ]] && grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' <<<"${body}"; then
    ready=1
    break
  fi
  sleep 1
done
if (( ready != 1 )); then
  echo "ERROR: jufe-algo /healthz 未在 30s 内返回 HTTP 200 + status=ok（last HTTP ${code:-000}）" >&2
  echo "body: ${body:0:240}" >&2
  run_sudo journalctl -u jufe-algo.service -n 60 --no-pager || true
  exit 1
fi
echo "OK: jufe-algo /healthz -> HTTP 200 status=ok"

echo "Backend deployment finished."
systemctl --no-pager --full status jufe-algo.service || true
