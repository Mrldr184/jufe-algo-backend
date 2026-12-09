# JUFE Algo Backend — 开发者与 AI 必读

> **这是后端仓对 AI 和协作者的唯一权威说明。** 动手改代码前先读完；其他文档各管各的事，别在别处重复抄一份导致内容打架。
>
> **状态（2026-12-09）**：greenfield 全量重构已完成（预发布、无过渡期、无旧数据兼容、无旧版回滚）。旧 v1 的 Kratos / GORM / Redis / asynq 实现与 `app/`、`api/core|user`、根 `openapi.yaml` 已删除，只保留在 git tag `legacy-before-greenfield`，**不要按旧分支 / 旧文档开发**。
>
> 设计看 [docs/架构重构/00](./docs/架构重构/00-契约与架构重构总纲.md) / [03](./docs/架构重构/03-业务域拆分与目标架构.md) / [07](./docs/架构重构/07-数据库设计-v2.md) / [08](./docs/架构重构/08-业务规则与流程规格.md)；**进度表不随仓库维护**；执行细节与坑见 [附录 H](./docs/架构重构/附录/H-W0执行手册.md)、[附录 I](./docs/架构重构/附录/I-复杂度预算与测试独立化.md)。

---

## 一、项目一句话与技术栈

JUFE Algo（枫零社算法训练数据平台）的 Go 后端：单二进制 `jufe-algo`，给网页提供认证 / 组织 / 团队 / OJ 数据与统计 / 任务 / 文化 / 内容 / 导出 / 后台能力；服务端抓取 4 家 OJ，洛谷 / QOJ 只走浏览器插件。

| 层 | 选型 |
| --- | --- |
| 语言 | **Go 1.26**（`go.mod` = 1.26.0；CI 1.26.11） |
| HTTP | 标准库 `net/http` + `ServeMux`；`oapi-codegen` 生成的 **strict-server** |
| 数据库 | **PostgreSQL 16** 单库 `algo`；`pgx/v5` + `pgxpool` + `sqlc` |
| 迁移 | `pressly/goose/v3`，`migrations/` 单目录、全局递增编号 |
| 作业 / 调度 | **River**（PG 队列，业务写与 `InsertTx` 同事务） |
| 会话 | `alexedwards/scs/v2` + 自研 PG Store（`platform.sessions`） |
| 密码 / ID | Argon2id；UUIDv7（`platform/ids`） |
| 可观测 | `log/slog` JSON + Prometheus `/metrics`（仅本机） |
| 明确没有 | **Redis、asynq、Kratos、GORM、protobuf/gRPC、第二套路由 / 迁移 / 队列** |

业务规则（权限矩阵、指标口径、任务判定、导出格式等）**只在 [08](./docs/架构重构/08-业务规则与流程规格.md) 维护**，本文不复述。

---

## 二、目录与分层铁律

```text
cmd/server/                  # 唯一组合根：main / serve / migrate / seed / river / health / 各域装配
cmd/seed/                    # 可选：独立 ADMIN 种子二进制（与 jufe-algo seed 共用 internal/adm/seed）
api/openapi/                 # OpenAPI 3.1 契约：root/public/private + components/（真相源）
api/gen/go/{public,private}/ # oapi-codegen 生成物（strict-server；禁止手改）
internal/platform/           # 共享内核：audit authz clock config configreader db httpapi httpkit
                             #   ids log metrics problem ratelimit session storage tx
internal/ojkit/              # 纯函数：平台枚举 / canonical problem key / 链接解析（零 IO）
internal/studentid/          # 纯函数：学号 7/10 位归一与校验（零 IO）
internal/<domain>/           # 10 个模块：iam org team oji ojdata task culture content export adm
  app/                       # 跨域唯一可 import 的窄接口 + 最小 DTO
  module.go                  # 本域唯一装配入口：向 cmd/server 暴露 app 接口与 handler 子集
  internal/domain/           # 纯规则 / 状态机 / 校验（无 pgx、无 http、无 time.Now）
  internal/repo/             # sqlc 生成 + 仓储适配（只写本域 schema）
  internal/http/             # 薄 handler：解码 → usecase → httpkit；不写 SQL
  internal/worker/           # 可选：River worker
migrations/                  # goose 单目录（真相源；00001_init.sql 建 12 schema）
db/schema/                   # 迁移后 pg_dump 的 schema 快照，供 sqlc 消费（12 个 .sql）
test/                        # 独立测试层（不随业务包）：见 §六
scripts/                     # 生成链与门禁：gen / verify-gen / check-arch / check-error-codes
                             #   check-handler-wiring / ci-local / e2e-stack / tools-check
deploy/                      # Nginx/systemd 模板、发布/备份脚本、ENV.md
docs/                        # 设计文档受控副本（00~08 + ADR + 附录），先看 docs/README.md
```

