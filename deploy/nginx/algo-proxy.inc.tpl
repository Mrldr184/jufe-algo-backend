# Nginx 反代公共头（后端 render-nginx.sh 渲染 -> snippets/<site>-proxy.inc）。
#
# /api/ 直通：proxy_pass 不带 URI，Nginx 原样转发请求路径（不拼 /v1）。
proxy_http_version 1.1;
proxy_set_header Host $host;
proxy_set_header X-Real-IP $remote_addr;
# X-Forwarded-For 必须是「覆盖」而不是「追加」：$proxy_add_x_forwarded_for 会把
# 客户端自己发来的 XFF 原样拼在左边，后端若取最左值就能被伪造 IP（限流桶形同虚设）。
# 本部署是「同机单跳 Nginx → 127.0.0.1:8000」，$remote_addr 就是真实对端，
# 因此用 $remote_addr 覆盖，保证后端看到的最左值=真实客户端。
# 若将来前面再加 CDN/SLB：不要直接信任 XFF，改用 ngx_http_realip_module
# （set_real_ip_from <可信 CIDR> + real_ip_header X-Forwarded-For），仍保持覆盖语义。
proxy_set_header X-Forwarded-For $remote_addr;
proxy_set_header X-Forwarded-Proto $scheme;
# 请求 id 透传：Go 端优先使用入站 X-Request-ID 作为 trace_id（W1-B02）。
proxy_set_header X-Request-ID $request_id;
