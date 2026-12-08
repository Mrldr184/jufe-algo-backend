# =============================================================================
# W1-B27 · Nginx http 上下文块（greenfield v2）
#
# 由 deploy-frontend.sh 渲染进 /etc/nginx/snippets/<site>-http.inc，站点模板在
# `server { }` **之前** include（sites-enabled 文件本身处于 http 上下文）。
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