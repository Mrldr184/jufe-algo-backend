# 后端日常运维（greenfield）

> 部署一次看 [DEPLOYMENT.md](./DEPLOYMENT.md)；环境变量逐项看 [deploy/ENV.md](./deploy/ENV.md)。本文只写**日常值守**：备份与恢复演练、巡检、日志与 trace、指标、证书/端口/磁盘、发布窗口 checklist、故障处理、保留库清理、回滚边界。
>
> 命令默认在服务器 `${APP_ROOT}/tracker`（`/opt/jufe-algo/tracker`）执行；脚本都是仓库里的那一份，**不要手改服务器上的脚本/Nginx/systemd**。
>
> 与脚本核对日期：**2026-12-09**。实现现状（不要想当然）：**`data/` 文件目录没有自动备份脚本**；River / DB 指标已**接线**到 `/metrics`（serve 每 15s 采样，见 §6）。

## 1. 每日备份与保留

- `wust-db-backup.timer`（`OnCalendar=daily`，`Persistent=true`，`RandomizedDelaySec=10m`）→ `wust-db-backup.service` → `deploy/scripts/backup-db.sh`。
- 产物：`${APP_ROOT}/backups/database/db-<时间戳>.tar.gz`，内含：
  - `<db>.dump`：`pg_dump --format=custom --no-owner --no-privileges`；
  - `SHA256SUMS`：dump 校验；
  - `FINGERPRINTS.tsv`：每张表 `count(*) + 内容指纹`（`sum(hashtextextended(t::text,0))`，`PGTZ=UTC`）。
- `latest` 软链指向最新一份；保留策略**最近 5 份 / 7 天**（`deploy/.env` 里写大了会被自动收敛到上限并 WARN）。
- 手动备份 / 检查：

```bash
bash deploy/scripts/backup-db.sh
systemctl list-timers wust-db-backup.timer
ls -l /opt/jufe-algo/backups/database/
journalctl -u wust-db-backup -n 100 --no-pager
```

- PostgreSQL 在容器里时脚本用 `docker exec` 跑 `pg_dump`/`psql`；容器不在时回退到宿主机 `pg_dump`/`pg_restore`/`psql`（缺客户端就会失败，先看 journal）。
- 备份默认与生产**同盘**（OPS-04）：云盘损坏会一起丢。`OSS_BUCKET` 上传钩子默认未配置；配了还需要 `ossutil`，凭据放 `~/.ossutilconfig`，**不要写进 `deploy/.env`**。
- **文件数据（`data/uploads`、`data/exports`）没有自动备份脚本**：文化图片 / 导出 ZIP 丢了只能靠别的快照；重要数据请另行异地备份（本条是实现现状，不是推荐做法）。

## 2. 恢复演练（建议每学期至少 1 次；灾难恢复只走这一条路）

原则：**永远先恢复到新库**；生产库名由脚本硬拒绝，切换必须人工。

1. 选归档：`ls -1t /opt/jufe-algo/backups/database/db-*.tar.gz | head`；确认磁盘剩余空间足够。
2. 恢复：

```bash
bash deploy/scripts/db-restore.sh --dump /opt/jufe-algo/backups/database/db-<时间戳>.tar.gz
# 目标库默认 <db>_restore_<时间戳>；也可 --target-db <名字>
# 目标库非空时必须显式 --yes（生产库名仍然硬拒绝）
```

3. 脚本自动校验：`SHA256SUMS` → `pg_restore --list` 可读 → `pg_restore --single-transaction --exit-on-error --no-owner --no-privileges` → 恢复后逐表重算 `count(*) + 内容指纹` 并与 `FINGERPRINTS.tsv` `diff`。看到 `OK: table-level count + content fingerprint matches` 才算恢复可用；不一致时脚本非 0，**该库不能当备份用**。
4. 版本核对：`bash deploy/scripts/migrate-db.sh --check`（恢复库的 goose 版本应与发布二进制匹配）。
5. 演练结束清理（确认不是生产库）：

```bash
# 容器形态（默认）：库名换成演练库
docker exec -i wust-algo-postgres psql -U <POSTGRES_USER> -d postgres -c 'DROP DATABASE "<prod>_restore_<时间戳>"'
```

