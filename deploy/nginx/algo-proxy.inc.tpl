# Nginx 反代公共头（后端 render-nginx.sh 渲染 -> snippets/<site>-proxy.inc）。
#
# /api/ 直通：proxy_pass 不带 URI，Nginx 原样转发请求路径（不拼 /v1）。
proxy_http_version 1.1;
proxy_set_header Host $host;
proxy_set_header X-Real-IP $remote_addr;
# X-Forwarded-For 必须是「覆盖」而不是「追加」：$proxy_add_x_forwarded_for 会把
# 客户端自己发来的值原样拼在左边。入口限流已删除（ADR-027），当前没有代码消费 XFF；
# 仍保留覆盖语义，避免将来误用可伪造的最左值。本部署是「同机单跳 Nginx →
# 127.0.0.1:8000」，$remote_addr 就是真实对端。若将来前面再加 CDN/SLB：不要直接
# 信任 XFF，改用 ngx_http_realip_module（set_real_ip_from + real_ip_header）。
proxy_set_header X-Forwarded-For $remote_addr;
proxy_set_header X-Forwarded-Proto $scheme;
# 请求 id 透传：Go 端优先使用入站 X-Request-ID 作为 trace_id（W1-B02）。
proxy_set_header X-Request-ID $request_id;
