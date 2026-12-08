# =============================================================================
# W1-B27 · HTTPS 站点模板（生产；greenfield v2）
# 渲染变量：${NGINX_SITE_NAME} ${DOMAIN} ${APP_ROOT} ${SSL_CERT_PATH}
#           ${SSL_KEY_PATH} ${ACME_WEBROOT} ${API_UPSTREAM} ${PROBLEM_JSON_ROOT}
# =============================================================================
include /etc/nginx/snippets/${NGINX_SITE_NAME}-http.inc;

# ACME HTTP-01 验证 + HTTP 跳 HTTPS
server {
    listen 80 default_server;
    listen [::]:80 default_server;
    server_name _;

    location /.well-known/acme-challenge/ {
        root ${ACME_WEBROOT};
    }

    location / {
        return 301 https://$host$request_uri;
    }
}

server {
    # 新版 nginx 推荐 listen + 独立 http2 指令（旧 listen ... http2 已 deprecated，会产生 warn）。
    listen 443 ssl;
    http2 on;
    server_name ${DOMAIN};

    ssl_certificate     ${SSL_CERT_PATH};
    ssl_certificate_key ${SSL_KEY_PATH};
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:${NGINX_SITE_NAME}:10m;
    ssl_session_timeout 10m;

    root ${APP_ROOT}/frontend/dist;
    index index.html;

    include /etc/nginx/snippets/${NGINX_SITE_NAME}-server.inc;

    # /api/ 直通 127.0.0.1:8000（路径不改写）、/userscript/ 静态、其余 SPA。
    include /etc/nginx/snippets/${NGINX_SITE_NAME}-locations.conf;
}
