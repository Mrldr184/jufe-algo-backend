# Nginx 反代公共头（deploy-frontend.sh 渲染 -> snippets/<site>-proxy.inc）。
#
# /api/ 直通：proxy_pass 不带 URI，Nginx 原样转发请求路径（不拼 /v1）。
proxy_http_version 1.1;
proxy_set_header Host $host;
proxy_set_header X-Real-IP $remote_addr;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Forwarded-Proto $scheme;
# 请求 id 透传：Go 端优先使用入站 X-Request-ID 作为 trace_id（W1-B02）。
proxy_set_header X-Request-ID $request_id;
