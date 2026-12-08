#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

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

echo "Installing infrastructure compose file..."
install -m 0644 "${deploy_dir}/docker-compose.infra.yml" "${APP_ROOT}/infra/docker-compose.yml"
install -m 0600 "${deploy_dir}/.env" "${APP_ROOT}/infra/.env"

# 2A 终态：compose 只剩 PostgreSQL / Redis（RabbitMQ 已下线，队列改走 Redis + Asynq）。
echo "Starting PostgreSQL and Redis (RabbitMQ 已下线，队列走 Redis + Asynq)..."
docker compose --env-file "${APP_ROOT}/infra/.env" -f "${APP_ROOT}/infra/docker-compose.yml" up -d

# Consul 容器可删：它的配置在 compose 文件里，回滚 pre-1a 时用旧 compose 重建即可。
if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-consul'; then
  echo "Removing legacy Consul container..."
  docker rm -f wust-algo-consul >/dev/null
fi

# 2A 幂等清理 RabbitMQ：compose 删除该服务后旧容器会变成 orphan，up -d 不会自动删除。
# 容器不存在时 grep 不命中，脚本保持幂等；数据卷 ./data/rabbitmq 保留供回滚，不删除。
if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'wust-algo-rabbitmq'; then
  echo "Removing legacy RabbitMQ container (2A 已下线 RabbitMQ，队列改走 Redis + Asynq)..."
  docker rm -f wust-algo-rabbitmq >/dev/null
fi

# 3 批（OPS-03）：等待 PostgreSQL 就绪必须有上限，否则 PG 起不来时部署脚本永远挂住。
# 默认 60s；PG_WAIT_TIMEOUT 仅供本地/测试覆盖，生产无需设置。
PG_WAIT_TIMEOUT="${PG_WAIT_TIMEOUT:-60}"
echo "Waiting up to ${PG_WAIT_TIMEOUT}s for PostgreSQL..."
pg_ready=0
pg_deadline=$((SECONDS + PG_WAIT_TIMEOUT))
while (( SECONDS < pg_deadline )); do
  if PGPASSWORD="${POSTGRES_PASSWORD}" psql -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d postgres -c "select 1" >/dev/null 2>&1; then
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

# 单库 algo（POSTGRES_DB 缺省 algo）。旧库 algo_user / algo_core_data 保留不动：
# 业务表为空，回滚 pre-1a 时旧服务仍指向它们。
echo "Creating database ${POSTGRES_DB} if needed..."
PGPASSWORD="${POSTGRES_PASSWORD}" psql -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d postgres \
  -tc "SELECT 1 FROM pg_database WHERE datname = '${POSTGRES_DB}'" | grep -q 1 || \
  PGPASSWORD="${POSTGRES_PASSWORD}" psql -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d postgres -c "CREATE DATABASE ${POSTGRES_DB}"

"${script_dir}/render-configs.sh"

# greenfield: render conf/.env (env-only config for systemd EnvironmentFile).
"${script_dir}/render-env.sh"

echo "Building jufe-algo (single monolith binary)..."
cd "${repo_dir}"
go mod download
# 只覆盖 bin/jufe-algo；旧二进制 bin/wust-user、bin/wust-core-data 保留（回滚依赖，勿删）。
go build -o "${APP_ROOT}/bin/jufe-algo" ./cmd/server

# C0（15 决策 11 / §8、18 D9）：发布时一次性迁移。位置固定在「build 新二进制 +
# render-configs 之后、启动服务之前」；目标库已是 v1 时 no-op，不停服不改库。
# deploy-release.sh 流程中此前已调用过一次（失败会中止发布），这里是幂等兜底，
# 同时保证单独运行 deploy-backend.sh 的首次部署也能建出 v1 基线（启动只校验、不迁移）。
echo "Ensuring v1 database schema (publish-time migration; no-op once schema is v1)..."
bash "${script_dir}/rebuild-db-v1.sh"

echo "Installing systemd units..."
# 只安装新单服务单元；旧 wust-*.service.tpl 模板保留在 deploy/systemd/ 供回滚重装。
sudo_write_template "${deploy_dir}/systemd/jufe-algo.service.tpl" /etc/systemd/system/jufe-algo.service
sudo_write_template "${deploy_dir}/systemd/wust-db-backup.service.tpl" /etc/systemd/system/wust-db-backup.service
sudo_write_template "${deploy_dir}/systemd/wust-db-backup.timer.tpl" /etc/systemd/system/wust-db-backup.timer
# 3 批：Redis 水位/服务健康巡检 timer（status.sh --cron，每 10 分钟；发现问题写 journal）。
sudo_write_template "${deploy_dir}/systemd/jufe-algo-healthcheck.service.tpl" /etc/systemd/system/jufe-algo-healthcheck.service
sudo_write_template "${deploy_dir}/systemd/jufe-algo-healthcheck.timer.tpl" /etc/systemd/system/jufe-algo-healthcheck.timer

run_sudo systemctl daemon-reload
run_sudo systemctl enable --now wust-db-backup.timer
run_sudo systemctl enable --now jufe-algo-healthcheck.timer

# 端口切换顺序（重要）：旧 wust-user 与新单体同用 127.0.0.1:8000，
# 必须先停旧再起新。只 disable 不删除：旧 unit 与旧二进制保留一个版本周期。
echo "Stopping legacy wust-* services (disable only, units are kept for rollback)..."
for old_unit in wust-user.service wust-core-data.service wust-gateway.service wust-agent.service; do
  run_sudo systemctl disable --now "${old_unit}" >/dev/null 2>&1 || true
done

echo "Starting jufe-algo..."
run_sudo systemctl enable jufe-algo.service
run_sudo systemctl restart jufe-algo.service

health_addr="127.0.0.1:$(server_http_port)"
echo "Waiting up to 30s for jufe-algo to answer on ${health_addr}..."
echo "(the 15~30s window right after stopping the old services is expected: nginx returns 502)"
ready=0
code=""
for _ in $(seq 1 30); do
  code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "http://${health_addr}/healthz" || true)"
  if [[ -n "${code}" && "${code}" != "000" ]]; then
    ready=1
    break
  fi
  sleep 1
done
if (( ready == 1 )); then
  echo "jufe-algo is answering (HTTP ${code})."
else
  echo "WARN: jufe-algo did not answer within 30s. Check: systemctl status jufe-algo; journalctl -u jufe-algo -n 100"
  run_sudo journalctl -u jufe-algo.service -n 40 --no-pager || true
fi

echo "Backend deployment finished."
systemctl --no-pager --full status jufe-algo.service || true
