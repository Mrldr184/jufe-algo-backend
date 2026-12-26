# JUFE Algo Backend — AGENTS.md

本仓唯一权威说明。架构看 [代码怎么组织](./docs/代码怎么组织.md) 与 [数据长什么样](./docs/数据长什么样.md)；接口看 [接口怎么走](./docs/接口怎么走.md)；执行细节与坑见 [本地跑起来](./docs/本地跑起来.md) 与 [部署与运维](./docs/部署与运维.md)。

## 1. 技术栈

| 层 | 选型 |
| --- | --- |
| 语言 | Go 1.27（`go.mod` 1.27.5；CI 1.27.5） |
| HTTP | `net/http` + `ServeMux`；`oapi-codegen` strict-server |
| 数据库 | PostgreSQL 16 单库 `algo`；`pgx/v5` + `pgxpool` + `sqlc` |
| 迁移 | `goose/v3`，`migrations/` 单目录、全局递增 |
| 作业 | River（PG 队列，业务写与 `InsertTx` 同事务） |
| 会话 | `scs/v2` + 自研 PG Store（`platform.sessions`） |
| 密码 / ID | Argon2id；UUIDv7（`platform/ids`） |
| 明确没有 | Redis、asynq、Kratos、GORM、protobuf/gRPC、第二套路由或队列 |

业务规则写在 `docs/` 的业务篇里；权限与可见性只在 [权限与可见性](./docs/权限与可见性.md) 维护。

## 2. 目录与分层

```text
cmd/server/        唯一组合根：main / serve / migrate / seed / river / health / 装配
api/openapi/       契约真相源（root / public / private + components）
api/gen/go/        oapi-codegen 生成物，禁止手改
internal/platform/ 共享内核：audit authz clock config db httpapi httpkit ids log metrics problem session storage tx
internal/<domain>/ 10 个模块：iam org team oji ojdata task culture content export adm
  app/  module.go  internal/{domain,repo,http,worker}/
migrations/        goose 单目录；db/schema/ 是 pg_dump 快照，供 sqlc
test/              独立测试层；scripts/ 生成链与门禁；deploy/ 模板与脚本
```

1. 域内 `domain`（纯规则）→ `repo`（sqlc）→ `http`（薄 handler）→ `worker`；**跨域只 import 对方的 `app`**。
2. sqlc 的 schema 只指向 `db/schema/*.sql`；指向 `migrations/` 会绕过 ADR-019 跨域读门禁。
3. `cmd/server` 是唯一组合根；禁止 `init()`、包级可变单例、全局注册表。
4. 事务用 `platform/db.WithTx`，可重入；`AfterCommit` 只在最外层；River 不继承带 tx 的 ctx。
5. 业务写与 `InsertTx` 同事务；作业投递不放进 `AfterCommit`。
6. 时间用 `platform/clock`，ID 用 `platform/ids`。
7. 单文件 ≤400 行、handler ≤80 行、函数 ≤60 行、圈复杂度 ≤10。
8. 默认无跨请求缓存；加缓存先提 ADR。

## 3. 命令

```bash
make build && make test && make vet
go test -race ./...        # PR 档
make gen && make verify    # bundle -> sqlc -> oapi-codegen
go run ./cmd/server migrate|seed|serve
bash scripts/ci-local.sh [--with-integration]   # 等价 CI
```

L3 集成测试要真 PG，`-p 1` 串行；未设 `JUFE_TEST_POSTGRES_DSN` 时 skip，**skip 不等于通过**。Windows 无 bash 时以 CI 为准。

## 4. 配置

真相源：`internal/platform/config/config.go` + [`deploy/ENV.md`](./deploy/ENV.md)。只读环境变量，不读 YAML。必填 `DATABASE_URL`；`APP_ENV`、`DATA_DIR`、`HTTP_ADDR`（默认 `127.0.0.1:8000`）、`METRICS_ADDR`（仅 loopback）、`PLUGIN_MIN_PROTOCOL`、`LOG_LEVEL`、连接池四项、`BOOTSTRAP_ADMIN_*`（仅 seed）。