**分层与边界铁律**：

1. 业务域内部：`domain`（纯规则）→ `repo`（sqlc）→ `http`（薄 handler）→ `worker`（可选）；**跨域只能 import 对方的 `app`**，Go internal 可见性在编译期兜底。
2. **sqlc 分域 schema 是跨域读写主门禁**：每域一个 `sqlc.yaml` 条目，`schema` 列表 = 本域 + ADR-019 白名单允许读的域；生成期就会拒绝非白名单跨域查询。**禁止把 sqlc 的 schema 指向 `migrations/`**（会绕过门禁）。
3. `cmd/server` 是唯一组合根：显式构造 config → pgxpool → River → 各域 module → mux；**禁止 `init()`、包级可变单例、全局注册表**。
4. 事务：`platform/db.WithTx(ctx, fn)` 把 tx 放 context，可重入（内层复用外层）；错误冒泡到最外层统一回滚；`AfterCommit` 只在最外层提交后执行，回调 ctx 去 tx，禁止 goroutine / River 继承带 tx 的 ctx。
5. 异步：业务写与 River `InsertTx` 同事务；**禁止把作业投递放进 `AfterCommit`**。
6. 时间统一 `platform/clock`（禁止 `time.Now()`）；ID 统一 `platform/ids`。
7. 单文件 ≤400 行、handler ≤80 行、函数 ≤60 行、圈复杂度 ≤10（附录 I）；不写通用 Repository / UnitOfWork / 事件总线 / 第二套抽象。
8. 默认**无跨请求缓存**；确有瓶颈先提 ADR，不要私自加 LRU / 失效器。

---

## 三、常用命令

```bash
# 构建与本地门禁（在仓库根执行）
make build            # -> bin/jufe-algo
make test             # go test ./...（PR 档，无 DB）
go test -race ./...   # 与 CI 一致的 race 档
make vet              # go vet ./...
make gen              # redocly bundle -> sqlc -> oapi-codegen（+ 前端类型，若同级前端仓存在）
make verify           # 生成物确定性 + 已提交性 + Redocly + build/vet/test
make ci               # build + vet + test
make ci-full          # 等价 CI PR 档门禁（调用 scripts/ci-local.sh）
make ci-full ARGS=--with-integration   # 另跑 L3（需 JUFE_TEST_POSTGRES_DSN）
```

运行（`cmd/server` 三个子命令；迁移目录默认 `migrations/`，也可用 `-migrations <dir>` 或 `MIGRATIONS_DIR`）：

```bash
go run ./cmd/server migrate    # goose + River；幂等；空/不存在的迁移目录直接失败
go run ./cmd/server seed       # 幂等创建初始 ADMIN（只读 BOOTSTRAP_ADMIN_*）
go run ./cmd/server serve      # 起服务；启动不迁移，只校验版本 / schema
```

集成测试（L3，真 PG）：

```bash
JUFE_TEST_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable' \
  go test -p 1 -tags=integration ./...
```

