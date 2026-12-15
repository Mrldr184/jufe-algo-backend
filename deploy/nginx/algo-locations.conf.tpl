# =============================================================================
# W1-B27 · Nginx 共享 location 片段（greenfield v2）
#
# 由后端 deploy/scripts/render-nginx.sh 渲染进 /etc/nginx/snippets/<site>-locations.conf：
#   只替换 ${API_UPSTREAM} / ${PROBLEM_JSON_ROOT}，nginx 自身的 $host/$remote_addr 必须原样保留。
#
# 与旧 locations.inc 的关键差异：
#   1. /api/ 直通 127.0.0.1:8000，**路径不改写**（旧模板拼 /v1，已废弃）；
#   2. 入口不做 IP 限流（ADR-027）；仅导出业务配额由 Go 返回 429（广播无配额），Nginx 原样透传；
#   3. 413/502/504 统一走 @problem_json + 固定 JSON 文件（RFC 9457）。
# =============================================================================

# ---- 健康检查：仅本机可访问；外网 404，绝不回落 SPA -------------------------
# /healthz 是内部探针（《部署与运维》：本机/内网），外网拿不到版本与依赖状态；
# 必须用精确匹配 + 显式 return，避免被下面的 SPA try_files 兜底成 200 HTML。
location = /healthz {
    if ($healthz_allowed = 0) {
        return 404;
    }
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# ---- API：直通 Go（入口不限流；长查询/导出放宽读超时）----------------------
location /api/ {
    proxy_pass http://${API_UPSTREAM};
    # 导出创建与长查询可能超过默认 60s（《本地跑起来》）。
    proxy_read_timeout 120s;
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# ---- 插件静态资源：必须 404 而不是 SPA 外壳 ---------------------------------
# 油猴把 200 HTML 当脚本加载会静默失败；try_files 不落 /index.html。
location /userscript/ {
    try_files $uri =404;
    # 脚本更新靠 @version 比对，禁止缓存。
    expires -1;
    types {
        application/javascript js;
    }
    # 脚本文件本身是 UTF-8；响应缺 charset 时 Safari 中文环境按 GBK 解码，
    # 元信息与中文 UI 全乱码。application/javascript 在 charset_types 默认列表内。
    charset utf-8;
}

# /userscript（无尾斜杠）是前端「插件安装说明」SPA 路由；上面的静态前缀只吃 /userscript/。
# 不加精确匹配时，下面 SPA 的 $uri/ 会把它 301 到 /userscript/，再被静态块 404。
location = /userscript {
    try_files /index.html =404;
}

# ---- SPA 兜底：前端构建产物 ------------------------------------------------
location / {
    try_files $uri $uri/ /index.html;
}
