# 后端部署（greenfield 一页版）

> 本文只讲**部署一次**：目标拓扑、目录/账号、环境变量、构建与迁移、发布与回滚、v1 切换、备份恢复、禁止事项。
> 装机细节（系统依赖、建账号、clone 两仓、证书申请）见 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)；日常值守 / 恢复演练 / 故障处理见 [OPERATIONS.md](./OPERATIONS.md)；环境变量逐项口径见 [deploy/ENV.md](./deploy/ENV.md)。
>
> 所有命令都在**仓库根**执行（服务器上是 `${APP_ROOT}/tracker`，默认 `/opt/jufe-algo/tracker`）。服务器上的 Nginx / systemd / 部署脚本 / `conf/.env` 一律由仓库模板渲染，**禁止手改**。
>
> 与代码核对日期：**2026-12-09**（`deploy/scripts/*.sh`、`deploy/systemd/*.tpl`、`deploy/nginx/*.tpl`）。

## 1. 目标拓扑与目录

```text
公网 443/80 ── Nginx（TLS；前端 dist；/api/ 直通；problem JSON 错误页）
                 ├── /api/*         → jufe-algo serve 127.0.0.1:8000（systemd）
                 ├── /healthz       → 仅 127.0.0.1/::1 放行，其余 404（不回落 SPA）
                 ├── /userscript/*  → 静态文件（不存在 404，不回落 SPA）
                 └── /*             → frontend/dist（SPA try_files）
PostgreSQL 16（docker compose 容器 wust-algo-postgres，仅发布 127.0.0.1:${POSTGRES_PORT}）
```

**没有 Redis**：登录会话在 `platform.sessions`，异步队列/调度是 PostgreSQL 里的 River。

```text
/opt/jufe-algo/                 APP_ROOT，属主 jufe:jufe
├── tracker/                    后端代码（deploy/.env 在仓库根，不进 git）
├── frontend/                   前端产物 dist（由构建脚本产出）
├── bin/jufe-algo               部署脚本构建出的单二进制
├── conf/.env                   0600，systemd 唯一 EnvironmentFile（render-env.sh 渲染）
├── data/{uploads,exports}      0700，运行账号可写
├── infra/                      docker-compose.yml + .env(0600) + data/postgres
└── backups/{database,release-<时间戳>}
```

- 账号：`APP_USER=jufe`（systemd `User`/`Group`、文件属主）。部署脚本要么以 `jufe` 运行，要么用 root（root 会把 `conf/.env` 与数据目录 chown 给 `jufe`）。
- 日志：**只进 journald**，没有 `logs/` 目录；不要在 `APP_ROOT` 下手建日志文件。
- PostgreSQL 数据在 `${APP_ROOT}/infra/data/postgres`（compose 卷 `./data/postgres`）。`deploy-backend.sh` 硬依赖 `docker`/`docker compose`；改用宿主自建 PG 需要自己改造发布链。

## 2. 环境变量

- 唯一权威清单：[deploy/ENV.md](./deploy/ENV.md)（与 `internal/platform/config/config.go` 对齐，示例 = preflight 校验 = 代码读取）。
- 服务器上**只维护** `/opt/jufe-algo/tracker/deploy/.env`（不进 git；**丢了就是一套新随机密码，和数据库对不上，全站起不来**）。
- `deploy/scripts/render-env.sh` 把它渲染成 `/opt/jufe-algo/conf/.env`（0600）：`POSTGRES_*` 组合 `DATABASE_URL`（密码 URL 编码），`SERVER_HTTP_ADDR` 映射为 `HTTP_ADDR` 并强制 `127.0.0.1`。进程只读环境变量，不读 YAML。
- prod 必查：`APP_ENV=prod`、`DATA_DIR` 为绝对路径、`BOOTSTRAP_ADMIN_PASSWORD`（空库首次）、`METRICS_ADDR` 只能是回环地址。
- 已删除的 v1 死配置（`SESSION_COOKIE_SECURE` / `JWT_SECRET` / `EXPORT_ENABLED` / `TEACHER_INVITE_CODE` / `REDIS_*`）不要再写，清单见 ENV.md §5。

