# =============================================================================
# W1-B27 · Nginx http 上下文块（greenfield v2）
#
# 由后端 deploy/scripts/render-nginx.sh 渲染进 /etc/nginx/snippets/<site>-http.inc，
# 站点模板在 `server { }` **之前** include（sites-enabled 文件本身处于 http 上下文）。
# Q10：Nginx 统一由后端渲染；前端 deploy-frontend.sh 只构建 dist，不写 Nginx。
# 这里只放 http 级 map（入口不做 IP 限流，见 ADR-027）。
# =============================================================================

# /healthz 只允许本机（含 ::1）访问；外网一律 404（W7-F04）。
# 值 1 表示放行到上游；0 由 locations 片段里的 if + return 404 处理。
# 不能依赖 SPA try_files 兜底：那会把健康检查变成 200 HTML，监控将永远看不到故障。
map $remote_addr $healthz_allowed {
    default   0;
    127.0.0.1 1;
    ::1       1;
}
