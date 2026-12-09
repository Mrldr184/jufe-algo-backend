# =============================================================================
# W1-B27 · Nginx http 上下文块（greenfield v2）
#
# 由后端 deploy/scripts/render-nginx.sh 渲染进 /etc/nginx/snippets/<site>-http.inc，
# 站点模板在 `server { }` **之前** include（sites-enabled 文件本身处于 http 上下文）。
# Q10：Nginx 统一由后端渲染；前端 deploy-frontend.sh 只构建 dist，不写 Nginx。
# 这里只放 http 级指令：map / limit_req_zone / limit_req_status。
#
# 登录限流「只对 POST」的关键（H §9）：
#   map $request_method $login_key { default ""; POST $binary_remote_addr; }
#   limit_req_zone $login_key zone=algo_login ... —— key 为空时 nginx 不计数，
#   所以 GET /api/auth/session（前端每次进站都可能调用）不会被 5r/m 误伤。
# =============================================================================

map $request_method $login_key {
    default "";
    POST    $binary_remote_addr;
}

# 登录/认领/教师注册：5 次/分钟（只有 POST 带 key）。
limit_req_zone $login_key zone=algo_login:10m rate=5r/m;
# 插件 claim/token：5 次/分钟（location 里 burst 放宽到 15）。
limit_req_zone $binary_remote_addr zone=algo_plugin:10m rate=5r/m;
# 普通 API：30 次/秒，location 里 burst 60。
limit_req_zone $binary_remote_addr zone=algo_api:10m rate=30r/s;
limit_req_status 429;

# /healthz 只允许本机（含 ::1）访问；外网一律 404（W7-F04）。
# 值 1 表示放行到上游；0 由 locations 片段里的 if + return 404 处理。
# 不能依赖 SPA try_files 兜底：那会把健康检查变成 200 HTML，监控将永远看不到故障。
map $remote_addr $healthz_allowed {
    default   0;
    127.0.0.1 1;
    ::1       1;
}