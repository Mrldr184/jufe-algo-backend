# deploy/ENV.md — 后端环境变量清单（greenfield）

> 真相源：`internal/platform/config/config.go`（实际读取项）+ [部署与运维](../docs/部署与运维.md)（发布与迁移的实际步骤）。
> **本文件与代码不一致时以代码为准**，并同步改本文件。
> 部署方式：`deploy/scripts/render-env.sh` 把 `deploy/.env`（运维手写）渲染成
> `<APP_ROOT>/conf/.env`（0600，systemd **唯一** `EnvironmentFile`）；进程不读 YAML。
> 「示例 = preflight 校验 = 代码读取」三方一致：只列代码真正会读、或部署脚本真正会用的键。

## 1. 必填 / 关键项（进程读取）

| 变量 | 必填 | 默认 | 读取方 | 说明 |
| --- | --- | --- | --- | --- |
| `DATABASE_URL` | **是** | — | config | PostgreSQL DSN；缺失启动 fail-fast。render-env 由 `POSTGRES_*` 组合（密码 URL 编码）。 |
| `DATA_DIR` | **prod 必填** | dev `./data` | config | uploads/exports 根。**APP_ENV=prod 时必须显式且绝对路径**（I-23），否则 fail-fast。 |
| `APP_ENV` | 否 | `dev` | config | `dev`/`prod`（其它值 fail-fast）；prod 强制 Secure Cookie（由 APP_ENV 决定，无 `SESSION_COOKIE_SECURE` 开关）。 |
| `HTTP_ADDR` | 否 | `127.0.0.1:8000` | config | 后端监听；必须 host:port（Nginx 反代入口）。由 `SERVER_HTTP_ADDR` 渲染，不在 `deploy/.env` 里重复配置。 |
| `METRICS_ADDR` | 否 | `127.0.0.1:9090` | config → metrics | Prometheus `/metrics`；**只允许 loopback**，非回环地址启动报错。 |

## 2. 可选运行参数（进程读取）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `LOG_LEVEL` | `info` | debug/info/warn/error；非法值 fail-fast。 |
| `SESSION_COOKIE_NAME` | `jufe_sid` | ADR-001 会话 Cookie 名。 |
| `PLUGIN_MIN_PROTOCOL` | `1` | 插件协议最低版本（426 闸门）。 |
| `PLUGIN_LANGUAGE_BACKFILL_UNTIL` | 未设置/空=关闭 | 限时历史语言回填截止时间（RFC3339 且带时区，如 `2026-12-21T00:00:00+08:00`；render-env 在 deploy/.env 配置了该项时原样写入 conf/.env）。仅当服务器时钟 `now < until`（边界 `now == until` 即不启用）时，插件页重同步命中既有行才会把 `platform=LUOGU` 既有提交的 `language` 更新为插件上报值：只改 `language` 一列，且仅当既有值为空/`Others`/`C++`（旧值）时纠正，防止旧版插件把已回填的 `C++23` 等新标签覆盖回 `C++`；值相同不写；上报为空或 `Others` 不覆盖；不影响 `accepted` 计数、页回执/digest、会话与运行进度、幂等语义。到点自动失效，恢复为冲突只插入不更新；非 LUOGU 永不回填；格式非法启动 fail-fast。风险：只影响插件重同步能覆盖到的历史行（未再同步的行保持旧值），不改库外数据，不做后台批量重抓。 |
| `OJI_STARTUP_FETCH` | `true` | 启动时是否立即跑一轮 OJI 抓取类周期作业（到期扫描 + CF/AtCoder/力扣赛历）。线上保持默认：River 的周期调度只在内存，不即时跑会让部署后第一小时探测与赛历为空（08 §2.7-8 / §2.16-2）。测试库与离线演练置 `false`：否则每个库启动即真抓并写行，会写脏「恰好 N 行」的断言。 |
| `UPLOAD_DIR` | `$DATA_DIR/uploads` | CUL 独占（文化图片）。 |
| `EXPORT_DIR` | `$DATA_DIR/exports` | EXP 独占（导出 ZIP）。 |
| `CULTURE_ASSET_GC_ENABLED` | `true` | 文化图片孤儿清理作业开关（08 §2.13-4 / ADR-031）；`false` 只是不起后台协程，接口照常服务。 |
| `CULTURE_ASSET_GC_DRY_RUN` | `false` | 预演：只统计候选、不删行也不删文件（每轮只跑一批就停）。 |
| `CULTURE_ASSET_GC_INTERVAL` | `12h` | 两轮清理的间隔（Go duration，如 `6h`）；范围 `1h`..`24h`，越界 fail-fast。首轮在启动后一个周期。 |
| `CULTURE_ASSET_GC_GRACE` | `24h` | 宽限期：`created_at` 早于 `now-grace` 的孤儿才可回收，保护「刚上传、还没选进文章」的图；范围 `0`..`720h`。 |
| `CULTURE_ASSET_GC_BATCH` | `200` | 单事务批大小（单次清理最多 50 批，剩余留给下一轮）；范围 `1`..`1000`，越界 fail-fast。 |
| `DB_MAX_CONNS` | `10` | pgxpool 最大连接数（W1-B04）。 |
| `DB_MIN_CONNS` | `1` | pgxpool 最小空闲连接；必须 ≤ MAX。 |
| `DB_LOCK_TIMEOUT` | `4s` | 池级 `lock_timeout`（03 §1.2 要求 3~5s）；范围 1s~30s。 |
| `MIGRATIONS_DIR` | `migrations` | **仅 migrate 子命令**读取（flag `-migrations` 优先级更高）。部署脚本始终显式传 flag，不依赖 cwd。 |