**灾难恢复（真要用恢复库替换生产库）**：脚本只打印命令，按它执行并人工确认每一步：

```bash
sudo systemctl stop jufe-algo.service
# 默认 PG 在容器里；宿主有 psql 且能连 127.0.0.1 时，把 docker exec 那段换成 psql -d postgres
docker exec -i wust-algo-postgres psql -U <POSTGRES_USER> -d postgres -c 'ALTER DATABASE <prod> RENAME TO <prod>_pre_restore_<时间戳>'
docker exec -i wust-algo-postgres psql -U <POSTGRES_USER> -d postgres -c 'ALTER DATABASE <prod>_restore_<时间戳> RENAME TO <prod>'
sudo systemctl start jufe-algo.service
curl -fsS http://127.0.0.1:8000/healthz
```

- 切换前**再跑一次 `backup-db.sh`**，把当前库也留档；旧库先改名保留，确认无误后再删。
- `<prod>` 是 `POSTGRES_DB`（默认 `algo`）；`<POSTGRES_USER>` 是 `deploy/.env` 里的库账号。

## 3. 健康巡检

- `jufe-algo-healthcheck.timer`（默认 `*:0/10`，加 30s 随机延迟）→ `status.sh --cron`：**只在发现问题时输出 WARN、exit 1**，告警写 journal。
- 巡检项（与脚本一致）：
  1. `jufe-algo.service` 是 active；
  2. `/healthz` 200 且 JSON `status=ok`；
  3. PostgreSQL（容器 healthcheck 或宿主 `pg_isready`）；
  4. `APP_ROOT` 磁盘使用率 < 85%；
  5. `jufe-algo-healthcheck.timer` 与 `wust-db-backup.timer` 都是 active；
  6. `latest` 数据库备份不超过 26h。
- 看告警 / 上次结果：

```bash
journalctl -u jufe-algo-healthcheck -n 100 --no-pager
systemctl status jufe-algo-healthcheck --no-pager
```

- 人读全量巡检（unit / 容器 / 端口 / healthz / PG / 磁盘 / timer / 备份）：`bash deploy/scripts/status.sh`。
- 发布前体检：`bash deploy/scripts/preflight.sh`（命令/凭据/证书/迁移状态/XFF/端口；大于 5 份/7 天的备份保留设置会给 WARN）。

### 3.1 周期清理作业（进程内作业，无需人工触发）

| 项 | 保留 / 回收口径 | 触发 |
| --- | --- | --- |
| `platform.sessions` | 按 `expiry` 删过期行（删号不逐行删，靠 `session_version+1` 使旧会话 401） | 每分钟 |
| `platform.idempotency_keys` | 24h TTL | 每分钟 |
| `ojdata.ranking_snapshots` | TTL **2 分钟**（= 最近 2 轮） | 周期作业 |
| 导出文件 | 文件 24h 过期即删；job 行保留 30 天 | 小时清理 |
| **`export.export_jobs` 卡死回收** | **QUEUED/RUNNING 超过 2 小时 → FAILED + `error_code=TIMEOUT`**（写审计 `export.failed`） | 小时清理 |
| `plugin_sync_runs` / `plugin_sync_pages` | 30 天 | 周期作业 |
| `ops.operation_logs` | **不自动删除（长期保留）**；如需归档由运维先导出再手工清理（不在代码里自动删，D12） | 无自动脚本 |

> 导出卡死回收（W5-R10(c)）解决的是 worker 崩溃/被杀后作业永远 RUNNING、`CountInFlight` 长期 ≥1 导致用户永久 409 的问题；回收后用户可重新创建导出。

## 4. 日志与 trace_id

- 日志**只进 journald**（JSON），没有日志文件：

```bash
journalctl -u jufe-algo.service -n 200 --no-pager
journalctl -u jufe-algo.service -f
journalctl -u jufe-algo.service --since "10 min ago" --no-pager
```