- L3 用真实 PG，**必须 `-p 1` 串行**；测试会创建并 DROP `algo_test_*` 数据库。
- 约定 DSN 指向本地一次性 PG（`127.0.0.1:15433/algo`，见 [test/golden/README.md](./test/golden/README.md)）；`test/perfseed` 对 host:port=15433 且库名 `algo` 有硬护栏。
- 未设置 `JUFE_TEST_POSTGRES_DSN` 时 L3 测试 skip；**skip ≠ 通过**。

**`scripts/ci-local.sh`（推荐）**：

```bash
bash scripts/ci-local.sh                  # 等价 CI PR 档（无需 DB）
bash scripts/ci-local.sh --with-integration # 加 L3（需 DSN）
```

它需要 `bash`、`go`、`git`、`npx`、`sqlc`、`oapi-codegen`、`shellcheck`；缺工具会以 `ENV-PREREQ-MISSING` 退出（不是测试失败）。**本机 Windows 没有 Git Bash / WSL 时跑不了，直接看 GitHub CI**；不要用「本机跑不了」当合并理由。

---

## 四、配置与环境变量

- **真相源**：`internal/platform/config/config.go`（实际读取项 + 默认值 + fail-fast 校验）与 [`deploy/ENV.md`](./deploy/ENV.md)。进程只读环境变量（systemd `EnvironmentFile`），不读 YAML。
- `deploy/.env.example` 已是 greenfield 口径（无 Redis / 旧目录；示例 = preflight 校验 = 代码读取），**键名与默认值以 ENV.md 为准**。

| 变量 | 必填 | 说明 |
| --- | --- | --- |
| `DATABASE_URL` | **是** | PostgreSQL DSN；缺失启动 fail-fast |
| `APP_ENV` | 否 | `dev` / `prod`；prod 强制 Secure Cookie |
| `DATA_DIR` | prod 必填 | uploads / exports 根；prod 必须是绝对路径 |
| `HTTP_ADDR` | 否 | 默认 `127.0.0.1:8000`（Nginx 反代） |
| `METRICS_ADDR` | 否 | 默认 `127.0.0.1:9090`；**只允许 loopback** |
| `SESSION_COOKIE_NAME` | 否 | 默认 `jufe_sid` |
| `PLUGIN_MIN_PROTOCOL` | 否 | 插件协议最低版本（426 闸门） |
| `LOG_LEVEL` | 否 | debug / info / warn / error |
| `DB_MAX_CONNS` / `DB_MIN_CONNS` / `DB_LOCK_TIMEOUT` | 否 | 连接池参数（默认 10 / 1 / 4s） |
| `UPLOAD_DIR` / `EXPORT_DIR` | 否 | 默认 `$DATA_DIR/{uploads,exports}` |
| `BOOTSTRAP_ADMIN_USERNAME` / `_PASSWORD` / `_NAME` | seed 用 | 初始管理员；只在 `seed` 使用，密码不落库明文、不打印 |
| `TRUST_FORWARDED_FOR` | prod 建议 true | 应用层限流取 `X-Forwarded-For` 最左值；语义与安全前提见 [ENV.md §1](./deploy/ENV.md) |

- **没有 `SESSION_SECRET`**：Cookie 只含随机 token，服务端按 SHA-256 查库。
- 法务 / 安全：不要提交 `deploy/.env`；日志禁止打印密码、Token、Cookie、完整请求体。

---

## 五、迁移、发布与回滚

