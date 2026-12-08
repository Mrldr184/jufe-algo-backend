#!/usr/bin/env bash
# =============================================================================
# deploy/scripts/check-nginx-smoke.sh — 429/413/502 problem JSON 实测（本地容器）
#
# 由 check-nginx.sh --smoke 调用；参数 1 是 check-nginx.sh 建好的渲染目录。
# 起一个 nginx:alpine 容器（内含本地 mock 上游），用 curl 断言：
#   1) GET /api/auth/session 连发 10 次不会被 5r/m 误伤（POST-only 限流的关键验证）；
#   2) 连续 POST /api/auth/session 超过 burst 后返回 429 + application/problem+json；
#   3) 超过 8m 的请求体返回 413 + application/problem+json；
#   4) 上游不可达返回 502 + application/problem+json；
#   5) /userscript/不存在.js 返回 404 且不是 SPA HTML。
# 不连生产、不改本机 nginx。
# =============================================================================
set -euo pipefail

work="${1:?usage: check-nginx-smoke.sh <rendered-workdir>}"
IMAGE="${NGINX_TEST_IMAGE:-nginx:alpine}"
SITE="algo-test"
HOST_PORT="${SMOKE_PORT:-18088}"

die() { echo "ERROR: $*" >&2; exit 1; }
curl_bin="$(command -v curl)" || die "curl not found"
# Windows Docker Desktop cannot bind-mount MSYS paths; convert when possible.
hostpath() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else printf '%s' "$1"; fi
}

# mock 上游：同容器内的 18000 端口，返回 200。
cat > "${work}/conf.d/zz-smoke.conf" <<'CONF'
server {
    listen 18000;
    location / { return 200 'upstream-ok'; }
}
# 独立测试 server：502 专用（proxy 到关闭端口）；其余断言走真实站点配置。
server {
    listen 18089;
    include /etc/nginx/snippets/algo-test-server.inc;
    location /dead {
        proxy_pass http://127.0.0.1:9;
    }
}
CONF

mkdir -p "${work}/conf.d"
cp "${work}/sites/${SITE}.conf" "${work}/conf.d/site.conf"
rm -f "${work}/conf.d/smoke-only.conf"
# 把 mock/502 server 与站点一起 include（conf.d/*.conf）。
container="$(docker run -d --rm -p "${HOST_PORT}:8088" -p 18089:18089 \
  -v "$(hostpath "${work}/nginx.conf"):/etc/nginx/nginx.conf:ro" \
  -v "$(hostpath "${work}/conf.d"):/etc/nginx/conf.d:ro" \
  -v "$(hostpath "${work}/snippets"):/etc/nginx/snippets:ro" \
  -v "$(hostpath "${work}/problem-root"):/etc/nginx/problem-root:ro" \
  "${IMAGE}" nginx -g 'daemon off;')"
trap 'docker rm -f "${container}" >/dev/null 2>&1 || true' EXIT

base="http://127.0.0.1:${HOST_PORT}"
for _ in $(seq 1 50); do
  if "${curl_bin}" -s -o /dev/null --max-time 1 "${base}/api/health-probe"; then break; fi
  sleep 0.2
done

assert_problem_json() { # assert_problem_json <label> <url> <expected-status> <extra-curl-args...>
  local label="$1" url="$2" want="$3"; shift 3
  local hdr body code ctype
  hdr="${work}/resp.hdr"; body="${work}/resp.body"
  code="$("${curl_bin}" -s -o "${body}" -D "${hdr}" -w '%{http_code}' --max-time 10 "$@" "${url}" || true)"
  [[ "${code}" == "${want}" ]] || die "${label}: HTTP ${code}, want ${want} (${url})"
  ctype="$(tr -d '\r' < "${hdr}" | awk -F': ' 'tolower($1)=="content-type"{print $2; exit}')"
  [[ "${ctype}" == application/problem+json ]] || die "${label}: content-type '${ctype}', want application/problem+json"
  grep -q '"code"' "${body}" || die "${label}: body missing code: $(head -c 200 "${body}")"
  echo "  OK ${label}: HTTP ${code} + application/problem+json"
}

# 1) GET 不计数：10 次都应 200（不会被 429 误伤）。
for i in $(seq 1 10); do
  code="$("${curl_bin}" -s -o /dev/null -w '%{http_code}' --max-time 5 "${base}/api/auth/session" || true)"
  [[ "${code}" == "200" ]] || die "GET /api/auth/session #${i} = HTTP ${code}, want 200 (POST-only limit)"
done
echo "  OK GET /api/auth/session x10: 200（未被登录限流误伤）"

# 2) POST 连续超过 burst 5 -> 429。
got429=0
for i in $(seq 1 8); do
  code="$("${curl_bin}" -s -o /dev/null -w '%{http_code}' -X POST -d '{}' --max-time 5 "${base}/api/auth/session" || true)"
  if [[ "${code}" == "429" ]]; then got429=1; break; fi
done
(( got429 == 1 )) || die "POST /api/auth/session x8 never returned 429"
assert_problem_json "429 rate limit" "${base}/api/auth/session" 429 -X POST -d '{}'

# 3) 413：请求体超过 8m。用实体文件（Git Bash 的 curl 读不了进程替换 /dev/fd）。
head -c 9437184 /dev/zero > "${work}/big.bin"
( cd "${work}" && assert_problem_json "413 body too large" "${base}/api/upload-probe" 413 \
    -X POST --data-binary @big.bin )

# 4) 502：上游不可达（18089 的 /dead 代理到关闭端口）。
assert_problem_json "502 bad gateway" "http://127.0.0.1:18089/dead" 502

# 5) /userscript/ 不存在 -> 404，且不能是 SPA HTML。
code="$("${curl_bin}" -s -o "${work}/us.body" -w '%{http_code}' --max-time 5 "${base}/userscript/not-found.js" || true)"
[[ "${code}" == "404" ]] || die "userscript missing = HTTP ${code}, want 404"
grep -qi 'id="app"' "${work}/us.body" && die "userscript 404 fell back to SPA index.html"
echo "  OK /userscript/not-found.js: 404（未回落 SPA）"

echo "check-nginx-smoke: PASS（429/413/502 problem+json + POST-only 限流 + userscript 404）"