## 3. 仅 seed 读取（W1-B19 起）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `BOOTSTRAP_ADMIN_USERNAME` | `jufe_admin` | 初始管理员用户名（幂等创建）。 |
| `BOOTSTRAP_ADMIN_PASSWORD` | — | 一次性密码；**不落库明文、不打印日志**；缺失时 seed 拒绝执行。 |
| `BOOTSTRAP_ADMIN_NAME` | `管理员` | 展示名。 |

## 4. 部署脚本自用（进程不读）

| 变量 | 用途 |
| --- | --- |
| `APP_ROOT` | 部署根（默认 `/opt/jufe-algo`；二进制/conf/data/backups 都在它下面）。 |
| `APP_USER` | 运行账号（systemd User/Group、文件属主；greenfield 默认 `jufe`）。 |
| `POSTGRES_HOST/PORT/USER/PASSWORD/DB` | 组合 `DATABASE_URL` 的原料（不直接进 conf/.env）；`POSTGRES_DB` 也是迁移目标库。 |
| `SERVER_HTTP_ADDR` | 旧命名；render-env 映射为 `HTTP_ADDR`，并强制 127.0.0.1。 |
| `SSL_CERT_PATH` / `SSL_KEY_PATH` / `ACME_WEBROOT` | Nginx HTTPS 站点渲染（`render-nginx.sh`）。 |
| `NGINX_SITE_NAME` / `NGINX_PORT` / `DOMAIN` | Nginx 站点名/端口/域名；缺省站点名 `jufe-algo`。 |
| `API_UPSTREAM` | Nginx → 后端地址；默认 `127.0.0.1:<server_http_port>`。 |
| `BACKUP_*` / `DB_BACKUP_*` | 发版备份与数据库备份保留策略。 |
| `HEALTHCHECK_TIMER_ON_CALENDAR` | 巡检 timer 的 OnCalendar（默认 `*:0/10`）。 |
| `OSS_BUCKET` / `OSS_PREFIX` / `OSS_ENDPOINT` | 可选：备份上传同地域 OSS（未配置则只保留本地）。 |

## 5. 已删除的 v1 死配置（代码 0 读取，勿再写进 deploy/.env）

| 变量 | 裁决 |
| --- | --- |
| `SESSION_COOKIE_SECURE` | 删除。Secure 由 `APP_ENV=prod` 决定（`cmd/server/serve.go`）。 |
| `JWT_SECRET` | 删除。greenfield 无 JWT，登录走 Cookie 会话。 |
| `EXPORT_ENABLED` | 删除。导出模块无该开关。 |
| `TEACHER_INVITE_CODE` | 删除。教师邀请码只从 `system_configs.register.invite_code.teacher` 读。 |
| `REDIS_HOST` / `REDIS_PORT` / `REDIS_PASSWORD` | 删除。greenfield 无 Redis（队列 River、会话 PostgreSQL）。 |

这些键已从 `render-env.sh` 的渲染清单与 `preflight.sh` 的检查清单删除；仍留在 `deploy/.env` 也不会被读取，
但应手工清理，避免误导后续维护者。

## 6. 启动失败对照（fail-fast 信息）

| 现象 | 原因 |
| --- | --- |
| `DATABASE_URL is required ...` | 未设置/为空。 |
| `DATA_DIR is required when APP_ENV=prod ...` | prod 未显式给 DATA_DIR，或给了相对路径。 |
| `invalid APP_ENV ...` | APP_ENV 不是 dev/prod。 |
| `invalid LOG_LEVEL ...` | LOG_LEVEL 不在白名单。 |
| `invalid listen address ...` | HTTP_ADDR/METRICS_ADDR 不是 host:port。 |
| `invalid database pool configuration ...` | DB_MIN_CONNS > DB_MAX_CONNS 或 lock_timeout 越界。 |
| `invalid PLUGIN_LANGUAGE_BACKFILL_UNTIL ...` | 值不是带时区的 RFC3339（格式错误或缺少时区）。 |
| `METRICS_ADDR ... metrics must stay on loopback` | METRICS_ADDR 指向非回环地址。 |

## 7. 发布期迁移 / 健康 / 二次发布（OPERATIONS 素材）

- **迁移唯一入口**：`deploy/scripts/migrate-db.sh`（deploy-backend.sh 调用）：
  库不存在先建库 → `<APP_ROOT>/bin/jufe-algo migrate -migrations <repo>/migrations`。
  脚本内没有任何库名操作；`--check` 只读输出 `status=current|behind|ahead|absent|unmanaged|unreachable`（连不上库时 `unreachable` 并退出 3）。
- **二次发布安全**：migrate 幂等。同一库连续发布两次，第二次 goose/river 都是 0 条（no-op），
  库名、保留库、goose 0 哨兵行都不变；发布脚本退出 0。
- **健康判据**（三层一致）：`/healthz` HTTP 200 且 JSON `status=ok`；deploy-backend 等待、
  deploy-release 四段探针、status.sh 巡检都按该字段判定。Nginx 只允许 `127.0.0.1` 访问
  `/healthz`（精确匹配），外网 404，绝不回落 SPA。
- **回滚边界**：发布失败只自动回滚二进制/配置/前端/Nginx/systemd；数据库不回滚、不改名
  （greenfield 无旧数据兼容；失败修复后重发）。
- **一次性 v1 切换**：`deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm <db>`（人工窗口）；
  旧库保留为 `<db>_pre_v1`，到期只允许 `deploy/scripts/drop-preserved-db.sh` 清理。
- **灾难恢复**：`backup-db.sh` 产出 `db-<时间戳>.tar.gz`（含 dump/SHA256SUMS/FINGERPRINTS.tsv）；
  `db-restore.sh --dump ...` 恢复到**新库**并做表级 count+内容指纹比对，通过后按输出的命令人工切换。