- 迁移：`migrations/` 单目录、全局递增编号；每个文件内部先 `CREATE SCHEMA IF NOT EXISTS`，表名带 schema 限定；**不写 Down 段**（无旧版本回滚）。
- `migrate` 子命令：goose → River（`rivermigrate`）→ 校验 12 schema 与版本；重复执行为 no-op（幂等）；迁移目录为空 / 不存在时**非零退出**，防止「没迁移却报成功」。
- **`serve` 启动不迁移**，只校验 schema / 版本；迁移只在发布窗口执行。
- **上线后按 [ADR-021](./docs/架构重构/decisions/ADR-021-上线后迁移纪律切换.md) 切增量模式**：所有 schema 变更前向增量应用到既有库；空库重建仅限上线前 / CI，生产库有数据后禁止以空库重建作为恢复手段；破坏性变更（删列 / 改类型 / 大量回填）需备份 + 发布窗口 + 预演。发布前必须用最新备份恢复到 staging 库跑一次 `migrate`。
- 发布顺序：构建 `bin/jufe-algo` → 安装到 `/opt/jufe-algo/bin` → 渲染 `conf/.env` → `jufe-algo migrate` → 重启 `jufe-algo.service` → 检查 `/healthz`。
- 部署目标目录：`/opt/jufe-algo/{tracker,frontend,bin,conf,data/{uploads,exports},infra,backups}`；日志只进 journald（无 `logs/`）；systemd `jufe-algo.service`（唯一 `EnvironmentFile`、`KillSignal=SIGTERM`、`TimeoutStopSec=60`、停机顺序 HTTP → River → pgxpool）。
- 备份：每日 `pg_dump`（`deploy/scripts/backup-db.sh`，含表级 count/指纹）；**`data/` 文件目录暂无自动备份**；恢复演练见 [OPERATIONS.md](./OPERATIONS.md) §2。
- **不承诺回滚旧版本**（ADR-016）：发布失败就修；数据库备份只用于灾难恢复。
- greenfield 没有「旧库改名 / rebuild-db / 一次性 v1 基线」流程：空库直接 `migrate` 建齐 12 schema；发布只应用增量迁移。
- 部署脚本（`deploy/scripts`）已按 greenfield 契约改造：发布链 = `deploy-release.sh` → `deploy-backend.sh`（含 `migrate-db.sh`）→ Nginx 渲染；一次性 v1 切换只在 `deploy/scripts/legacy/`。命令、护栏与回滚边界见 [DEPLOYMENT.md](./DEPLOYMENT.md) / [OPERATIONS.md](./OPERATIONS.md)。
- **禁止在服务器上手改** Nginx / systemd / 部署脚本；`deploy/.env` / `conf/.env` 不进 git、不能丢。

---

## 六、测试策略

**独立测试原则（硬流程，见附录 I §3）**：实现者不写最终测试、不签测试通过；测试由独立测试子代理从 04 / 08 / OpenAPI / 07 出发编写，独立验证子代理执行并审查边界。实现者自写的测试只能作临时验证，不能作为验收证据。

| 层 | 范围 | 在哪里 |
| --- | --- | --- |
| L1 domain | 纯规则 / 状态机 / 口径 / 校验，表驱动 | 各域 `internal/domain/*_test.go`、`test/unit` |
| L2 usecase | 权限 / 事务 / 副作用 / 端口 fake | 各域 `app/*_test.go` |
| L3 repo | 真实 PG16、约束 / CAS / 并发 / 迁移 | `test/integration`、`test/db`、各域 repo 集成测试 |
| L4 contract | OpenAPI schema 校验真实响应、problem / 分页 / 时间 / 枚举 | `test/contract` + `test/contractkit` |
| L5 e2e | PG + 真实二进制关键链路（登录 / 同步 / 统计 / 任务 / 导出 / 停机） | `test/e2e`、`test/api`、`test/golden` |
| L6 前端 | 见前端仓 AGENTS；本仓只管生成类型 | `src/api/gen/types.ts` |

- **golden**：`test/golden`（指标 / 榜单 / 成就 / 赛历，期望值手算，见 [README](./test/golden/README.md)）；性能基准在 `test/perf` 与 `test/perfseed`。
- 架构 / 边界门禁：`test/arch` + `test/archsupport`（依赖方向、路由、组合根、handler 行数）；`scripts/check-arch.sh`、`scripts/check-handler-wiring.py`。
- 路由 / 中间件：`test/router`、`test/security`、`test/server`；seed：`test/seed`；CLI：`test/cli`；卫生检查：`test/hygiene`（400 行 / 60 行 / `time.Now` / `init`）。
- **L3 必须真实 PG，禁止 sqlmock**；PR 档跑 L3（`integration` job，required check），nightly 每日复跑全量。
- **golden 期望不得由实现者 `-update` 自签**；每个 golden 至少做一次变异自检（改实现必须变红）。

