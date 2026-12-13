#!/usr/bin/env bash
# shellcheck disable=SC2016 # single-quoted nginx $variables are intentional in this script
# =============================================================================
# deploy/scripts/check-nginx.sh — 本地校验 W1-B27 Nginx 模板（不碰服务器）
#
# 用法：
#   bash deploy/scripts/check-nginx.sh              # 语法校验（明文 + HTTPS 两套站点）
#   bash deploy/scripts/check-nginx.sh --smoke      # 额外做 413/502 problem JSON 实测
#
# 原理：把 deploy/nginx/ 模板用测试值 envsubst 渲染成一套临时 nginx 配置，挂进
#   nginx:alpine 容器跑 nginx -t（--smoke 时再起容器 + 本地 HTTP 上游做真实请求断言）。
# 不连生产、不改本机 nginx、不需要 root。
# =============================================================================
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_dir="$(cd "${script_dir}/../.." && pwd)"
tpl_dir="${repo_dir}/deploy/nginx"
smoke=0
[[ "${1:-}" == "--smoke" ]] && smoke=1

IMAGE="${NGINX_TEST_IMAGE:-nginx:alpine}"
SITE="algo-test"
API_UPSTREAM="127.0.0.1:18000"
PROBLEM_JSON_ROOT="/etc/nginx/problem-root"

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

die() { echo "ERROR: $*" >&2; exit 1; }
command -v docker >/dev/null 2>&1 || die "docker not found (needed for nginx:alpine)"

# Docker Desktop on Windows cannot bind-mount MSYS paths (/tmp/...); convert to a
# Windows path when cygpath exists. On Linux this is a no-op.
hostpath() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

# Only substitute our own template variables; nginx runtime variables
# ($host/$request_method/...) must stay intact. envsubst without an explicit
# whitelist would blank every $var, including the map key expression.
render() { # render <tpl> <out>
  local tpl="$1" out="$2"
  [[ -f "${tpl}" ]] || die "missing template: ${tpl}"
  # Values below are CONTAINER paths: the rendered config is meant to be read
  # inside the nginx:alpine container (mounted at /etc/nginx/...).
  # MSYS2_ENV_CONV_EXCL stops Git Bash from rewriting POSIX-looking env values
  # into Windows paths when envsubst (a native mingw binary) is launched.
  export MSYS2_ENV_CONV_EXCL='SITE;DOMAIN;NGINX_PORT;APP_ROOT;API_UPSTREAM;PROBLEM_JSON_ROOT;ACME_WEBROOT;NGINX_SITE_NAME;SSL_CERT_PATH;SSL_KEY_PATH'
  export SITE DOMAIN NGINX_PORT APP_ROOT API_UPSTREAM PROBLEM_JSON_ROOT ACME_WEBROOT
  export NGINX_SITE_NAME SSL_CERT_PATH SSL_KEY_PATH
  DOMAIN="localhost"; NGINX_PORT="8088"; APP_ROOT="/srv/app"
  ACME_WEBROOT="/var/www/certbot"; NGINX_SITE_NAME="${SITE}"
  SSL_CERT_PATH="/etc/nginx/ssl/server.crt"; SSL_KEY_PATH="/etc/nginx/ssl/server.key"
  envsubst '${SITE} ${DOMAIN} ${NGINX_PORT} ${APP_ROOT} ${API_UPSTREAM} ${PROBLEM_JSON_ROOT} ${ACME_WEBROOT} ${NGINX_SITE_NAME} ${SSL_CERT_PATH} ${SSL_KEY_PATH}' \
    < "${tpl}" > "${out}"
}