- 每个请求两行：`request enter`（`request_id`、`method`、`path`、`remote_addr`）与 `request exit`（再加 `status`、`latency_ms`；panic 时带 `panic`）。跨域调用日志带 `domain` 字段。
- **trace_id = `X-Request-ID`**：Nginx 用 `$request_id` 透传；后端对安全字符的入站值原样回显，否则自造 32 位 hex；problem JSON 的 `trace_id` 与日志 `request_id`、`ops.operation_logs.request_id` 三者一致。定位请求：

```bash
journalctl -u jufe-algo.service --since today --no-pager | grep <trace_id>
```

- 生命周期日志：`serve: listening`（addr/app_env/version）、`shutdown signal received`、`http stopped`、`river stopping` / `river stopped`；迁移日志 `migrate: done`（`goose_applied`/`river_applied`，0 表示 no-op）。
- **停机日志口径（W7-R46/R50/R52）**：软停成功与超时 `StopAndCancel` 两条路径都会打 `serve: river stopped`（路径无关，改造后仍如此）。若在**启动后数秒内立即停机**，仍可能看到一条 `maintenance.PeriodicJobEnqueuer: Error starting transaction ... context canceled` —— 这是 River 维护协程的在飞事务被停机打断的内部行为（窗口只存在于「启动即停」），**不作故障判据**；正常长时运行后停机不应出现。
- 日志与审计**不得**出现密码、Token、Cookie、完整请求体（08 §2.15-9 隐私红线）。

## 5. 证书 / 端口 / 安全组 / 磁盘

- **证书**：现网是无域名直连，用 Let's Encrypt **IP 证书**（shortlived，有效期约 **160 小时**），由服务器上的 `acme.sh` 每日多次续期，HTTP-01 校验走 **80 端口，不能关**（00 §8.1 现网事实；续期工具不在本仓）。
- 证书路径写在后端 `deploy/.env` 的 `SSL_CERT_PATH` / `SSL_KEY_PATH`；`render-nginx.sh` 只在两项**都存在**时启用 443，否则退回明文站点；`preflight.sh` 对路径不存在直接 FAIL、对未配置 WARN。
- 续期后路径不变则无需重渲染；换路径/换证书要重跑 `bash deploy/scripts/render-nginx.sh` + `sudo nginx -t`。
- **监听面**：Nginx 80/443；后端 `127.0.0.1:8000`；PostgreSQL `127.0.0.1:${POSTGRES_PORT}`；`/metrics` `127.0.0.1:9090`（非回环地址会拒绝启动）。
- **安全组只留 22 / 80 / 443**。旧明文入口端口仍在安全组放行，需手动删除（OPS-14）；不要把 8000 / 5432 / 9090 开到公网。
- **磁盘**：40G 云盘，备份与生产同盘（OPS-04）；`status.sh` 85% 告警。发布备份由 `deploy-release.sh` 自动清理（保留 14 天/10 份，目录超 2GB 时再按大小回收）；数据库备份 5 份/7 天；`data/exports` 与 `data/uploads` 需要定期人工看体积。

## 6. 指标

- `/metrics` 只监听 `METRICS_ADDR`（默认 `127.0.0.1:9090`，**非回环拒绝启动**），Nginx 不反代 → 只允许在服务器本机查：

```bash
curl -s http://127.0.0.1:9090/metrics | grep '^jufe_'
```

- **已接线**（HTTP 中间件，实时打点）：`jufe_http_requests_total{method,route,status}`、`jufe_http_request_duration_seconds{method,route}`（status 按 2xx/4xx 分类聚合）。
- **已接线**（serve 每 15s 采样，`metrics.SampleInterval`，随进程退出）：`jufe_river_jobs_total`、`jufe_river_queue_depth`（state=available 作业数，按队列）、`jufe_db_pool_conns`、`jufe_db_pool_acquires_total`、`jufe_db_pool_acquire_duration_seconds_total`（river 官方 `HookWorkEnd` + ticker）。队列/连接池的**告警判据**仍以 §8 的 `/healthz`（`river.queued`、`db`）与 SQL 为准，指标用于看趋势。
- 值守口径（条件请求）：导出下载与名单模板下载支持 `If-None-Match`；命中时返回 **304** 且无响应体，属**正常缓存命中**，不计入错误率（`jufe_http_*` 的 status 标签按 2xx/4xx 聚合，304 不在错误分类里）。若客户端抱怨「下载内容为空」，先确认是否 304 + 本地副本可用，再查文件是否存在（可能已 24h 过期）。
- 排障顺序：`/healthz` → journal → `status.sh` → SQL/指标。