---

## 七、已知坑（精选自附录 H §10）

| # | 坑 | 症状 / 处置 |
| --- | --- | --- |
| 1 | strict-server 默认错误体 | 400 / 401 / 500 返回 `text/plain`。必须在 `NewStrictHandlerWithOptions` 同时注入 `ResponseErrorHandlerFunc`（`httpapi.ErrorEncoder`）与 `RequestErrorHandlerFunc`（`httpapi.RequestErrorEncoder`）；契约测试断言 Content-Type |
| 2 | scs `Cookie.Persist` 默认 true | Cookie 带 Max-Age，违反 ADR-001 会话 Cookie。初始化 Manager 时显式 `Cookie.Persist=false`，并用测试断言 `MaxAge==0` |
| 3 | goose 的 `DO $$ ... END $$;` | 不包 `-- +goose StatementBegin/StatementEnd` 会被按分号错误切分；复杂 DDL 块必须包 |
| 4 | sqlc 的 schema 指向 `migrations/` | 会**绕过 ADR-019 跨域读门禁**（跨域读被放行并生成代码）。必须用 `db/schema/*.sql` |
| 5 | 生成物 diff 检查 | 裸 `git diff` 看不见未跟踪文件，会假绿；用 `scripts/verify-gen.sh`（`git status --porcelain` 兜底），生成后显式提交 |
| 6 | oasdiff 用法 | v1.39.0 **没有 `--base`**，只有位置参数；必须 `oasdiff breaking -o ERR <base-bundle> <revision-bundle>`；可扩展枚举先 `scripts/strip-extensible-enums.py`，删码 / 错码由 `check-error-codes.sh` 兜底 |
| 7 | River migrate | `rivermigrate` 与运行时 client **两处都要设 `Schema: "river"`**；rivermigrate 不建 schema，靠 `00001_init.sql` 预建；迁移后断言 `public.river%` 表为 0 |
| 8 | pgx tx in context | 内层 `WithTx` 必须复用外层；`AfterCommit` 只在最外层；异步 / River 不得继承带 tx 的 ctx（用 `db.WithoutTx`） |
| 9 | CSRF | `CrossOriginProtection` 只做跨域防护，不校验 token；必须自行实现 `X-CSRF-Token` 双提交；插件豁免按精确路径 + 方法前缀 |
| 10 | 生成前未 bundle | 外部 `$ref` 生成失败 / 残留引用；`make gen` 先 `redocly bundle` 再生成，不要直接喂片段 |

> 另：迁移目录为空 / 当前工作目录不对会直接失败（这是故意的）；`make breaking` 目标仍是旧写法，以 H §8 的命令为准。

---

## 八、协作红线

1. **走 PR**：分支 → 推送 → CI 全绿 → squash 合并 → 删除远端分支；greenfield 基线是 `refactor/greenfield`，**负责人批准前不提 PR、不推 `main`**。
2. **CI 必须绿**：`go test -race`、`vet`、生成物 diff、Redocly、oasdiff、错误码、arch / hygiene、shellcheck、docs check 都不许绕过；**禁止 `|| true`、`continue-on-error`、删检查项**。
3. **提交信息按下方「提交信息规范」**；一个 PR 一个主题，小 PR（≤800 行）优先。
4. **`git add` 用显式路径**，不要 `git add -A` 带入无关文件 / 本地配置 / 生成物垃圾。
5. **不改生成物**：`api/gen/go/**`、`internal/*/internal/repo/db/**`、`db/schema/**` 只能由 `make gen` 重生成；生成物与契约同 PR。
6. **不提交密钥**：`deploy/.env`、Token、Cookie、数据库密码、证书私钥永不进 git；gitleaks 会拦。
7. **文档**：改 `docs/` 必须同步受控副本（见下），前后端 README / AGENTS 改动要过链接检查。

