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