# --- 1. 渲染模板 -------------------------------------------------------------
mkdir -p "${work}/snippets" "${work}/sites" "${work}/ssl" "${work}/problem-root/problem"
render "${tpl_dir}/algo-http.inc.tpl"              "${work}/snippets/${SITE}-http.inc"
render "${tpl_dir}/algo-server.inc.tpl"            "${work}/snippets/${SITE}-server.inc"
render "${tpl_dir}/algo-locations.conf.tpl"       "${work}/snippets/${SITE}-locations.conf"
render "${tpl_dir}/algo-proxy.inc.tpl"            "${work}/snippets/${SITE}-proxy.inc"
render "${tpl_dir}/algo-site-http.conf.tpl"       "${work}/sites/${SITE}.conf"
render "${tpl_dir}/algo-site-ssl.conf.tpl"        "${work}/sites/${SITE}-ssl.conf"
cp "${tpl_dir}"/problem/*.json                    "${work}/problem-root/problem/"

# 自签证书（仅语法校验用；不参与任何真实流量）。
# 用 -config 而不是 -subj：Git Bash/MSYS 会把 "/CN=..." 当路径改写（跨平台坑）。
cat > "${work}/ssl/req.cnf" <<'CNF'
[req]
distinguished_name = dn
x509_extensions = v3_req
prompt = no
[dn]
CN = localhost
[v3_req]
basicConstraints = CA:FALSE
subjectAltName = DNS:localhost,IP:127.0.0.1
CNF
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -config "${work}/ssl/req.cnf" \
  -keyout "${work}/ssl/server.key" -out "${work}/ssl/server.crt" >/dev/null 2>&1

cat > "${work}/nginx.conf" <<'CONF'
worker_processes 1;
error_log /dev/stderr warn;
pid /tmp/nginx.pid;
events { worker_connections 64; }
http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    access_log off;
    include /etc/nginx/conf.d/*.conf;
}
CONF

# --- 2. nginx -t（两套站点各测一次）-----------------------------------------
for site_file in "${SITE}.conf" "${SITE}-ssl.conf"; do
  mkdir -p "${work}/conf.d"
  rm -f "${work}/conf.d/"*.conf
  cp "${work}/sites/${site_file}" "${work}/conf.d/site.conf"
  echo "Checking ${site_file} ..."
  docker run --rm \
    -v "$(hostpath "${work}/nginx.conf"):/etc/nginx/nginx.conf:ro" \
    -v "$(hostpath "${work}/conf.d"):/etc/nginx/conf.d:ro" \
    -v "$(hostpath "${work}/snippets"):/etc/nginx/snippets:ro" \
    -v "$(hostpath "${work}/problem-root"):/etc/nginx/problem-root:ro" \
    -v "$(hostpath "${work}/ssl"):/etc/nginx/ssl:ro" \
    "${IMAGE}" nginx -t
done
echo "nginx -t OK（http 与 ssl 两套站点）"

# --- 3. 静态规则断言（纯文本，不依赖容器）----------------------------------
# 渲染后上游已替换成实际地址；断言 proxy_pass 不带 URI（即不拼 /v1）。
grep -q "proxy_pass http://${API_UPSTREAM};" "${work}/snippets/${SITE}-locations.conf" \
  || die "locations snippet must proxy_pass without URI (no /v1 rewrite)"
if grep -qE 'proxy_pass http://[^;]*/v1' "${work}/snippets/${SITE}-locations.conf"; then
  die "locations snippet still rewrites to /v1"
fi
# 入口限流已删除（ADR-027）：渲染产物里不得再出现 limit_req / limit_req_zone / limit_req_status，
# 也不得再有静态 429 错误页（业务配额的 429 由 Go 返回并原样透传）。
if grep -Eq 'limit_req(_zone|_status)?[[:space:]]' "${work}/snippets/${SITE}-http.inc" \
  "${work}/snippets/${SITE}-locations.conf"; then
  die "entry rate limiting must be removed from the nginx templates (limit_req*)"
fi
if grep -q 'error_page 429' "${work}/snippets/${SITE}-server.inc"; then
  die "429 static problem page must be removed; application business-quota 429 must pass through"
fi
grep -q 'default_type application/problem+json;' "${work}/snippets/${SITE}-server.inc" \
  || die "problem files must be served as application/problem+json"
grep -q 'try_files $uri =404;' "${work}/snippets/${SITE}-locations.conf" \
  || die "userscript must 404 instead of SPA fallback"