无 `SESSION_SECRET`（Cookie 只含随机 token）；日志禁止打印密码、Token、Cookie、请求体。

## 5. 迁移与发布

- `migrations/` 全局递增，先 `CREATE SCHEMA IF NOT EXISTS`；**不写 Down 段**。
- `migrate` 幂等：goose → River → 校验 12 schema；目录空则非零退出。`serve` 不迁移。
- 发布：构建 → 装二进制 → 渲染 `conf/.env` → `migrate` → 重启 → `/healthz`。
- 生产有数据后禁止空库重建；破坏性变更要备份 + 窗口 + 预演（[ADR-021](./docs/决策记录/ADR-021-上线后迁移纪律切换.md)）。不承诺回滚旧版本（ADR-016）。
- 目录 `/opt/jufe-algo/{tracker,frontend,bin,conf,data,infra,backups}`；日志只进 journald。
- **禁止服务器手改** Nginx / systemd / 脚本；`deploy/.env` 不进 git、不能丢。

## 6. 测试

**独立测试**：实现者不写最终测试、不签通过；测试由独立子代理按契约、业务篇与数据设计编写并执行。

| 层 | 范围 | 位置 |
| --- | --- | --- |
| L1 domain | 纯规则 / 状态机 / 口径 / 校验 | 各域 `internal/domain`、`test/unit` |
| L2 usecase | 权限 / 事务 / 副作用 / fake | 各域 `app` |
| L3 repo | 真 PG16：约束 / CAS / 并发 / 迁移 | `test/integration`、`test/db` |
| L4 contract | OpenAPI 校验真实响应、problem、分页、枚举 | `test/contract` |
| L5 e2e | PG + 真二进制关键链路 | `test/e2e`、`test/api`、`test/golden` |
| L6 生成类型 | 本仓只负责生成 | `src/api/gen/types.ts` |

- **只测契约与行为**：状态码、错误码、权限、状态机、口径、幂等、事务回滚、并发结果。
- 不断言内部结构：私有函数、SQL 文本、日志文案、字段顺序、repo 调用次数。
- 重构不该让测试红；红了先怀疑测试绑了实现。需求变更先改断言再改实现。
- golden 期望不得由实现者 `-update` 自签，至少做一次变异自检。
- L3 必须真 PG，禁止 sqlmock。
- **批量改注释或文案后跑 `go vet -tags=integration ./...`**：`go build` 与 `go vet` 默认不带标签，会跳过集成测试文件，本地全绿而 CI 红。

## 7. 已知坑

| 坑 | 处置 |
| --- | --- |
| strict-server 错误体默认 `text/plain` | 注入 `httpapi.ErrorEncoder` 与 `RequestErrorEncoder`；契约测试断言 Content-Type |
| `scs` 的 `Cookie.Persist` 默认 true | 显式设 false，测试断言 `MaxAge==0` |
| goose 遇 `DO $$ … $$;` 被按分号切 | 包 `-- +goose StatementBegin/StatementEnd` |
| sqlc schema 指向 `migrations/` | 绕过跨域读门禁；只用 `db/schema/*.sql` |
| 裸 `git diff` 看不见未跟踪文件 | 用 `scripts/verify-gen.sh`（`git status --porcelain` 兜底） |
| oasdiff v1.39 无 `--base` | `oasdiff breaking -o ERR <base> <revision>`；可扩展枚举先 strip |
| River migrate 两处 schema | `rivermigrate` 与运行时 client 都设 `Schema: "river"` |
| pgx 事务上下文 | 内层 `WithTx` 复用外层；异步用 `db.WithoutTx` |
| `CrossOriginProtection` 不校验 token | 自行实现 `X-CSRF-Token` 双提交 |
| 直接喂片段给生成器 | `make gen` 先 `redocly bundle` |

