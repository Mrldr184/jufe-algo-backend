#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

export PATH="/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:${PATH}"

FRONTEND_DIR="${FRONTEND_DIR:-${APP_ROOT}/frontend}"
BACKUP_ROOT="${BACKUP_ROOT:-${APP_ROOT}/backups}"
BACKUP_RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
BACKUP_KEEP_RECENT="${BACKUP_KEEP_RECENT:-10}"
BACKUP_MAX_SIZE_MB="${BACKUP_MAX_SIZE_MB:-2048}"
BACKUP_EMERGENCY_KEEP_RECENT="${BACKUP_EMERGENCY_KEEP_RECENT:-5}"
# 1A 起后端只监听 127.0.0.1:8000（SERVER_HTTP_ADDR），不再依赖明文 8088。
# 直连后端拿到任意 HTTP 响应（含未登录 401）即代表进程已就绪；HTTPS 入口作为兜底。
HEALTH_URL="${HEALTH_URL:-http://127.0.0.1:$(server_http_port)/healthz}"
STAMP="$(date +%Y%m%d%H%M%S)"
BACKUP_DIR="${BACKUP_ROOT}/release-${STAMP}"
# C0：本次发布若执行「旧库改名 + v1 空库迁移」，状态文件放在 release 备份目录里；
# 发布失败自动回滚时据此把库名切回旧库；发布成功后归档为 .done（保留供手工回滚参考）。
DB_REBUILD_STATE_FILE="${BACKUP_DIR}/db-rebuild-v1.state"
export DB_REBUILD_STATE_FILE

echo "Running preflight checks..."
bash "${script_dir}/preflight.sh"

require_command curl
require_command docker
require_command envsubst
require_command go
require_command nginx
require_command npm
require_command psql
require_command sudo
require_command systemctl

if [[ -n "${SUDO_PASSWORD:-}" ]]; then
  printf "%s\n" "${SUDO_PASSWORD}" | sudo -S -v >/dev/null
else
  sudo -v
fi

if [[ ! -d "${FRONTEND_DIR}" ]]; then
  echo "Frontend directory not found: ${FRONTEND_DIR}"
  echo "Set FRONTEND_DIR=/path/to/juxfe-algo-frontend or keep the default ${APP_ROOT}/frontend."
  exit 1
fi

backup_path() {
  local src="$1"
  local dst="$2"
  if [[ -e "${src}" ]]; then
    mkdir -p "$(dirname "${dst}")"
    cp -a "${src}" "${dst}"
  fi
}

cleanup_backups() {
  local -a release_backups frontend_backups
  local index path size_mb

  if [[ ! -d "${BACKUP_ROOT}" ]]; then
    return
  fi

  mapfile -t release_backups < <(find "${BACKUP_ROOT}" -maxdepth 1 -mindepth 1 -type d -name 'release-*' -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)
  index=0
  for path in "${release_backups[@]}"; do
    index=$((index + 1))
    if (( index > BACKUP_KEEP_RECENT )) && find "${path}" -maxdepth 0 -mtime "+${BACKUP_RETENTION_DAYS}" | grep -q .; then
      echo "Removing expired release backup: ${path}"
      rm -rf -- "${path}"
    fi
  done

  mapfile -t frontend_backups < <(find "${BACKUP_ROOT}" -maxdepth 1 -mindepth 1 -type f -name 'frontend-dist-*.tgz' -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)
  index=0
  for path in "${frontend_backups[@]}"; do
    index=$((index + 1))
    if (( index > BACKUP_KEEP_RECENT )) && find "${path}" -maxdepth 0 -mtime "+${BACKUP_RETENTION_DAYS}" | grep -q .; then
      echo "Removing expired frontend backup: ${path}"
      rm -f -- "${path}"
    fi
  done

  size_mb="$(du -sm "${BACKUP_ROOT}" | awk '{print $1}')"
  if (( size_mb <= BACKUP_MAX_SIZE_MB )); then
    return
  fi

  echo "WARNING: backup directory uses ${size_mb}MiB, over limit ${BACKUP_MAX_SIZE_MB}MiB."
  echo "WARNING: removing older backups while keeping at least ${BACKUP_EMERGENCY_KEEP_RECENT} recent release/frontend backups."

  {
    index=0
    for path in "${release_backups[@]}"; do
      index=$((index + 1))
      if (( index > BACKUP_EMERGENCY_KEEP_RECENT )) && [[ -e "${path}" ]]; then
        find "${path}" -maxdepth 0 -printf '%T@ %p\n'
      fi
    done

    index=0
    for path in "${frontend_backups[@]}"; do
      index=$((index + 1))
      if (( index > BACKUP_EMERGENCY_KEEP_RECENT )) && [[ -e "${path}" ]]; then
        find "${path}" -maxdepth 0 -printf '%T@ %p\n'
      fi
    done
  } | sort -n | while read -r _ path; do
    size_mb="$(du -sm "${BACKUP_ROOT}" | awk '{print $1}')"
    if (( size_mb <= BACKUP_MAX_SIZE_MB )); then
      break
    fi
    echo "WARNING: removing backup to reduce disk usage: ${path}"
    rm -rf -- "${path}"
  done
}

