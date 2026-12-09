#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

# 保留调用方 PATH 优先级（CI/自定义 shim），系统路径只作兜底。
export PATH="${PATH:-/usr/local/bin:/usr/bin:/bin}:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"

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

# greenfield 发布口径（W7-F01）：
#   - 迁移在 deploy-backend.sh 里用本次新构建的二进制执行（显式 -migrations），
#     迁移失败即中止；数据库「存在即 migrate、缺失/空库也 migrate」，不做旧库改名。
#   - 回滚只恢复上一 release 的二进制/配置/前端/Nginx/systemd，不操作数据库名；
#     greenfield 无旧数据兼容、不承诺回滚旧版本，失败修复后重发。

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
#   4) 经 Nginx 的未知 /api/ 路径 -> 401 problem+json。安全收口后默认登录门先于路由，
#      匿名访问一律 401，不泄露路径是否存在；401 仍能证明反代接的是 Go（Nginx 没有
#      这个 401 problem 静态页，也不会兜底成 SPA HTML）。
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

# 4) 未知 /api/ 路径：默认登录门先于路由，匿名请求由 Go 返回 401 problem+json
#    （不泄露路径存在性；不是 Nginx 的 404 HTML，也不是 SPA 兜底）。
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
    if [[ "${code}" == "401" ]] && grep -qi '^content-type: application/problem+json' <<<"${headers}"; then
      echo "OK: unknown-api probe ${url} -> HTTP 401 + application/problem+json (default login gate before routing)"
      return 0
    fi
    echo "WARN: unknown-api probe ${url} -> HTTP ${code:-000} (expect 401 problem+json from Go's default login gate)" >&2
  done
  return 1
}

# 探针边界（greenfield 现状）：发布脚本只做匿名探针（healthz / 登录门 401 / userscript 404 /
# 未知 /api/ 401 problem+json）。登录成功、限流 429、插件 claim-token 需要真实凭据或压测流量：
# 429/413/502 的 problem+json 由 check-nginx.sh --smoke 覆盖，登录与插件链路由 test/api、test/e2e 覆盖。

check_health() {
  health_probe_backend || return 1
  health_probe_entry || return 1
  health_probe_userscript_404 || return 1
  health_probe_unknown_api_problem || return 1
  echo "Health checks passed (healthz 200 + session 401 problem+json + userscript 404 + unknown-api 401 problem+json)."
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

  local nginx_site="${NGINX_SITE_NAME:-jufe-algo}"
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

  # 数据库不回滚：greenfield 迁移是加法的幂等版本化迁移，回滚只恢复二进制/配置，
  # 保持最后一次成功迁移的 schema；失败修复后重新发布即可（00 §8 回滚口径）。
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
for nginx_site_file in "${NGINX_SITE_NAME:-jufe-algo}" "${NGINX_SITE_NAME:-jufe-algo}-ssl"; do
  backup_path "/etc/nginx/sites-available/${nginx_site_file}" "${BACKUP_DIR}/nginx/${nginx_site_file}"
done
for snippet in locations.conf http.inc server.inc proxy.inc; do
  backup_path "/etc/nginx/snippets/${NGINX_SITE_NAME:-jufe-algo}-${snippet}" "${BACKUP_DIR}/nginx/${NGINX_SITE_NAME:-jufe-algo}-${snippet}"
done
for code in 413 429 502 504; do
  backup_path "/etc/nginx/problem/${code}.json" "${BACKUP_DIR}/nginx/problem/${code}.json"
done
# 只备份本 release 会安装/覆盖的 unit（greenfield 单服务 + 备份/巡检 timer）。
for unit in jufe-algo.service wust-db-backup.service wust-db-backup.timer jufe-algo-healthcheck.service jufe-algo-healthcheck.timer; do
  backup_path "/etc/systemd/system/${unit}" "${BACKUP_DIR}/systemd/${unit}"
done

# 备份完成后再武装 ERR trap：此前失败（preflight/备份自身）不会触发回滚。
trap rollback_release ERR

# 数据库迁移在 deploy-backend.sh 内完成（构建新二进制 → 停旧进程 → migrate → seed）：
# 库存在就 migrate、空库也 migrate；连续发布两次第二次是 no-op。迁移失败由 set -e
# 中止并触发上面的 ERR trap 回滚（只回滚二进制/配置，不操作数据库）。
echo "Deploying backend (migrate + seed + systemd install + /healthz gate)..."
bash "${script_dir}/deploy-backend.sh"

echo "Building frontend dist..."
(
  cd "${FRONTEND_DIR}"
  bash deploy/scripts/build-frontend.sh
)

# Nginx 的唯一来源是本仓 deploy/nginx/ 模板 + render-nginx.sh。前端仓的 v1
# deploy/nginx/* 与 deploy-frontend.sh 已删除（不再有两套反代实现、不再先装 v1 再覆盖）。
echo "Installing backend Nginx v2 templates..."
bash "${script_dir}/render-nginx.sh"

echo "Running health checks..."
run_sudo systemctl --no-pager --full status jufe-algo.service >/dev/null
run_sudo nginx -t >/dev/null
check_health

# 发布成功：解除回滚陷阱（清理旧备份失败不应触发回滚）。
trap - ERR

echo "Release deployment finished."
echo "Backup: ${BACKUP_DIR}"
echo "Health URL: ${HEALTH_URL}"
echo "Cleaning old backups under ${BACKUP_ROOT}..."
cleanup_backups