# =============================================================================
# W1-B27 · 明文站点模板（未启用 HTTPS / 本地演练用；greenfield v2）
# 渲染变量：${NGINX_SITE_NAME} ${DOMAIN} ${NGINX_PORT} ${APP_ROOT}
# =============================================================================
include /etc/nginx/snippets/${NGINX_SITE_NAME}-http.inc;

server {
    listen ${NGINX_PORT};
    server_name ${DOMAIN};

    root ${APP_ROOT}/frontend/dist;
    index index.html;

    include /etc/nginx/snippets/${NGINX_SITE_NAME}-server.inc;

    # /api/ 直通 127.0.0.1:8000（路径不改写）、/userscript/ 静态、其余 SPA。
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-locations.conf;
}