# ---------------------------------------------------------------- 健康探针（W1-B27 v2）
# 发布后真实探针（判据 = HTTP 状态 + problem+json，不再是旧 v1 路由）：
#   1) 直连后端 GET /healthz -> 200 且 JSON status=ok；
#   2) 经 Nginx GET /api/auth/session -> 401 + application/problem+json（验证 /api/ 直通、无 /v1 改写）；
#   3) 经 Nginx 的 /userscript/ 不存在路径 -> 404（不能回落 SPA 外壳）；
#   4) 经 Nginx 的未知 /api/ 路径 -> problem+json 404（证明反代接的是 Go，而不是 Nginx 静态兜底）。
probe_code() {
  curl -s -k -o /dev/null -w '%{http_code}' --max-time 5 "$@" || true
}

probe_body() { # <url> -> "<status>\n<body>"
  curl -s -k --max-time 5 -w '\n%{http_code}' "$@" 2>/dev/null || true
}

# 1) 直连后端健康检查：200 + status=ok。
health_probe_backend() {
  local addr resp code body
  addr="127.0.0.1:$(server_http_port)"
  resp="$(probe_body "http://${addr}/healthz")"
  code="${resp##*$'\n'}"
  body="${resp%$'\n'*}"
  if [[ "${code}" == "200" && "${body}" == *'"status":"ok"'* ]]; then
    echo "OK: backend healthz http://${addr}/healthz -> HTTP 200 status=ok"
    HEALTH_URL="http://${addr}/healthz"
    return 0
  fi
  echo "WARN: backend healthz http://${addr}/healthz -> HTTP ${code:-000} body=${body:0:160} (expect 200 status=ok)" >&2
  return 1
}

# 2) 经 Nginx 入口：未登录 GET /api/auth/session -> 401 + problem+json。
#    同时证明 /api/ 是直通（若还拼 /v1 会得到 404）。
health_probe_entry() {
  local -a entry_urls=(
    "https://127.0.0.1/api/auth/session"
    "http://127.0.0.1:${NGINX_PORT:-8088}/api/auth/session"
  )
  local url resp code headers
  for url in "${entry_urls[@]}"; do
    resp="$(curl -s -k -D - -o /dev/null --max-time 5 -w 'HTTP_CODE:%{http_code}' "${url}" 2>/dev/null || true)"
    if [[ "${resp}" != *HTTP_CODE:* ]]; then
      echo "WARN: entry probe ${url} -> connection failed" >&2
      continue
    fi
    code="${resp##*HTTP_CODE:}"
    headers="${resp%HTTP_CODE:*}"
    if [[ "${code}" == "401" ]] && grep -qi '^content-type: application/problem+json' <<<"${headers}"; then
      echo "OK: entry probe ${url} -> HTTP 401 + application/problem+json"
      return 0
    fi
    echo "WARN: entry probe ${url} -> HTTP ${code:-000} (expect 401 + application/problem+json)" >&2
  done
  return 1
}

# 3) /userscript/ 不存在路径必须 404；被 SPA fallback 成 200 HTML 会让油猴静默失败。
health_probe_userscript_404() {
  local -a entry_urls=(
    "https://127.0.0.1/userscript/not-found.meta.js"
    "http://127.0.0.1:${NGINX_PORT:-8088}/userscript/not-found.meta.js"
  )
  local url code
  for url in "${entry_urls[@]}"; do
    code="$(probe_code "${url}")"
    if [[ "${code}" == "404" ]]; then
      echo "OK: userscript probe ${url} -> HTTP 404"
      return 0
    fi
    echo "WARN: userscript probe ${url} -> HTTP ${code:-000} (expect 404, not SPA fallback)" >&2
  done
  return 1
}