# 油猴脚本是 UTF-8；响应缺 charset 时 Safari（中文环境）按 GBK 解码，元信息与中文 UI 乱码。
# .js 的 Content-Type 是 application/javascript（charset_types 默认含此项），
# 声明 charset 后 nginx 才会补 "; charset=utf-8"，所以这里断言渲染产物里的生效指令。
userscript_location="$(awk '/^location \/userscript\/ \{/,/^}/' "${work}/snippets/${SITE}-locations.conf")"
[[ -n "${userscript_location}" ]] || die "missing location /userscript/ (static userscripts)"
printf '%s\n' "${userscript_location}" | grep -qE '^[[:space:]]*charset utf-8;' \
  || die "userscript location must declare charset utf-8 (Content-Type must carry ; charset=utf-8)"
printf '%s\n' "${userscript_location}" | grep -qE '^[[:space:]]*application/javascript js;' \
  || die "userscript location must keep the js -> application/javascript mapping"
echo "userscript charset OK（/userscript/ 声明 charset utf-8，.user.js/.meta.js 的 Content-Type 带 charset）"
# 健康检查门禁（W7-F04）：map 放行本机、location 显式 return 404 + proxy_pass，
# 且不能被 SPA 兜底。这里断言渲染产物里的生效指令。
grep -q 'map $remote_addr $healthz_allowed' "${work}/snippets/${SITE}-http.inc" \
  || die "missing map \$healthz_allowed (local-only /healthz)"
healthz_location="$(awk '/location = \/healthz \{/,/^}/' "${work}/snippets/${SITE}-locations.conf")"
[[ -n "${healthz_location}" ]] || die "missing location = /healthz (healthz must not fall back to SPA)"
printf '%s\n' "${healthz_location}" | grep -q 'if ($healthz_allowed = 0)' \
  || die "healthz location must deny non-loopback sources"
printf '%s\n' "${healthz_location}" | grep -q 'return 404;' \
  || die "healthz location must return 404 for non-loopback sources"
printf '%s\n' "${healthz_location}" | grep -qF "proxy_pass http://${API_UPSTREAM};" \
  || die "healthz location must proxy to the backend for loopback"
echo "healthz guard OK（仅本机放行、外网 404、精确匹配先于 SPA）"
# 反向代理头：X-Forwarded-For 统一用 $remote_addr 覆盖（不追加客户端自带值）。
# 入口限流已删除，当前没有代码消费 XFF；保留覆盖语义 + 断言，避免未来误用可伪造的最左值。
#
# 断言只看**生效指令**：渲染产物里的注释行（模板特意写了警告文字）既不能触发误报，
# 也不能被用来「假装有覆盖」——所以先剥掉注释行再判。
proxy_snippet="${work}/snippets/${SITE}-proxy.inc"
[[ -f "${proxy_snippet}" ]] || die "missing rendered proxy snippet: ${proxy_snippet}"
effective_proxy="$(grep -v '^[[:space:]]*#' "${proxy_snippet}")"

if ! printf '%s\n' "${effective_proxy}" | grep -qF 'proxy_set_header X-Forwarded-For $remote_addr;'; then
  die "proxy snippet must OVERWRITE X-Forwarded-For with \$remote_addr (effective directive, not a comment)"
fi
if printf '%s\n' "${effective_proxy}" | grep -qF 'proxy_add_x_forwarded_for'; then
  die "proxy snippet must not append client-supplied X-Forwarded-For (spoofable leftmost value)"
fi
if ! printf '%s\n' "${effective_proxy}" | grep -qF 'proxy_set_header X-Real-IP $remote_addr;'; then
  die "proxy snippet must forward X-Real-IP"
fi
echo "static assertions OK（/api 直通、无入口限流、problem 错误页、userscript 404 + charset、XFF 覆盖语义）"

# --- 4. 可选：413 / 502 problem JSON 实测 ------------------------------------
if (( smoke == 1 )); then
  bash "${script_dir}/check-nginx-smoke.sh" "${work}"
fi

echo "check-nginx: PASS"