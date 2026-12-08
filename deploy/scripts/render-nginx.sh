#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/render-nginx.sh — 渲染并安装 W1-B27 Nginx v2 模板
#
# 模板在 deploy/nginx/（greenfield 真相源，替代旧 locations.inc 的 /v1 拼路径写法）：
#   algo-http.inc.tpl      -> /etc/nginx/snippets/<site>-http.inc      （http 上下文：map/limit_req_zone）
#   algo-server.inc.tpl    -> /etc/nginx/snippets/<site>-server.inc    （server 上下文：problem 错误页/安全头）
#   algo-locations.conf.tpl-> /etc/nginx/snippets/<site>-locations.conf（/api/ 直通、/userscript/、SPA）
#   algo-proxy.inc.tpl     -> /etc/nginx/snippets/<site>-proxy.inc     （反代公共头）
#   algo-site-{http,ssl}.conf.tpl -> /etc/nginx/sites-available/<site>[-ssl]
#   problem/*.json         -> /etc/nginx/problem/{413,429,502,504}.json
#
# 幂等；渲染后先 nginx -t 再 reload（失败保留旧配置，不会整站挂掉）。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

load_env

require_command envsubst
require_command nginx
require_command sudo

deploy_root="${deploy_dir}"
tpl_dir="${deploy_root}/nginx"
site="${NGINX_SITE_NAME:-jufe-algo}"
snippet_dir="/etc/nginx/snippets"
site_dir="/etc/nginx/sites-available"
enabled_dir="/etc/nginx/sites-enabled"
problem_root="/etc/nginx"
problem_dir="${problem_root}/problem"

API_UPSTREAM="${API_UPSTREAM:-127.0.0.1:$(server_http_port)}"
PROBLEM_JSON_ROOT="${PROBLEM_JSON_ROOT:-${problem_root}}"
DOMAIN="${DOMAIN:-_}"
NGINX_PORT="${NGINX_PORT:-8088}"
ACME_WEBROOT="${ACME_WEBROOT:-/var/www/certbot}"
export API_UPSTREAM PROBLEM_JSON_ROOT DOMAIN NGINX_PORT ACME_WEBROOT
export NGINX_SITE_NAME="${site}" APP_ROOT SSL_CERT_PATH SSL_KEY_PATH

render() { # render <tpl> <dst-mode> <dst>
  local tpl="$1" mode="$2" dst="$3" tmp
  [[ -f "${tpl}" ]] || { echo "ERROR: missing template ${tpl}" >&2; exit 1; }
  tmp="$(mktemp)"
  # shellcheck disable=SC2016
  envsubst '${API_UPSTREAM} ${PROBLEM_JSON_ROOT} ${DOMAIN} ${NGINX_PORT} ${ACME_WEBROOT} ${NGINX_SITE_NAME} ${APP_ROOT} ${SSL_CERT_PATH} ${SSL_KEY_PATH}'     < "${tpl}" > "${tmp}"
  run_sudo install -m "${mode}" "${tmp}" "${dst}"
  rm -f "${tmp}"
}

echo "Rendering Nginx templates (site=${site}, api_upstream=${API_UPSTREAM})..."
run_sudo install -d -m 0755 "${snippet_dir}" "${site_dir}" "${problem_dir}"

render "${tpl_dir}/algo-http.inc.tpl"            0644 "${snippet_dir}/${site}-http.inc"
render "${tpl_dir}/algo-server.inc.tpl"          0644 "${snippet_dir}/${site}-server.inc"
render "${tpl_dir}/algo-proxy.inc.tpl"           0644 "${snippet_dir}/${site}-proxy.inc"
render "${tpl_dir}/algo-locations.conf.tpl"      0644 "${snippet_dir}/${site}-locations.conf"

ssl_enabled=0
if [[ -n "${SSL_CERT_PATH:-}" && -n "${SSL_KEY_PATH:-}" && -f "${SSL_CERT_PATH}" && -f "${SSL_KEY_PATH}" ]]; then
  ssl_enabled=1
fi

if (( ssl_enabled == 1 )); then
  render "${tpl_dir}/algo-site-ssl.conf.tpl" 0644 "${site_dir}/${site}-ssl"
  run_sudo install -d -m 0755 "${ACME_WEBROOT}/.well-known/acme-challenge"
  run_sudo ln -sfn "${site_dir}/${site}-ssl" "${enabled_dir}/${site}-ssl"
  run_sudo rm -f "${enabled_dir}/${site}"
  if [[ -e "${enabled_dir}/default" ]]; then
    run_sudo rm -f "${enabled_dir}/default"
  fi
  echo "Installed HTTPS site (cert configured)."
else
  render "${tpl_dir}/algo-site-http.conf.tpl" 0644 "${site_dir}/${site}"
  run_sudo ln -sfn "${site_dir}/${site}" "${enabled_dir}/${site}"
  run_sudo rm -f "${enabled_dir}/${site}-ssl"
  echo "Installed plaintext site on ${NGINX_PORT} (SSL_CERT_PATH/SSL_KEY_PATH not configured)."
fi

# problem JSON 固定文件（RFC 9457）。trace_id 留空：Nginx 不能动态生成，
# 由 Go 日志用请求 id 关联（H §9）。
for code in 413 429 502 504; do
  run_sudo install -m 0644 "${tpl_dir}/problem/${code}.json" "${problem_dir}/${code}.json"
done

run_sudo nginx -t
run_sudo systemctl reload nginx
echo "Nginx v2 templates installed and reloaded."