## 7. 发布窗口 checklist

- **前**：两仓 `git pull`；`preflight.sh` 0 error；`latest` 备份 ≤24h；磁盘 <85%；证书有效；安全组未变；避开 OJ 集中提交/导出高峰；在群里公告窗口。
- **前置硬门禁（ADR-021）**：用最新备份恢复到 staging 库并跑 `migrate` 预演通过（W7-06 演练；`db-restore.sh` + `migrate-db.sh --check`），否则不进入发布窗口。
- **中**：`bash deploy/scripts/deploy-release.sh`；确认四段探针全 OK；`journalctl -u jufe-algo --since "5 min ago"` 无 ERROR（重点看 5xx/429/迁移）。
- **后**：`bash deploy/scripts/migrate-db.sh --check` = `status=current`；`curl -fsS http://127.0.0.1:8000/healthz`；`bash deploy/scripts/status.sh` 0 warning；记录发布 commit 与时间。
- **二次发布安全**：迁移幂等，第二次 goose/River 都是 0；发布链不改库名、不建空库，不需要额外操作。

## 8. 故障处理

| 现象 | 先查 | 处置 |
| --- | --- | --- |
| 502（problem+json） | 后端进程是否在跑：`systemctl status jufe-algo`、`journalctl -n 200`、`ss -ltn \| grep 8000` | 上游不可达，Nginx 返回静态 502；按日志修起进程，再重启并等 `/healthz` 200+status=ok |
| 503 / healthz degraded | `curl -s http://127.0.0.1:8000/healthz` 看 `db` / `migration.ok` / `river` | DB 挂了按下一行；`migration.ok=false` 说明库版本落后/二进制不匹配，跑 `migrate-db.sh --check` |
| 429 过多 | 哪个 location：登录 `POST /api/auth/session`（5r/m + burst 5）、认领/教师注册（5r/m）、插件 claim/token（5r/m + burst 15）、普通 `/api/`（30r/s + burst 60） | 先确认客户端 IP 是否真实（`TRUST_FORWARDED_FOR=true`，Nginx **覆盖** XFF）；NAT 出口多人共用属正常，必要时调整模板后整包发布 |
| DB 连不上 | `docker ps` / `docker logs --tail 100 wust-algo-postgres` / `docker exec -i wust-algo-postgres pg_isready -U <POSTGRES_USER>` | 起容器；核对 `deploy/.env` 与 `conf/.env` 的 `POSTGRES_*` 是否一致（`.env` 丢过就会密码对不上，不要盲目重生成） |
| migrate 失败 | 发布输出、`migrate-db.sh --check` | 发布已中止、服务可能已停；库保持**最后一次成功迁移的版本**。修复代码/迁移后重发；`status=ahead` 说明库比代码新，换匹配的 release。**不要改名/重建生产库** |
| 磁盘接近满 | `status.sh`、`du -sh /opt/jufe-algo/backups/* /opt/jufe-algo/data/*` | 清旧 release 备份/导出文件；必要时 `journalctl --vacuum-size=200M`；不要删 `deploy/.env` 或数据库目录 |
| River 积压 | `/healthz` 的 `river.queued`；SQL 见下 | worker 在 `jufe-algo` 进程内，重启后会继续；反复失败看日志与 job 的 attempt；导出任务长期 QUEUED 时先看 worker 是否在跑 |
| 证书失效 / HTTPS 失败 | `preflight.sh`、`acme.sh` 日志、80 是否可达 | 续期/修证书；路径变化后重渲染 Nginx；80 被关会直接断掉续期 |
| 登录后掉线 | 是否 HTTPS（prod Cookie 自动 Secure）、XFF、`platform.sessions`、系统时钟 | 生产必须 443；时钟漂移会让会话/限流异常（`timedatectl`） |

River 积压查询（只读；需要本机 `psql`）：