# 4) 未知 /api/ 路径：Nginx 反代到 Go 后由 Go 返回 problem+json 404（不是 Nginx 的 404 HTML）。
health_probe_unknown_api_problem() {
  local -a entry_urls=(
    "https://127.0.0.1/api/__probe_not_found__"
    "http://127.0.0.1:${NGINX_PORT:-8088}/api/__probe_not_found__"
  )
  local url resp code headers
  for url in "${entry_urls[@]}"; do
    resp="$(curl -s -k -D - -o /dev/null --max-time 5 -w 'HTTP_CODE:%{http_code}' "${url}" 2>/dev/null || true)"
    if [[ "${resp}" != *HTTP_CODE:* ]]; then
      echo "WARN: unknown-api probe ${url} -> connection failed" >&2
      continue
    fi
    code="${resp##*HTTP_CODE:}"
    headers="${resp%HTTP_CODE:*}"
    if [[ "${code}" == "404" ]] && grep -qi '^content-type: application/problem+json' <<<"${headers}"; then
      echo "OK: unknown-api probe ${url} -> HTTP 404 + application/problem+json"
      return 0
    fi
    echo "WARN: unknown-api probe ${url} -> HTTP ${code:-000} (expect 404 problem+json from Go)" >&2
  done
  return 1
}

# W2/W3 后再补：登录成功 / 限流 429 / 插件 claim-token 探针（W1 只提供 /api/auth/session）。

check_health() {
  health_probe_backend || return 1
  health_probe_entry || return 1
  health_probe_userscript_404 || return 1
  health_probe_unknown_api_problem || return 1
  echo "Health checks passed (healthz 200 + session 401 problem+json + userscript 404 + unknown-api 404 problem+json)."
  return 0
}

# ---------------------------------------------------------------- 自动回滚
# 3 批（OPS-02）：发布失败自动回滚到本次发布前的 release 备份
# （bin/conf/compose/前端 dist/nginx 站点+locations snippet/systemd unit），不删任何数据。
restore_from_backup() {
  local src="$1" dst="$2"
  [[ -d "${src}" ]] || return 0
  mkdir -p "${dst}"
  cp -a "${src}/." "${dst}/"
  echo "  restored ${dst}"
}

