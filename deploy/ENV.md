# deploy/ENV.md — 后端环境变量清单（W1-B27）

> 真相源：`internal/platform/config/config.go`（W1-B01 实际读取项）+ `docs/架构重构/附录/H-W0执行手册.md` §6。
> 生成日期：2026-12-08；**本文件与代码不一致时以代码为准**，并同步改本文件。
> 部署方式：`deploy/scripts/render-env.sh` 把 `deploy/.env`（运维手写）渲染成
> `<APP_ROOT>/conf/.env`（0600，systemd `EnvironmentFile`）；进程不读 YAML。

## 1. 必填 / 关键项

| 变量 | 必填 | 默认 | 读取方 | 说明 |
| --- | --- | --- | --- | --- |
| `DATABASE_URL` | **是** | — | config | PostgreSQL DSN；缺失启动 fail-fast。render-env 由 `POSTGRES_*` 组合（密码 URL 编码）。 |
| `DATA_DIR` | **prod 必填** | dev `./data` | config | uploads/exports 根。**APP_ENV=prod 时必须显式且绝对路径**（I-23），否则 fail-fast。 |
| `APP_ENV` | 否 | `dev` | config | `dev`/`prod`（其它值 fail-fast）；prod 强制 Secure Cookie。 |
| `TRUST_FORWARDED_FOR` | **prod 必须为 `true`** | `false` | cmd/server（限流） | 是否信任 `X-Forwarded-For` 的最左值作为客户端 IP。**prod 缺失或 `false` 时 preflight 直接失败**：Nginx 后面所有人 `RemoteAddr` 都是 `127.0.0.1`，登录 5r/m 会退化成「全站共用一个桶」。安全前提见 §6。 |
| `HTTP_ADDR` | 否 | `127.0.0.1:8000` | config | 后端监听；必须 host:port（Nginx 反代入口）。 |
| `METRICS_ADDR` | 否 | `127.0.0.1:9090` | config → metrics | Prometheus `/metrics`；**只允许 loopback**，非回环地址启动报错。 |

## 2. 可选运行参数

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `LOG_LEVEL` | `info` | debug/info/warn/error；非法值 fail-fast。 |
| `SESSION_COOKIE_NAME` | `jufe_sid` | ADR-001 会话 Cookie 名。 |
| `PLUGIN_MIN_PROTOCOL` | `1` | 插件协议最低版本（426 闸门，W3 使用）。 |
| `UPLOAD_DIR` | `$DATA_DIR/uploads` | CUL 独占（文化图片）。 |
| `EXPORT_DIR` | `$DATA_DIR/exports` | EXP 独占（导出 ZIP）。 |
| `DB_MAX_CONNS` | `10` | pgxpool 最大连接数（W1-B04）。 |
| `DB_MIN_CONNS` | `1` | pgxpool 最小空闲连接；必须 ≤ MAX。 |
| `DB_LOCK_TIMEOUT` | `4s` | 池级 `lock_timeout`（03 §1.2 要求 3~5s）；范围 1s~30s。 |

## 3. 仅 seed 读取（W1-B19 起）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `BOOTSTRAP_ADMIN_USERNAME` | `jufe_admin` | 初始管理员用户名（幂等创建）。 |
| `BOOTSTRAP_ADMIN_PASSWORD` | — | 一次性密码；**不落库明文、不打印日志**；缺失时 seed 拒绝执行。 |
| `BOOTSTRAP_ADMIN_NAME` | `管理员` | 展示名。 |

## 4. 部署脚本自用（进程不读）

以下变量只被 `deploy/scripts/*` 使用，渲染进 conf/.env 前会被转换或忽略：

| 变量 | 用途 |
| --- | --- |
| `APP_ROOT` / `APP_USER` | 部署根目录 / 运行账号（systemd User、文件属主）。 |
| `POSTGRES_HOST/PORT/USER/PASSWORD/DB` | 组合 `DATABASE_URL` 的原料（不直接进 conf/.env）。 |
| `SERVER_HTTP_ADDR` | 旧命名；render-env 映射为 `HTTP_ADDR`。 |
| `SSL_CERT_PATH` / `SSL_KEY_PATH` / `ACME_WEBROOT` | Nginx HTTPS 站点渲染（`render-nginx.sh`）。 |
| `NGINX_SITE_NAME` / `NGINX_PORT` / `DOMAIN` | Nginx 站点名/端口/域名。 |
| `API_UPSTREAM` | Nginx → 后端地址；默认 `127.0.0.1:$(server_http_port)`。 |
| `BACKUP_*` / `DB_BACKUP_*` | 发版备份与数据库备份保留策略。 |

## 5. 启动失败对照（fail-fast 信息）

| 现象 | 原因 |
| --- | --- |
| `DATABASE_URL is required ...` | 未设置/为空。 |
| `DATA_DIR is required when APP_ENV=prod ...` | prod 未显式给 DATA_DIR，或给了相对路径。 |
| `invalid APP_ENV ...` | APP_ENV 不是 dev/prod。 |
| `invalid LOG_LEVEL ...` | LOG_LEVEL 不在白名单。 |
| `invalid listen address ...` | HTTP_ADDR/METRICS_ADDR 不是 host:port。 |
| `invalid database pool configuration ...` | DB_MIN_CONNS > DB_MAX_CONNS 或 lock_timeout 越界。 |
| `METRICS_ADDR ... metrics must stay on loopback` | METRICS_ADDR 指向非回环地址。 |

## 6. 客户端 IP 与限流（部署侧）

限流 key 取哪种 IP 由 `TRUST_FORWARDED_FOR` 决定，两种形态**不能混用**：

| 形态 | 变量 | 后端看到的 IP | 适用 |
| --- | --- | --- | --- |
| 直连（开发/本机） | `TRUST_FORWARDED_FOR=false`（默认） | `RemoteAddr`，**忽略**一切转发头 | 本地起 `serve`、无反向代理 |
| Nginx 之后（生产） | `TRUST_FORWARDED_FOR=true` | `X-Forwarded-For` **最左值** | 本仓 deploy 拓扑（同机单跳） |

生产链路的证据（都在本仓、可复核）：

1. `deploy/nginx/algo-proxy.inc.tpl`：`proxy_set_header X-Forwarded-For $remote_addr;` —— **覆盖**语义，
   客户端自己发的 XFF 会被丢掉，后端最左值=真实对端；
2. 同一个文件里 `proxy_set_header X-Real-IP $remote_addr;` 作为第二份可核对来源；
3. **不要**改成 `$proxy_add_x_forwarded_for`：那是「追加」，客户端伪造的 XFF 会留在最左边，
   后端取最左值即可被伪造 IP 反复绕过限流（`check-nginx.sh` 会断言这一行不被改回）；
4. Nginx 边缘另有独立限流（`algo-http.inc.tpl`）：登录/认领/教师注册 `5r/m`、插件 `5r/m`、普通 API `30r/s`，
   全部以 `$binary_remote_addr`（真实对端）为 key —— **不依赖任何请求头**，所以即使应用层 key 被绕过，
   边缘仍按真实 IP 兜底；应用层的作用是补「IP+账号」维度和非 Nginx 部署的正确性。

若将来前面加 CDN/SLB：不要在应用侧直接信任 XFF，也不要把 Nginx 改回追加语义；
应在 Nginx 启用 `ngx_http_realip_module`（`set_real_ip_from <可信 CIDR>` + `real_ip_header X-Forwarded-For`），
让 `$remote_addr` 变成真实客户端后，继续保持「覆盖」写法。