## 3. 首次部署（空库）

前置：Ubuntu 22.04+、Go 1.26.x、nginx、gettext-base（`envsubst`）、postgresql-client、docker + compose、git/curl；`jufe` 账号；两仓分别在 `${APP_ROOT}/tracker` 与 `${APP_ROOT}/frontend`（见 QUICKSTART §1）。

```bash
cd /opt/jufe-algo/tracker
cp deploy/.env.example deploy/.env
$EDITOR deploy/.env    # 至少改 POSTGRES_PASSWORD、BOOTSTRAP_ADMIN_PASSWORD、APP_ROOT、APP_USER

bash deploy/scripts/preflight.sh        # 命令/凭据/证书/迁移状态/端口自检
bash deploy/scripts/deploy-backend.sh   # 后端一条龙（含建库、迁移、seed、systemd、健康门禁）
```

`deploy-backend.sh` 的固定顺序（任一步失败即非 0，不降级启动）：

1. 安装 `docker-compose.infra.yml` → `${APP_ROOT}/infra/docker-compose.yml`，`deploy/.env` → `${APP_ROOT}/infra/.env`（0600）；
2. `docker compose up -d` 起 PostgreSQL 16，最多等 60s；
3. `render-env.sh`：写 `conf/.env`（0600），建 `data/{uploads,exports}`（0700）；
4. `go build -ldflags "-X main.version=$(git describe --tags --always --dirty)" -o ${APP_ROOT}/bin/jufe-algo ./cmd/server`（发布脚本自动注入；无 tag 用短 hash，读不到 git 版本则拒绝构建）；
5. 若 `jufe-algo.service` 在跑，先停（避免旧二进制在新 schema 上读写）；
6. `migrate-db.sh`：库不存在先建库，再执行 `jufe-algo migrate -migrations <repo>/migrations`（**幂等**）；
7. `seed`（仅当 `deploy/.env` 给了 `BOOTSTRAP_ADMIN_PASSWORD`；幂等，已存在则 no-op）；
8. 渲染安装 5 个 systemd unit，`enable --now` 两个 timer；
9. 启动 `jufe-algo.service`，最多等 30s：`/healthz` 必须 **HTTP 200 且 JSON `status=ok`**，否则退出 1 并打印 journal。

前端与 Nginx（首次）：

```bash
cd /opt/jufe-algo/frontend
bash deploy/scripts/build-frontend.sh      # 只构建 dist，不渲染 Nginx

cd /opt/jufe-algo/tracker
# 证书路径写在**后端** deploy/.env：SSL_CERT_PATH / SSL_KEY_PATH / DOMAIN
bash deploy/scripts/render-nginx.sh        # 渲染 4 个 snippet + 站点 + problem JSON；nginx -t 通过才 reload
sudo nginx -t
```

- `render-nginx.sh` 只在 `SSL_CERT_PATH`/`SSL_KEY_PATH` **都存在**时启用 443；否则装明文站点（仅演练，生产必须配证书，`preflight.sh` 会告警、路径不存在直接失败）。
- 首次验收三段（都在服务器本机执行）：
  1. `curl -fsS http://127.0.0.1:8000/healthz` → 200 且含 `"status":"ok"`；
  2. 经 Nginx 未登录 `GET /api/auth/session` → `401` + `application/problem+json`；
  3. 外网 `GET /healthz` → `404`（不是 SPA 的 200 HTML）。

## 4. 日常发布与二次发布

