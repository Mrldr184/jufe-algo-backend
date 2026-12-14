# =============================================================================
# W1-B27 · Nginx server 上下文块（greenfield v2）
#
# 由后端 deploy/scripts/render-nginx.sh 渲染进 /etc/nginx/snippets/<site>-server.inc，站点模板在
# `server { }` **内部** include。这里放 server 级指令：错误页、problem 文件、
# 安全头、请求体上限。
# 替换变量：${PROBLEM_JSON_ROOT}
# =============================================================================

# 错误页统一 problem+json（RFC 9457 / 《接口怎么走》 #2 / 15 ）。
# 说明：《本地跑起来》 写的是 error_page ... = @problem_json；带 "=" 会把响应码改写成内部跳转的
# 结果（静态文件为 200），所以这里用「不带 = 的 error_page -> 内部静态文件」，保留
# 413/502/504 原状态码。应用返回的 429（业务配额）不在这里拦截，原样透传。
# trace_id 不由 Nginx 生成，Go 日志用 $request_id 关联。
error_page 413 /problem/413.json;
error_page 502 /problem/502.json;
error_page 504 /problem/504.json;

# 静态 problem 文件：internal 只允许 error_page 内部跳转访问。
location ^~ /problem/ {
    internal;
    # 清空继承的 mime.types（否则 .json 会被识别成 application/json），
    # 再用 default_type 统一成 problem+json。
    types { }
    default_type application/problem+json;
    root ${PROBLEM_JSON_ROOT};
}

# 安全响应头（always：错误响应也带）。CSP 按现状不设（前端尚未收口 inline style/script，
# 见 《部署与运维》 与 《本地跑起来》「安全头按现状」）。
add_header X-Content-Type-Options nosniff always;
add_header X-Frame-Options SAMEORIGIN always;
add_header Referrer-Policy strict-origin-when-cross-origin always;
# HSTS：HTTPS 站点的浏览器才生效；IP 证书场景浏览器会忽略，无副作用。
add_header Strict-Transport-Security "max-age=31536000" always;

# 名单/图片上传与插件分页上传：8m（《本地跑起来》）。
client_max_body_size 8m;