rollback_release() {
  local failed_status=$?
  trap - ERR
  set +e
  echo "" >&2
  echo "!!!!!! Release deployment FAILED (status=${failed_status}); rolling back from ${BACKUP_DIR} !!!!!!" >&2
  if [[ ! -d "${BACKUP_DIR}" ]]; then
    echo "ERROR: backup dir ${BACKUP_DIR} not found; auto-rollback impossible, manual recovery required." >&2
    exit 1
  fi

  restore_from_backup "${BACKUP_DIR}/bin" "${APP_ROOT}/bin"
  restore_from_backup "${BACKUP_DIR}/conf" "${APP_ROOT}/conf"
  restore_from_backup "${BACKUP_DIR}/frontend/dist" "${FRONTEND_DIR}/dist"

  if [[ -f "${BACKUP_DIR}/infra/docker-compose.yml" ]]; then
    mkdir -p "${APP_ROOT}/infra"
    cp -a "${BACKUP_DIR}/infra/docker-compose.yml" "${APP_ROOT}/infra/docker-compose.yml"
    echo "  restored ${APP_ROOT}/infra/docker-compose.yml"
    docker compose --env-file "${APP_ROOT}/infra/.env" -f "${APP_ROOT}/infra/docker-compose.yml" up -d >/dev/null 2>&1 \
      || echo "  WARN: docker compose up during rollback failed" >&2
  fi

  local nginx_site="${NGINX_SITE_NAME:-wust-algo}"
  if [[ -f "${BACKUP_DIR}/nginx/${nginx_site}-ssl" || -f "${BACKUP_DIR}/nginx/${nginx_site}" ]]; then
    if [[ -f "${BACKUP_DIR}/nginx/${nginx_site}-ssl" ]]; then
      run_sudo install -m 0644 "${BACKUP_DIR}/nginx/${nginx_site}-ssl" "/etc/nginx/sites-available/${nginx_site}-ssl" \
        && echo "  restored /etc/nginx/sites-available/${nginx_site}-ssl" \
        || echo "  WARN: restore HTTPS nginx site failed" >&2
      run_sudo ln -sfn "/etc/nginx/sites-available/${nginx_site}-ssl" "/etc/nginx/sites-enabled/${nginx_site}-ssl"
      run_sudo rm -f "/etc/nginx/sites-enabled/${nginx_site}"
    else
      run_sudo install -m 0644 "${BACKUP_DIR}/nginx/${nginx_site}" "/etc/nginx/sites-available/${nginx_site}" \
        && echo "  restored /etc/nginx/sites-available/${nginx_site}" \
        || echo "  WARN: restore plaintext nginx site failed" >&2
      run_sudo ln -sfn "/etc/nginx/sites-available/${nginx_site}" "/etc/nginx/sites-enabled/${nginx_site}"
      run_sudo rm -f "/etc/nginx/sites-enabled/${nginx_site}-ssl"
    fi
  fi
  # W1-B27：v2 有 4 个 snippet（locations/http/server/proxy）+ problem JSON，逐项恢复。
  local snippet problem_file
  for snippet in locations.conf http.inc server.inc proxy.inc; do
    if [[ -f "${BACKUP_DIR}/nginx/${nginx_site}-${snippet}" ]]; then
      run_sudo install -m 0644 "${BACKUP_DIR}/nginx/${nginx_site}-${snippet}" "/etc/nginx/snippets/${nginx_site}-${snippet}" \
        && echo "  restored /etc/nginx/snippets/${nginx_site}-${snippet}" \
        || echo "  WARN: restore nginx snippet ${snippet} failed" >&2
    fi
  done
  for problem_file in "${BACKUP_DIR}"/nginx/problem/*.json; do
    [[ -f "${problem_file}" ]] || continue
    run_sudo install -d -m 0755 /etc/nginx/problem
    run_sudo install -m 0644 "${problem_file}" "/etc/nginx/problem/$(basename "${problem_file}")" \
      && echo "  restored /etc/nginx/problem/$(basename "${problem_file}")" \
      || echo "  WARN: restore nginx problem JSON failed" >&2
  done

  if [[ -d "${BACKUP_DIR}/systemd" ]]; then
    local unit
    for unit in "${BACKUP_DIR}"/systemd/*; do
      [[ -f "${unit}" ]] || continue
      run_sudo install -m 0644 "${unit}" "/etc/systemd/system/$(basename "${unit}")" \
        || echo "  WARN: restore systemd unit $(basename "${unit}") failed" >&2
    done
    echo "  restored systemd units"
  fi

  # C0：本次发布若已完成「旧库改名 + v1 迁移」，回滚必须先切回旧库，
  # 否则恢复出来的上一 release 会跑在 v1 新库上（结构不兼容）。--rollback 幂等，
  # 已回滚过会直接退出 0。
  if [[ -f "${DB_REBUILD_STATE_FILE}" ]]; then
    echo "  rolling back database names for v1 publish migration..."
    if bash "${script_dir}/rebuild-db-v1.sh" --rollback --yes --state-file "${DB_REBUILD_STATE_FILE}"; then
      echo "  database rolled back to pre-v1; old release can start against its original DB"
    else
      echo "  WARN: database rollback failed; DB may still be v1. Follow DEPLOYMENT.md before starting jufe-algo." >&2
    fi
  fi

  run_sudo systemctl daemon-reload || true
  run_sudo systemctl restart jufe-algo.service || true
  if run_sudo nginx -t >/dev/null 2>&1; then
    run_sudo systemctl reload nginx || true
  else
    echo "  WARN: nginx config invalid after rollback; nginx keeps serving the previous config" >&2
  fi

  if health_probe_backend >/dev/null 2>&1; then
    echo "Rollback finished: previous release binary/conf restored and answering (401 probe)." >&2
  else
    echo "WARN: rollback restored files but backend probe still failing; check systemctl status jufe-algo." >&2
  fi
  echo "Rollback finished. Backup kept at ${BACKUP_DIR}" >&2
  exit 1
}

echo "Creating release backup at ${BACKUP_DIR}..."
mkdir -p "${BACKUP_DIR}/tracker" "${BACKUP_DIR}/frontend" "${BACKUP_DIR}/systemd" "${BACKUP_DIR}/nginx"
backup_path "${APP_ROOT}/bin" "${BACKUP_DIR}/bin"
backup_path "${APP_ROOT}/conf" "${BACKUP_DIR}/conf"
backup_path "${APP_ROOT}/infra/docker-compose.yml" "${BACKUP_DIR}/infra/docker-compose.yml"
backup_path "${FRONTEND_DIR}/dist" "${BACKUP_DIR}/frontend/dist"
# nginx：明文站点 + HTTPS 站点（同一时间只启用其中一个）与 locations snippet 都备份，
# 回滚时按备份恢复「发布前的启用状态」。
for nginx_site_file in "${NGINX_SITE_NAME:-wust-algo}" "${NGINX_SITE_NAME:-wust-algo}-ssl"; do
  backup_path "/etc/nginx/sites-available/${nginx_site_file}" "${BACKUP_DIR}/nginx/${nginx_site_file}"
done
for snippet in locations.conf http.inc server.inc proxy.inc; do
  backup_path "/etc/nginx/snippets/${NGINX_SITE_NAME:-wust-algo}-${snippet}" "${BACKUP_DIR}/nginx/${NGINX_SITE_NAME:-wust-algo}-${snippet}"
done
for code in 413 429 502 504; do
  backup_path "/etc/nginx/problem/${code}.json" "${BACKUP_DIR}/nginx/problem/${code}.json"
done
# 旧 wust-* unit 在 1A 被 disable 但仍留在磁盘上，一起备份便于回滚比对。
for unit in jufe-algo.service wust-user.service wust-core-data.service wust-gateway.service wust-agent.service wust-db-backup.service wust-db-backup.timer jufe-algo-healthcheck.service jufe-algo-healthcheck.timer; do
  backup_path "/etc/systemd/system/${unit}" "${BACKUP_DIR}/systemd/${unit}"
done

# 备份完成后再武装 ERR trap：此前失败（preflight/备份自身）不会触发回滚。
trap rollback_release ERR

# C0（15 决策 11 / §8、18 D9）：发布时一次性迁移。rebuild-db-v1.sh 在起服务前完成
# 「停服 → 旧库改名 algo_pre_v1 → 新建空库 → migrate → 版本/签名复核」；
# 目标库已是 v1 时 no-op（不停服、不改库）。迁移失败：脚本自动把旧库名改回并退出非 0，
# ERR trap 走既有回滚路径（不启动新服务、不切流量）。
echo "Preparing v1 database (publish-time migration; no-op once schema is v1)..."
bash "${script_dir}/rebuild-db-v1.sh"

echo "Deploying backend (jufe-algo monolithic service)..."
bash "${script_dir}/deploy-backend.sh"

echo "Deploying frontend..."
(
  cd "${FRONTEND_DIR}"
  bash deploy/scripts/deploy-frontend.sh
)

# W1-B27: backend owns the authoritative Nginx v2 templates (deploy/nginx/).
# The frontend script still installs the legacy locations.inc shape, so install
# the v2 set afterwards (idempotent: renders snippets/site, nginx -t, reload).
echo "Installing backend Nginx v2 templates..."
bash "${script_dir}/render-nginx.sh"

echo "Running health checks..."
run_sudo systemctl --no-pager --full status jufe-algo.service >/dev/null
run_sudo nginx -t >/dev/null
check_health

# 发布成功：解除回滚陷阱（清理旧备份失败不应触发回滚）。
trap - ERR

# C0：迁移已随发布成功，归档一次性 DB 重建状态（保留记录；手工回滚时可用 .done 文件重新标记）。
if [[ -f "${DB_REBUILD_STATE_FILE}" ]]; then
  mv -f "${DB_REBUILD_STATE_FILE}" "${DB_REBUILD_STATE_FILE}.done"
  echo "DB rebuild state archived: ${DB_REBUILD_STATE_FILE}.done"
fi

echo "Release deployment finished."
echo "Backup: ${BACKUP_DIR}"
echo "Health URL: ${HEALTH_URL}"
echo "Cleaning old backups under ${BACKUP_ROOT}..."
cleanup_backups