```bash
cd /opt/jufe-algo/tracker  && git pull
cd /opt/jufe-algo/frontend && git pull
cd /opt/jufe-algo/tracker
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

`deploy-release.sh` 的顺序：`preflight.sh` → 备份到 `${APP_ROOT}/backups/release-<时间戳>/`（bin、conf、infra compose、前端 dist、Nginx 站点/snippet/problem JSON、5 个 systemd unit）→ `deploy-backend.sh`（含迁移与 seed）→ 前端 `build-frontend.sh`（只构建 dist）→ `render-nginx.sh` → 四段探针 → 清理过期备份。

- **发布 = build → migrate → restart**：迁移只在发布窗口、用本次新构建的二进制、显式 `-migrations` 执行；`serve` 启动不迁移，只校验版本/schema。
- **上线后按 ADR-021 切增量模式**：空库重建仅限上线前 / CI；生产库有数据后禁止以空库重建作为恢复手段；发布前必须用最新备份恢复到 staging 库跑一次 `migrate`（W7-06 演练）。
- **二次发布 = no-op**：同一库连续发布第二次，goose 与 River 都是 0 条、退出 0；不做库改名、不建空库（`deploy-drill` workflow 断言 `goose=max(version_id)` 等于 `migrations/` 的迁移数，二次发布保持不变）。
- 发布成功的判据：四段探针全 OK —— `/healthz` 200+status=ok、entry 未登录 401 problem+json、`/userscript/` 不存在路径 404、未知 `/api/` **401 problem+json**（默认登录门先于路由，不泄露路径是否存在）。

只跑迁移 / 只看状态：

```bash
bash deploy/scripts/migrate-db.sh --check   # status=current|behind|ahead|absent|unmanaged|unreachable
bash deploy/scripts/migrate-db.sh           # 幂等；发布链已自动调用；脚本内不做任何库名操作
```

## 5. systemd 与启停

5 个 unit 由 `deploy-backend.sh` 用 `envsubst` 渲染安装：

- `jufe-algo.service`（后端进程）
- `wust-db-backup.service` / `wust-db-backup.timer`（每日数据库备份；unit 名沿用历史前缀）
- `jufe-algo-healthcheck.service` / `jufe-algo-healthcheck.timer`（每 10 分钟巡检）

关键字段（与 `deploy/systemd/jufe-algo.service.tpl` 一致）：

```ini
User=jufe
Group=jufe
WorkingDirectory=/opt/jufe-algo
ExecStart=/opt/jufe-algo/bin/jufe-algo serve
EnvironmentFile=-/opt/jufe-algo/conf/.env   # 唯一一份；不要再叠加 tracker/deploy/.env
KillSignal=SIGTERM
TimeoutStopSec=60                            # HTTP ≤10s + River ≤15s + 余量
Restart=on-failure
RestartSec=3
StartLimitIntervalSec=60
StartLimitBurst=10
LimitNOFILE=65535
```

停机顺序：SIGTERM → HTTP Shutdown（≤10s）→ River.Stop（≤15s，失败再 StopAndCancel ≤15s）→ pgxpool.Close；`TimeoutStopSec=60` 覆盖这个最坏预算。

```bash
sudo systemctl status jufe-algo --no-pager
sudo systemctl restart jufe-algo
sudo systemctl stop jufe-algo
journalctl -u jufe-algo -n 100 --no-pager
systemctl list-timers 'wust-db-backup*' 'jufe-algo-healthcheck*'
```

**不要手改 `/etc/systemd/system/jufe-algo.service`**：改 `deploy/systemd/*.tpl` 后重跑部署脚本（unit 会被覆盖）。

## 6. /healthz 判据

- 直连：`curl -fsS http://127.0.0.1:8000/healthz`；判据是 **HTTP 200 且 JSON `"status":"ok"`**（响应还带 `db`、`migration{version,ok}`、`river{queued}`、`version`）。`version` 是发布构建注入的 `git describe` 值（无 tag 用短 hash，工作树脏带 `-dirty`），不是 `dev`。
- 任一依赖异常 → **503** `"status":"degraded"`；`migration.ok=false` 表示库版本落后于二进制。
- Nginx 侧是精确 `location = /healthz`：只放行 `127.0.0.1`/`::1`，**外网 404**，绝不回落 SPA（回落成 200 HTML 会让监控永远看不到故障）。
- 三层同一判据：`deploy-backend.sh` 启动等待、`deploy-release.sh` 探针、`status.sh` 巡检。

## 7. 发布失败与回滚边界

- 发布失败：`deploy-release.sh` 的 ERR trap 自动恢复发布前的 **bin / conf / 前端 dist / infra compose / Nginx 站点+snippet+problem JSON / systemd unit**，`daemon-reload`、重启 `jufe-algo`、`nginx -t` 通过才 reload；备份目录保留，脚本退出非 0。
- **回滚边界（ADR-016）**：只自动回滚**文件**；**数据库不回滚、不改名**（迁移是幂等的加法规版本）。失败就修，修好重发。
- 库级恢复只有一条路：备份 → `db-restore.sh` 恢复到**新库** + 表级指纹校验 → 人工切换（步骤见 [OPERATIONS.md](./OPERATIONS.md) §2）。
- **不承诺回滚旧版本**：不保留旧二进制、不做旧 schema 兼容层。

## 8. 从 v1 一次性切换（只跑一次，人工窗口）

greenfield 是空库基线，v1 旧库不能原地升级（goose version=1 同号）。脚本在 LEGACY 目录、**不属于发布链**：

```bash
cd /opt/jufe-algo/tracker
sudo bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo --dry-run   # 先看计划
sudo bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo            # 人工窗口执行
```

- 需要 root；`--confirm` 必须与 `POSTGRES_DB` 完全一致。
- 动作：校验（旧库存在、`algo_pre_v1` 不存在、不是 greenfield、非空）→ 停服 → 建 `APP_USER`（默认 `jufe`）账号并 chown `/opt/jufe-algo` → 旧库整库改名 `algo_pre_v1`（保留，不导出/不回灌/不删）→ 建空库 `algo` → `render-env.sh` + 构建 + `migrate`。
- 脚本**不 seed、不启动服务**；完成后按它打印的命令执行 `seed` 和 `deploy-release.sh`。
- 改名前失败 = 无副作用；改名后失败 = 旧库仍完整保留在 `algo_pre_v1`，脚本只打印人工恢复建议，**不会自动改回**。
- 保留库到期只允许 `deploy/scripts/drop-preserved-db.sh --name algo_pre_v1 --confirm algo_pre_v1` 清理（护栏见 OPERATIONS §9）。
- **cutover 完成后即进入 ADR-021 增量模式**：生产库禁止再以空库重建恢复，后续发布只应用前向增量迁移。

## 9. 备份与恢复（摘要）

- 每日 `wust-db-backup.timer` → `backup-db.sh`：产出 `${APP_ROOT}/backups/database/db-<时间戳>.tar.gz`（`<db>.dump` + `SHA256SUMS` + `FINGERPRINTS.tsv`），`latest` 指向最新；保留最近 5 份 / 7 天。
- 恢复**永远先落到新库**，不碰生产库：

```bash
bash deploy/scripts/db-restore.sh --dump /opt/jufe-algo/backups/database/db-<时间戳>.tar.gz
```

  脚本校验 SHA256、执行 `pg_restore --single-transaction --exit-on-error`，恢复后逐表 `count(*) + 内容指纹` 与 `FINGERPRINTS.tsv` 比对；目标库默认 `<db>_restore_<时间戳>`，生产库名**硬拒绝**。
- 切换是人工步骤（脚本只打印命令）：停服 → 旧库改名 `<db>_pre_restore_<时间戳>` → 恢复库改名 `<db>` → 起服 + `/healthz`。
- 每日巡检、故障处理、保留库清理见 [OPERATIONS.md](./OPERATIONS.md)。

## 10. 禁止手改服务器

- 配置只改仓库模板（`deploy/nginx/`、`deploy/systemd/`、`deploy/scripts/`），发布时渲染；手改会在下次发布被覆盖，线上与仓库不一致就无法复现。
- `deploy/.env` / `conf/.env` 不进 git、**不能丢**；`rm -rf` 代码目录可能连密码一起丢。
- 阿里云安全组只开 **22/80/443**；后端 8000、PostgreSQL、`/metrics` 只监听 `127.0.0.1`。
- 不在服务器上手工 `ALTER DATABASE` / `DROP DATABASE`；一次性切换与灾难恢复按 §8、§9 与 [OPERATIONS.md](./OPERATIONS.md) 执行。
