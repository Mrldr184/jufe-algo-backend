# =============================================================================
# W1-B27 · Nginx 共享 location 片段（greenfield v2）
#
# 由后端 deploy/scripts/render-nginx.sh 渲染进 /etc/nginx/snippets/<site>-locations.conf：
#   只替换 ${API_UPSTREAM} / ${PROBLEM_JSON_DIR}，nginx 自身的 $host/$remote_addr 必须原样保留。
#
# 与旧 locations.inc 的关键差异：
#   1. /api/ 直通 127.0.0.1:8000，**路径不改写**（旧模板拼 /v1，已废弃）；
#   2. 登录限流只对 POST：站点模板里的 map $request_method $login_key 让 GET
#      /api/auth/session 的 key 为空（空 key 不计入限流），不会被 5r/m 误伤；
#   3. 429/413/502/504 统一走 @problem_json + 固定 JSON 文件（RFC 9457）。
# =============================================================================

# ---- 健康检查：仅本机可访问；外网 404，绝不回落 SPA -------------------------
# /healthz 是内部探针（08 §2.17：本机/内网），外网拿不到版本与依赖状态；
# 必须用精确匹配 + 显式 return，避免被下面的 SPA try_files 兜底成 200 HTML。
location = /healthz {
    if ($healthz_allowed = 0) {
        return 404;
    }
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# ---- 认证入口：登录限流（zone 只对 POST 有 key） ------------------------------
# POST /api/auth/session：登录 5r/m（burst 5）；GET 同路径不计数（见站点模板的 map）。
location = /api/auth/session {
    limit_req zone=algo_login burst=5 nodelay;
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# 学生认领 / 教师注册：匿名写接口，按 IP 5r/m。
location = /api/auth/claim-registrations {
    limit_req zone=algo_login burst=5 nodelay;
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

location = /api/auth/teacher-registrations {
    limit_req zone=algo_login burst=5 nodelay;
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# ---- 插件公开入口：claim/token 5r/m + burst 15 -------------------------------
# 校队学生常共用同一 NAT 出口 IP，burst 放宽到 15 容忍多人同时首次授权。
location = /api/plugin/claims {
    limit_req zone=algo_plugin burst=15 nodelay;
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

location = /api/plugin/tokens {
    limit_req zone=algo_plugin burst=15 nodelay;
    proxy_pass http://${API_UPSTREAM};
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-proxy.inc;
}

# ---- 普通 API：30r/s + burst 60，长查询/导出放宽读超时 -----------------------
location /api/ {
    limit_req zone=algo_api burst=60 nodelay;
    proxy_pass http://${API_UPSTREAM};
    # 导出创建与长查询可能超过默认 60s（H §9）。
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