```bash
set -a; . /opt/jufe-algo/conf/.env; set +a
psql "$DATABASE_URL" -c "SELECT state, count(*) FROM river.river_job GROUP BY state ORDER BY state;"
psql "$DATABASE_URL" -c "SELECT id, kind, queue, state, attempt, max_attempts, created_at FROM river.river_job WHERE state IN ('retryable','running') ORDER BY created_at LIMIT 20;"
```

## 9. 保留库 `algo_pre_v1` 到期清理

- v1→greenfield 一次性切换后，旧库整库保留为 `<POSTGRES_DB>_pre_v1`（默认 `algo_pre_v1`），**保留到本学期结束**（Q2）。
- 到期只允许用脚本删，护栏（全部满足才执行）：

```bash
bash deploy/scripts/drop-preserved-db.sh --name algo_pre_v1 --confirm algo_pre_v1
```

  1. 库名必须匹配 `<POSTGRES_DB>_pre_v1` 或 `<POSTGRES_DB>_pre_v1_<数字>`，且不是生产库；
  2. `--name` 与 `--confirm` 必须完全一致；
  3. `latest` 数据库备份必须在 24h 内；
  4. 目标库没有其它活动连接（脚本不自动踢连接）。
- 删前先按 §2 做一次恢复演练，确认 `latest` 可用；**不要手写 `DROP DATABASE`**。

## 10. 回滚边界（ADR-016 / ADR-021）

- 发布失败：`deploy-release.sh` 自动**文件级回滚**（bin / conf / 前端 dist / Nginx / systemd），并重启上一版二进制；备份目录保留供人工核对。
- **数据库不回滚、不改名**：迁移是幂等的加法规版本；库级恢复只能走 §2 的备份恢复（恢复到新库 + 指纹校验 + 人工切换）。
- **不承诺回滚旧版本**：不保留旧二进制/旧 schema 兼容层，失败就修、修好重发。
- 需要库级回退是最后手段：先停服、先备份、再按 §2 执行；不要手工 `DROP` 生产库或改库名。
- **cutover 后按 ADR-021 切增量模式**：空库重建仅限上线前 / CI；生产库有数据后禁止以空库重建作为恢复手段，只有备份恢复或前向修复。

## 11. 日常禁止清单

- 不手改 `/etc/nginx`、`/etc/systemd/system`、`deploy/scripts`、`conf/.env`（一律改仓库模板后发布渲染）。
- 不删 `deploy/.env` / `conf/.env`，不 `rm -rf` 代码目录（密码丢了与数据库对不上）。
- 不在安全组开 8000 / 5432 / 9090；不关 80/443。
- 不用 `DROP DATABASE` / 手动改名代替恢复演练与发布。
- 不把密码、Token、邀请码写进文档、工单、日志或聊天记录。

## 12. 本机开发环境限制（不要据此判断产品缺陷）

开发者机器（Windows + PowerShell）当前限制与结论：

- **没有可用 bash**：WSL 的 `bash.exe` 返回 `E_ACCESSDENIED`；Git Bash 在沙箱内报 `couldn't create signal pipe, Win32 error 5` → 两仓 `scripts/*.sh`、后端 `make` 目标、`check-docs.sh`、`ci-local.sh` 在本机跑不了。
- **没有 docker / 浏览器**：testcontainers 集成、Playwright 真栈与视觉回归在本机跑不了。
- **构建缓存**：`GOCACHE` / `GOTMPDIR` 必须指到 **ASCII 路径**（默认 `C:\Users\...\go-build` 会被沙箱拒绝）；`-race` 需要 ASCII 的 `$env:TEMP`，否则 MinGW 链接失败（非代码问题）。
- **env.ps1**：需 `$PSScriptRoot` 与 `-ExecutionPolicy Bypass` 才生效。
- **测试跳过语义**：`test/perfseed` 只在演练库 `127.0.0.1:15433/algo` 运行，其他 DSN **显式 `t.Skip` 并打印原因**（跳过 ≠ 通过）；`JUFE_TEST_POSTGRES_DSN` 未设时 L3 全 skip。
- **结论：本机跑不了 ≠ 失败，本机跑通 ≠ 通过 —— 一律以 GitHub CI（PR 档 `vuln` + `integration`）为准。**