### 提交信息规范

提交信息是写给后来的人看的记录。读者没有参与过任何决策，他手上只有 commit 和 diff。

格式：

```
type(scope): 一句话摘要

为什么改、边界在哪。有行为或契约变化时必写；纯机械改动可以只留标题。
```

- `type`：feat / fix / refactor / perf / docs / test / build / ci / chore
- `scope`：受影响的模块（web、api、oji、org、deploy…），不确定可省
- 摘要：中文，50 字以内，动词开头，不加句号，只回答「改了什么」
- 正文：回答「为什么」和「影响哪里」；一件事一行，3~5 行为宜——写不下说明该拆 PR
- 正文不复述 diff：标题加 diff 就能看懂的，不写

不要出现：

- 内部编号与阶段名（W1、M2、D21、R59 之类）——读者没参与过那些决策
- 讨论过程、需求转述、「按负责人要求」
- 「优化了体验」「提升健壮性」这类没有信息量的话
- AI 生成的痕迹与自我描述

好：

```
refactor(web): 去掉顶栏，标题下沉到内容区

顶栏标题与页面 h1 重复，副标题多在讲实现（OJD、游标、分页偏移）。
改为面包屑承载层级，页面头只留标题与右侧操作。
```

差：

```
refactor(web): W1-F04 按讨论结论删 subtitle（第 3 轮）
```

需要时再加页脚：`Refs: #123`、`BREAKING CHANGE: <影响与迁移方式>`。

### 文档只写现状

仓库里只保留描述**当前状态**的文档：架构、契约、规则、设计基线。
计划、进度、决策记录、踩坑过程不进仓库——过程材料放工作区 `worknotes/`（不在任何 git 仓内），
稳定结论回写到本文档或对应设计文档，**变更的理由写进 commit 正文**。

---

## 九、文档索引

| 文档 | 内容 |
| --- | --- |
| [docs/README.md](./docs/README.md) | 文档唯一导航（先看这份） |
| [00 总纲](./docs/架构重构/00-契约与架构重构总纲.md) | 技术栈决策 / 10 模块 / 契约 / 部署 / v1 现网事实 |
| [03 目标架构](./docs/架构重构/03-业务域拆分与目标架构.md) | 域边界 / 依赖 / 读契约 / 事务 / 权限 |
| [04 测试策略](./docs/架构重构/04-测试策略与可测性.md) | L1~L6 / 各域最低测试集 / golden / CI |
| [07 数据库](./docs/架构重构/07-数据库设计-v2.md) | 12 schema / 45 表 / 约束 / 索引 |
| [08 业务规则](./docs/架构重构/08-业务规则与流程规格.md) | 权限矩阵 / 指标 / 流程 / 状态机 / API 资源 |
| [附录 H](./docs/架构重构/附录/H-W0执行手册.md) | 环境 / 生成链 / env / 迁移 / 部署 / 已知坑 |
| [附录 I](./docs/架构重构/附录/I-复杂度预算与测试独立化.md) | 复杂度预算 / 独立测试协议 |
| [deploy/ENV.md](./deploy/ENV.md) | 环境变量权威清单（与 config.go 对齐） |
| [DEPLOYMENT.md](./DEPLOYMENT.md) | 一页部署（greenfield）：拓扑 / 目录 / 环境变量 / 发布与回滚 / v1 切换 |
| [OPERATIONS.md](./OPERATIONS.md) | 日常运维：备份与恢复演练 / 巡检 / 日志 / 指标 / 证书 / 故障处理 |
| [deploy/QUICKSTART.md](./deploy/QUICKSTART.md) | 装机细节 / 常见排障 |
| [CHANGELOG.md](./CHANGELOG.md) | 版本变更历史 |
