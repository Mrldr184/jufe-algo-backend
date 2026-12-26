# migrations/ — 数据库迁移（单目录、全局递增编号）

> 状态：greenfield 基线。设计依据：`docs/架构重构/07-数据库设计-v2.md`；迁移纪律见 `docs/架构重构/附录/H-执行手册.md` §7。

## 纪律

1. **单目录、全局递增编号**（goose 默认单版本表 `goose_db_version`）：后续迁移命名 `00002_xxx.sql`、`00003_xxx.sql`……不再按 schema 分目录/分版本表。
2. **每个迁移文件内先 `CREATE SCHEMA IF NOT EXISTS <schema>;`，表名一律 schema 限定**（如 `iam.users`），不依赖 search_path。
3. **不写 Down 段**：空库重建，无回滚旧版本承诺（ADR-016）；失败直接修复/重发。
4. 每条迁移必须可重复执行（`IF NOT EXISTS` / 幂等 DML），或在语句层面显式说明不可重入的理由。
5. 建表/改表后，在空库应用迁移并重新生成 `db/schema/<schema>.sql`（`pg_dump --schema-only --no-owner --no-privileges --schema=<s>`），生成物进 git，CI 重新生成后 `git diff --exit-code`。
6. **River 表不手写**：`river_job` / `river_leader` / `river_queue` / `river_periodic_job` 由应用启动时的 `rivermigrate` 创建（07 §3.13）；本目录只保证 `river` schema 存在。
7. 不建跨域只读视图（ADR-019）；不建 reporting schema（已并入 `ojdata`）；跨域只存 UUID 逻辑引用，不建跨 schema FK。
8. 本域读模型只用视图，不用派生表：视图建在 owner schema 内、只读本域表，禁止增量汇总表（ADR-029）。

## schema 与 owner

| schema | owner（唯一写者） | 主要内容 |
| --- | --- | --- |
| platform | 共享内核 | sessions、idempotency_keys |
| iam | IAM | users |
| org | ORG | classes、students、roster_imports、memberships |
| team | TEAM | teams、team_members、team_applications |
| oj | OJI | platform_accounts、sync_states、sync_jobs、source_health、plugin_* |
| ojdata | OJD | submissions、platform_snapshots、contests、contest_calendar、ranking_*、achievement_unlocks；只读视图 `v_platform_totals` / `v_solved_problems` |
| task | TASK | tasks、task_items、task_targets、task_checks、task_archives |
| culture | CUL | articles、assets、likes、favorites、honors |
| content | CNT | bulletins、conversations、messages、broadcasts、broadcast_deliveries |
| export | EXP | export_jobs |
| ops | ADM | operation_logs、system_configs |
| river | River | 库表由 rivermigrate 创建，本仓不手写 |

## 基线

- `00001_init.sql`：12 schema / 45 表一次建齐（空库基线）。
- `00002_submissions_platform_contest_index.sql`：提交表的 `(platform, contest_id)` 索引。
- `00003_roster_single_table.sql`：名单改 `org.students` 单表 + `org.roster_imports` 导入日志；`memberships` 去 `source_batch_id`；删 `roster_batches` / `roster_entries`（旧表数据不迁移，随删表丢弃）。
- `00004_drop_user_email.sql`：删除 `iam.users.email` 与 `uq_users_email_lower`；不保留、不导出邮箱数据。
- `00005_stats_facts_only.sql`：删 `ojdata.platform_stats` / `ojdata.solved_problems` / `ojdata.platform_daily_stats`，新增 `ojdata.platform_snapshots`（力扣官方快照，追加型）与只读视图 `v_platform_totals` / `v_solved_problems`（ADR-029）。
- `00006_source_health.sql`：新增 `oj.source_health`（上游数据源新鲜度：status ok/stale/unknown、last_upstream_at、checked_at、consecutive_empty、last_error），平台一行，写口只有 OJI 的服务端抓取管线（08 §2.7-8）。
- `00007_sync_state_retry.sql`：`oj.sync_states` 加 `next_retry_at`（失败退避的下一次重试时间，1h…24h 上限，成功/换绑清空）与 `needs_rebind`（永久错误停掉定时重试，等用户换绑）；只影响周期扫描，BIND/MANUAL/REBUILD 语义不变（08 §2.7-5）。
- `00008_source_health_failed.sql`：`oj.source_health` 加 `consecutive_failed`（连续探测失败次数，探通即清零，达阈值判 stale；其余四列口径不变），写口仍是 OJI 同步管线与每小时周期扫描（08 §2.7-8）。
- `00009_nowcoder_full_resync.sql`：牛客存量合法数字用户名（1..20 位纯数字）的 SERVER 绑定一次性置 `pending_full_sync=true`、清空 `checkpoint`/`next_retry_at`/`needs_rebind` 并 bump `binding_version`（防在途旧任务清 flag）；下一次周期扫描从第 1 页补齐历史。非数字旧昵称不动。纯 DML，不改结构；非通用幂等——全量补齐成功后再次执行会重新命中并重臂一轮全量同步（不丢数据）。
- `00010_atcoder_plugin_only.sql`：AtCoder 改为插件同步：`oj.plugin_authorizations` 平台 CHECK 加入 `ATCODER`；未完成 ATCODER `oj.sync_jobs` 置 FAILED(`SYNC_MODE_PLUGIN`)；删除 ATCODER `platform_accounts`（级联 `sync_states`）与 `source_health` 行；旧 `ojdata` 事实保留。仅用于升级时的旧绑定清理；上线后重跑会删除当时所有 ATCODER `platform_accounts`（含新建行），不要随意重跑。
- `00011_plugin_authorization_account.sql`：`oj.plugin_authorizations` 加 `account`（公开 OJ 账号标识，默认空串）与长度 ≤64 的 CHECK；由同步开始请求的可选 `account` 首次上报写入，供用户主页公开投影。只增列，不回填，不改表数量；可重入。
- `db/schema/<schema>.sql` 由 PG16 `pg_dump --schema-only --no-owner --no-privileges --schema=<schema>` 生成；CI 重新生成后以 `git diff --exit-code` 校验快照与迁移一致。