## 8. 协作

1. **GitHub Flow（主干开发 + 短生命周期特性分支）**：`main` 是发布分支，只接受从 `dev/*` 合并进来的改动；不得直接提交或推送 `main`。
   - 每次开发从 `main` 拉新分支 `dev/<主题>`（例：`dev/roster-clear`、`dev/task-delete`），在该分支上完成全部工作。
   - 开发完成、CI 全绿后提 PR 合回 `main`：**squash 合并并删除分支**。
   - 不使用长期开发线分支：`refactor/greenfield` 已停用，不在其上开发。
   - 发布从 `main` 打 tag（`vX.Y.Z`），部署按 tag reset。
2. CI 不许绕过：`go test -race`、vet、生成物 diff、Redocly、oasdiff、错误码、arch / hygiene、shellcheck、docs。
3. 一个 PR 一个主题，小 PR 优先；`git add` 用显式路径。
4. 不改生成物；生成物与契约同 PR。
5. 不提交密钥；`deploy/.env`、Token、Cookie、私钥不进 git。
6. 改 `docs/` 后跑文档链接检查。
7. 改权限必须同一个 PR 改三处：`internal/platform/authz/policy.go`、`docs/权限与可见性.md`、对应的 HTTP 用例；漏了文档不会有机器报错，靠 review 抓。

### 提交信息

`type(scope): 摘要`，≤50 字、动词开头、不加句号；正文说为什么与影响，3~5 行；不复述 diff。

不写：阶段编号、讨论过程、「按负责人要求」、空话、AI 自述。页脚按需 `Refs:` / `BREAKING CHANGE:`。

### 文档

- 只写当前状态；计划、进度、踩坑不进仓库。
- 不引用工作区或兄弟仓，本仓自足。

### 界面文案与注释

- 界面文案只服务使用者：后果、下一步、限制；不写实现细节、维护者自证，也不写「表头吸顶、可横向滚动」这类说明。
- 代码注释只解释为什么，不复述 UI 行为与 DOM 结构。
- 发现这类「小话」直接删，不留成注释或测试断言。

## 9. 文档索引

| 文档 | 内容 |
| --- | --- |
| [docs/README.md](./docs/README.md) | 文档导航：新人路线与按主题查 |
| [平台是什么](./docs/平台是什么.md) | 平台解决什么问题、六个 OJ、四种角色 |
| [数据从哪里来](./docs/数据从哪里来.md) | 抓取与插件两条链路、断点、停更闸门 |
| [统计怎么算](./docs/统计怎么算.md) | 三个数字、力扣例外、榜单快照 |
| [接口怎么走](./docs/接口怎么走.md) | 请求链路、错误体、分页、契约生成 |
| [页面与路由](./docs/页面与路由.md) | 前端分层、路由守卫、取数与五态 |
| [数据长什么样](./docs/数据长什么样.md) | 12 schema / 44 表 / 2 只读视图 |
| [代码怎么组织](./docs/代码怎么组织.md) | 分层、跨域、事务、复杂度预算 |
| [测试怎么做](./docs/测试怎么做.md) | 六层、独立测试、CI 门禁 |
| [本地跑起来](./docs/本地跑起来.md) | 环境、命令、生成链、已知坑 |
| [部署与运维](./docs/部署与运维.md) | 拓扑、发布、备份、故障速查 |
| [版本与工具链](./docs/版本与工具链.md) | 版本矩阵与升级纪律 |
| [决策记录](./docs/决策记录/) | 34 篇决策记录，按主题分组 |
| [deploy/ENV.md](./deploy/ENV.md) | 环境变量 |
| [DEPLOYMENT.md](./DEPLOYMENT.md) / [OPERATIONS.md](./OPERATIONS.md) | 部署 / 运维 |