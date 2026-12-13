# H · 执行手册（环境 / 生成链 / 坑清单）

> 状态：本文保留环境 / 生成链 / 坑清单，作为开工参考。
> 约定：本文给的是**默认值/推荐实现**；标「实测」的项以工具链 smoke 结果为准。

## 0. 本机环境矩阵（2026-12-07 实测）

| 项 | 本机 | 要求 | 动作 |
| --- | --- | --- | --- |
| Go | 1.27.5 | 1.27.x | 可用 |
| Node | 24.15.0 | 22.12+（CI/部署统一 22 LTS） | 用 nvm/fnm 切 22.12+ 做 smoke；本机 24 仅开发；**本机已装便携 v22.23.5**（npm 10.9.9） |
| npm | 11.12.1 | 随 Node | 用 `npm ci`（package-lock 进 git） |
| Docker | CLI 29.9.3；daemon 未启动（2026-12-07 实测 npipe 连接失败） | 任意 | 启动 Docker Desktop（**本机实际路径 `D:\Docker\Docker\Docker Desktop.exe`**，非 C 盘）；用 PG16 容器（本机无 psql） |
| PostgreSQL | 无本地 psql | 16.x | `docker run --name jufe-pg -e POSTGRES_PASSWORD=dev -p 55432:5432 -d postgres:16-alpine` |
| git | 2.54.0 | 任意 | 可用 |
| sqlc | 未装 | ≥1.30 | `go install github.com/sqlc-dev/sqlc/cmd/sqlc@<实测版本>` |
| oapi-codegen | 未装 | v2.9.0 | `go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0`；runtime v1.9.1+ 进 go.mod |
| goose | 未装 | 锁版本 | `go install github.com/pressly/goose/v3/cmd/goose@<实测版本>` |
| Redocly / oasdiff / golangci-lint | 未装 | 锁版本 / 可选 | Redocly 走 npm devDependency；oasdiff 走官方二进制；golangci 可选 |
| Go 模块网络 | 默认 GOPROXY 不可达（2026-12-08 实测 curl exit 28） | 本机 `https://goproxy.cn,direct`；CI 默认 `proxy.golang.org,direct` | 本机 `export GOPROXY=https://goproxy.cn,direct`（可代理 sumdb，无需关 GOSUMDB）；**CI 不得用镜像** |

## 1. 仓库、module 与目录

> **目录树以 [00 §3.1](../00-契约与架构重构总纲.md) 为唯一来源**（当前实现树；平台包 / 测试层以该节为准）。本节只保留至今仍生效的固定项；db/schema 等生成链目录见 §7。

- Go module：沿用现有 `module jufe-algo`（旧 go.mod 已是该值；改名需同步所有 import）。
- 二进制名：`jufe-algo`（serve / migrate / seed 子命令）。
- 前端：`jufe-algo-frontend/` 的 `src/{app,pages,features,shared,api/gen}` + `packages/userscript/`；旧 `views/utils/api.ts` 已删除。

## 2. 依赖与版本

后端：Go 1.27.x；pgx/v5 + pgxpool；sqlc（sql_package=pgx/v5）；goose/v3；river v0.45.x；scs/v2 v2.9.x；alexedwards/argon2id；google/uuid v1.6+；prometheus/client_golang；golang.org/x/sync（errgroup）；xuri/excelize/v2；log/slog。

前端：Vue 3.5、TypeScript 5.9、Vite 8、Pinia、vue-router、openapi-fetch 0.17.x、openapi-typescript 7.13.x、ECharts、marked、DOMPurify、Vitest/happy-dom/@vue/test-utils/MSW、Playwright、esbuild（userscript IIFE）；**@tanstack/vue-query 已于 2026-12-09 移除（代码从未使用）**；当前服务端状态由 feature composable（`use<X>.ts`）+ `ref/computed` + 显式轮询承载。

规则：全部锁精确版本；精确值见 [工具链版本](../工具链版本.md)、00 §2 与 ADR-014。

## 3. sqlc 分域配置（关键：schema 来源）

结论（默认）：**goose 迁移是 schema 真相源；sqlc 读取 `db/schema/<schema>.sql`（由迁移后在空库上 `pg_dump --schema-only --schema=<schema>` 生成，CI 校验与迁移一致）**。**sqlc 的 schema 必须指向 `db/schema/*.sql`；理由不是「解析失败」**（实测 sqlc v1.30.0 能解析 goose 迁移文件、迁移目录、含 Down 段与 `StatementBegin` 的文件，全部 exit 0），**而是「指向 migrations/ 会让 ADR-019 跨域读门禁失效」**——例如 iam 条目读 `org.memberships` 会被放行并生成代码（正常应报 `schema "org" does not exist`），属安全/边界问题而非工具限制（见 `.tmp/gen/EVIDENCE-gen.log` 违约样例 1~3）。

`sqlc.yaml`（version 2）示例（片段）：

```yaml
version: "2"
sql:
  - name: iam
    engine: postgresql
    schema: ["db/schema/platform.sql", "db/schema/iam.sql"]
    queries: "internal/iam/internal/repo/queries"
    gen:
      go:
        package: "iamrepo"
        out: "internal/iam/internal/repo/db"
        sql_package: "pgx/v5"
  - name: ojdata
    engine: postgresql
    schema: ["db/schema/platform.sql", "db/schema/iam.sql", "db/schema/org.sql", "db/schema/team.sql", "db/schema/ojdata.sql"]
    queries: "internal/ojdata/internal/repo/queries"
    gen:
      go:
        package: "ojdatarepo"
        out: "internal/ojdata/internal/repo/db"
        sql_package: "pgx/v5"
```

要点：
- 每域一个 `sql` 条目；`schema` 列表 = 本域 + ADR-019 允许读域（只有 OJD/reporting 需要 iam/org/team）。
- 生成代码放 `internal/<domain>/internal/repo/db`（私有）；查询 .sql 放 `internal/<domain>/internal/repo/queries`。
- 查询里显式写 schema 限定（`iam.users`），不依赖 search_path。
- CI：`make sqlc && git diff --exit-code`；新增跨域查询到错误域时 sqlc generate 必须失败（违约样例须覆盖此路径）。
- sqlc 对非 public schema 的兼容性：已在 sqlc v1.30.0 实测（旧 issue #79 早已修）。
- `overrides`（S7）：`uuid -> github.com/google/uuid.UUID`、`timestamptz -> time.Time`、`jsonb -> json.RawMessage`、`text[] -> []string`、`uuid[] -> []uuid.UUID`；`emit_json_tags: true`、`emit_empty_slices: true`，避免 repo 层到处 `pgtype.UUID`。
- 生成前先 bundle（S8）：`redocly bundle api/openapi/root.yaml -o .tmp/root.bundle.yaml`，public/private 各自 bundle；oapi-codegen/openapi-typescript 读 bundle；bundle 产物进 CI diff（openapi-typescript 7.13 对本地外部 `$ref` 的行为已实测）。

## 4. oapi-codegen / strict-server 与多模块装配

配置（public 与 private 各一份，`api/gen/go/{public,private}`）：

```yaml
package: publicapi
generate:
  std-http-server: true
  strict-server: true
  models: true
output: api/gen/go/public/server.gen.go
```

装配（避免在 cmd/server 写巨型适配层，也不暴露各域 internal/http）：
1. 每域 `module.go` 定义一个公开窄接口 `PublicHandler`（方法签名 = 生成的 StrictServerInterface 的交集子集）与 `PrivateHandler`；具体实现放 `internal/<domain>/internal/http`。
2. `cmd/server` 定义组合结构体：

```go
type strictHandlers struct {
    iam.PublicHandler
    org.PublicHandler
    // ... 10 个域
}
```

3. 把 `strictHandlers` 传给 `publicapi.NewStrictHandler(...)` / `privateapi.NewStrictHandler(...)`，再挂到 ServeMux。
4. 方法名重复会在编译期报 ambiguous（这是好事，说明两个域抢同一端点）；缺方法也会编译失败——以此保证不漏端点。
5. strict-server 只保证签名/响应类型，不校验入参；入参校验仍在 handler + 契约测试。生成器默认错误处理要替换为 problem+json（见 §10-3）。
6. **operationId 稳定**：每个 operation 显式写 `operationId`（如 `postAuthSession`、`getUserStatistics`），生成 Go 方法名稳定；禁止重复/留空（留空会按路径推导，改路径即改接口）。
6b. **组件骨架**：`components/{problem,page,enums,errors,pagination,security}.yaml` 各 1 个完整示例；problem 固定 type/title/status/detail/instance/code/trace_id/metadata；Page 固定 items/self/first/prev/next/last；securitySchemes = Cookie `jufe_sid` + Header `X-Plugin-Token`（device token）+ Header `X-Plugin-Session-Token`（同步会话 token，TTL 30min；旧 v1 的 `X-Jufe-Sync-Session` 作废）。
6c. **multipart（S9）**：加一个 multipart 上传冒烟；实测 oapi-codegen v2.9 对 `multipart/form-data`/`format: binary` 的服务端绑定；不支持则「上传接口手写 handler、不进生成器」并写 ADR-005 修订。
7. 生成 handler 的 404/405/500 要替换为 problem+json（oapi-codegen strict 的 request/response error handler 选项）；契约测试断言 Content-Type。**必须同时注入两个 error handler：`ResponseErrorHandlerFunc` = `httpapi.ErrorEncoder(logger)`、`RequestErrorHandlerFunc` = `httpapi.RequestErrorEncoder()`**（在 `NewStrictHandlerWithOptions` 的 options 里；每个新域接线都会踩一次——不注入时生成 handler 把 400/401 写成 `text/plain`，实测过 500/纯文本）。
8. OpenAPI 3.1 允许子集（已定稿）：允许 `type: ["T","null"]`（先 smoke）、普通 `$ref`；禁用 webhooks/callbacks/$dynamicRef/unevaluatedProperties/复杂 oneOf 判别器。失败回退 3.0.3 需新 ADR。

## 5. 组合根与构造顺序

`cmd/server` 显式构造（禁止 init/全局单例）：
1. config（env 校验 fail-fast）→ slog → metrics → pgxpool。
2. migrate（仅 migrate 子命令；serve 启动不迁移）。
3. ADM 最小实现（audit.Writer / config.Reader）——所有写域依赖它，必须先建。
4. 按依赖序建域：IAM → ORG（需 IAMReader）→ TEAM（IAM/ORG）→ OJD（IAM/ORG/TEAM Reader）→ OJI（OJD Writer）→ TASK（OJD）→ CUL → CNT → EXP（IAM/ORG/OJD/TASK）→ 最后 ADM 查询/后台页（可选）。
5. River client/worker 注册（InsertTx 用同一个 pool）；周期作业在 leader 上跑。
6. 路由：public/private 两个 StrictHandler + ServeMux；`/healthz` 独立。
7. 信号：`signal.NotifyContext(SIGTERM/SIGINT)` → HTTP Shutdown(≤10s) → River.Stop(≤15s，SoftStopTimeout=15s，超时 StopAndCancel) → pgxpool.Close。

注意：OJD 构造时需要 IAM/ORG/TEAM 的 Reader，OJI 构造时需要 OJD Writer；上述顺序已避开环。**删号 Purger 是典型倒置**：IAM 只定义 `Purger` 接口；cmd/server 先构造 8 域 + reporting 的 Purger，最后构造 `iam.DeleteService` 并注入 IAM handler（不要包级注册表）。若某域构造需要事后注入的接口（如 ADM audit），同样「先定义接口、实现后注入」，不允许包级全局。

## 6. 环境变量与配置（默认）

| 变量 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `DATABASE_URL` | 是 | — | `postgres://user:pass@127.0.0.1:55432/algo?sslmode=disable` |
| `DB_MAX_CONNS` | 否 | `10` | pgxpool 最大连接数（生产建议按 2C3.5G 调） |
| `DB_MIN_CONNS` | 否 | `1` | pgxpool 最小空闲连接（须满足 `0 ≤ MIN ≤ MAX`） |
| `DB_LOCK_TIMEOUT` | 否 | `4s` | 池级 lock_timeout（RuntimeParams；防长事务阻塞）；取值 `[1s, 30s]` |
| `SESSION_COOKIE_NAME` | 否 | `jufe_sid` | HttpOnly+Secure+SameSite=Lax；Cookie 只含随机 token，不签名/不加密（无 SESSION_SECRET）。**必须 `Cookie.Persist=false`**（scs 默认 true 会带 Max-Age）；需要持久 Cookie 时只对那一个会话写 `RememberMe(true)`（ADR-030，见 §10 坑 #27）。会话时长不设 env：常量在 `internal/platform/session/manager.go` |
| `BOOTSTRAP_ADMIN_USERNAME` | 否 | `jufe_admin` | 仅 `seed` 读取，幂等创建；serve 不创建 |
| `BOOTSTRAP_ADMIN_PASSWORD` | 否 | — | 仅 `seed` 读取一次；不落库明文；首次登录强制改密 |
| `BOOTSTRAP_ADMIN_NAME` | 否 | `管理员` | |
| `DATA_DIR` | **prod 必填 / dev 可默认** | dev `./data`；prod 无默认 | uploads/exports 根。dev 默认 `./data`；`APP_ENV=prod` 时**必须**显式提供且为绝对路径，缺失或不绝对 fail-fast（已实现，配置校验在 `internal/platform/config`） |
| `UPLOAD_DIR` / `EXPORT_DIR` | 否 | `$DATA_DIR/{uploads,exports}` | CUL/EXP 独占 |
| `CULTURE_ASSET_GC_ENABLED` | 否 | `true` | 文化图片孤儿清理作业开关（08 §2.13-12 / ADR-031） |
| `CULTURE_ASSET_GC_DRY_RUN` | 否 | `false` | 只统计候选、不删行也不删文件 |
| `CULTURE_ASSET_GC_INTERVAL` | 否 | `12h` | 两轮之间的间隔，取值 `[1h, 24h]` |
| `CULTURE_ASSET_GC_GRACE` | 否 | `24h` | 宽限期：早于 `now-grace` 的孤儿才可回收，取值 `[0, 720h]` |
| `CULTURE_ASSET_GC_BATCH` | 否 | `200` | 单事务批大小，取值 `[1, 1000]`；单次最多 50 批 |
| `HTTP_ADDR` | 否 | `127.0.0.1:8000` | Nginx 反代 |
| `METRICS_ADDR` | 否 | `127.0.0.1:9090` | `/metrics` 仅本机；**强制 loopback**——非 loopback 地址（如 `0.0.0.0:9090`）拒绝启动（已实现，见 `internal/platform/metrics`） |
| `APP_ENV` | 否 | `dev` | dev/prod；prod 强制 Secure Cookie |
| `LOG_LEVEL` | 否 | `info` | slog |
| `PLUGIN_MIN_PROTOCOL` | 否 | `1` | 426 闸门 |

- 配置从 env 读取（0600 env 文件，systemd EnvironmentFile），不读 YAML。
- 缺失必填项启动失败并打印明确信息。
- 本机 smoke 最小集：`DATABASE_URL` + `BOOTSTRAP_ADMIN_PASSWORD` + `DATA_DIR`（指向临时目录；dev 可省略，默认 `./data`）。
- 密码/令牌：Argon2id m=64MiB/t=3/p=2（salt 16B/key 32B/PHC）；session/device/code/claim_code = 32B 随机 + SHA-256 hex；CSRF token = 32B 随机存 session data，常数时间比较。
## 7. 迁移、schema 同步与测试库

1. `migrations/` **单目录、全局递增编号**（goose 默认单版本表）；每个迁移文件内先 `CREATE SCHEMA IF NOT EXISTS <schema>;`，表名带 schema 限定；不再按 schema 分目录/分版本表。
2. `migrate` 子命令：按编号顺序执行（幂等），再执行 River migrate（`rivermigrate`），最后校验 12 schema 齐全与 goose 版本；失败非零退出。空库一次建齐 12 schema；上线前完成空库重建演练。
    - **rivermigrate 默认落 `search_path`（本项目 = public）**：必须同时设置 `rivermigrate.Config{Schema: "river"}`（迁移）与 `river.Config{Schema: "river"}`（运行时客户端）——**两处独立配置，都要设**，否则迁移建在 river、客户端去 public 找表。
    - **rivermigrate 不执行 `CREATE SCHEMA`**（schema 缺失时直接 `ERROR: schema "river" does not exist (SQLSTATE 3F000)`）；故迁移首条已预建 `CREATE SCHEMA IF NOT EXISTS river;`（`00001_init.sql:38`，`db/schema/river.sql` 同）。
    - **migrate 后必须断言 `SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename LIKE 'river%'` = 0**（唯一能自动抓到「忘写 Schema」的守门条件，进 CI/启动自检）。
3. **DDL 来源**：`db/schema/*.sql` + `migrations/00001_init.sql`；DDL 与 07 对照维护。
4. 迁移文件不写 Down 段（空库重建；生产不回滚旧版）；每文件只做加法/建 schema。
5. **sqlc schema 源**：迁移完成后在空库上生成 `db/schema/<schema>.sql`（CI 持续校验；与单目录迁移对应）：

```bash
pg_dump --schema-only --no-owner --no-privileges --schema=<schema> "$DATABASE_URL" > db/schema/<schema>.sql
```

    `db/schema/` 进 git；CI 重新生成并 `git diff --exit-code`。迁移与 schema 不一致 → CI 红。

> 本机未装 psql/pg_dump：用 `docker exec <pg容器> pg_dump ... > db/schema/x.sql`；CI 用 postgres:16 镜像自带 pg_dump。
6. 本地/CI 测试库：docker `postgres:16-alpine`；testcontainers 或 CI service；每个测试包一个 database（`algo_test_<pkg>`，内含 12 schema），migrate 一次，测试内 `TRUNCATE` 限本域 schema。
7. seed：`cmd/seed` 幂等；**生产唯一 ADMIN 创建入口**（serve 只校验至少一个 ADMIN）；seed 只建 ADMIN；测试 fixture 与 seed 同源（`test/golden/testdata`、`test/perfseed`）。
8. 生产 `migrate` 在发布前单独执行（systemd ExecStartPre 或部署脚本），serve 启动不迁移。

## 8. Makefile / CI 骨架

```makefile
tools:      # 安装/校验固定版本 sqlc、oapi-codegen、goose
sqlc:       # sqlc generate（分域）
oapi:       # oapi-codegen public/private（strict-server）
gen: sqlc oapi   # 前端 openapi-typescript 在 frontend 仓 npm run gen:api
lint:       # go vet + golangci-lint（可选）+ redocly lint
test:       # go test -race ./...（L1/L2/L4 + boundary tests）
verify: gen   # 生成物 diff 0 + redocly + oasdiff + go test + 前端 lint/type/test/build + userscript build
verify-integration:  # docker PG16 + go test -tags=integration ./...
build:      # go build -ldflags "-X main.version=$(git describe --tags --always --dirty)" -o bin/jufe-algo ./cmd/server
```

- CI 分两段：先做三档 workflow + Go/Node 版本/缓存/artifacts + build/test（空流水线绿）；再接 Redocly/oasdiff/sqlc diff/生成物 diff/跨域读违规样例（违约必须红）。
- **PR 不跑 L3（真实 PG）**：PR = L1/L2/L4 + boundary + 契约（无 PG）；nightly = L3 全量 + e2e + golden + Playwright；release = 空库 migrate+seed+启动+备份恢复 smoke。
- 工具版本从 [工具链版本](../工具链版本.md) 读取；CI 不写 `latest`；`make tools` 先校验版本再安装。
- `make oapi` 必须先 `redocly bundle`；生成物 diff 覆盖 api/gen、db/schema、前端 types。
- **生成链 / 门禁脚本清单**（`scripts/`）：
  - `gen.sh` / `verify-gen.sh`：一键生成（sqlc + oapi-codegen + 前端 types）与生成物确定性/已提交校验（两次生成逐字节 + `git status --porcelain`）。
  - `strip-extensible-enums.py`：oasdiff diff 前，对声明 `x-extensible-enum` 的 schema 剥掉 `enum`，**仅为消除「新增枚举值」的假阳性**。
  - `check-error-codes.sh`：错误码词表一致性门禁——Go 常量（`internal/platform/problem/codes.go`）必须与 spec 的 enum/x-extensible-enum 完全相等，**补上剥 enum 后缺失的删码/错码检测**。
  - `tools-check.sh`：按 [工具链版本](../工具链版本.md) 校验本地/CI 工具版本（禁止 latest）。
- **oasdiff（v1.39.0 实测口径）**：`oasdiff breaking -o ERR <base-bundle.yaml> <revision-bundle.yaml>`。
  - **位置参数**：只接受 `base revision` 两个位置参数；`--base` 标志不存在（实测 `unknown flag: --base`），`--revision` 同理。
  - **必须 `-o ERR`**：不加时即使有 error 级变更也可能 `exit 0`（假门禁）。
  - **可扩展枚举的假阳性**：oasdiff 把「新增枚举值」判为 error 级（`response-property-enum-value-added`）；`x-extensible-enum` **只在没有 `enum` 时**才抑制，两者并存仍误报（实测 5 error / exit 1）。做法：保留 `enum`（保住 codegen 枚举类型），diff 前用 `scripts/strip-extensible-enums.py` 对「声明可扩展」的 schema 剥掉 enum。
  - **用意声明**：剥 enum **只用于降低 oasdiff 假阳性**，不是绕过门禁——删码/写错码由 `scripts/check-error-codes.sh` 兜底（Go 常量集合 == spec 词表，含 enum 与 x-extensible-enum 三者一致），两者合起来才是完整门禁。
  - 生成物目录加入 `git diff --exit-code`（未跟踪文件用 `git status --porcelain` 兜底）。
- gitleaks/shellcheck/docs check 沿用旧仓 CI 步骤（可复用 `.github/workflows/ci.yml` 结构，按需扩三档）。
- 前端 CI：`npm ci && npm run lint && npm run type-check && npm run test && npm run build && npm run gen:api && git diff --exit-code`。

## 9. 部署契约（Nginx / systemd / 目录）

**Nginx（替代旧 locations.inc）**：
- `/api/` → `proxy_pass http://127.0.0.1:8000`（**路径不改写**）；`/userscript/` → 静态；其余 → SPA `try_files $uri /index.html`。
- `/healthz` 用精确 `location = /healthz`：`map $remote_addr $healthz_allowed` 只放行 `127.0.0.1`/`::1`，其余 `return 404`；**绝不能落到 SPA try_files**（否则外网探针拿到 200 HTML，监控永远看不到故障）。
- 入口不做 IP 限流（ADR-027）：Nginx 不配置 `limit_req`；登录/认领/教师注册/插件/普通 API 的 429 已从契约删除。
- `/api/` 直通；`client_max_body_size 8m`（上传/名单）；`proxy_read_timeout 120s`（导出创建/长查询）。
- 错误页：413/502/504 → `error_page <code> /problem/<code>.json;` + `deploy/nginx/problem/{413,502,504}.json`（固定 type/code/title/status）。**不带 `=`**：带 `=` 会把响应码改写成静态文件的 200，错误页必须保留原状态码；应用返回的 429（业务配额）原样透传；`trace_id` 不能由 Nginx 动态写，由 Go 日志用 `$request_id` 关联；安全头（HSTS/CSP 按现状）。
- 同源部署，不需要 CORS；Cookie Secure 依赖 HTTPS（IP 证书）。

**systemd（与 `deploy/systemd/jufe-algo.service.tpl` 对齐，2026-12-09）**：

```ini
[Unit]
Description=JUFE Algo backend (greenfield monolith, serve subcommand)
After=network-online.target docker.service
Wants=network-online.target docker.service
StartLimitIntervalSec=60
StartLimitBurst=10

[Service]
Type=simple
User=jufe
Group=jufe
WorkingDirectory=/opt/jufe-algo
ExecStart=/opt/jufe-algo/bin/jufe-algo serve
# 唯一 EnvironmentFile：deploy/scripts/render-env.sh 渲染的 0600 文件；
# 不要再叠加 tracker/deploy/.env（后加载会覆盖 HTTP_ADDR 等键）。
EnvironmentFile=-/opt/jufe-algo/conf/.env
KillSignal=SIGTERM
TimeoutStopSec=60
KillMode=mixed
Restart=on-failure
RestartSec=3
LimitNOFILE=65535
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

- `TimeoutStopSec=60` = HTTP Shutdown（≤10s）+ River.Stop（≤15s，失败再 StopAndCancel ≤15s）+ 余量；`Restart=on-failure` 覆盖非 0 退出 / 被信号杀死 / 启动超时，配 `StartLimit*` 防崩溃循环。
- 二进制由 `deploy/scripts/deploy-backend.sh` 用 `go build -ldflags "-X main.version=$(git describe --tags --always --dirty)"` 构建；`/healthz` 的 `version` 即该值（无 tag 用短 hash），不是 `dev`，读不到 git 版本时脚本拒绝构建。
- unit 由 `deploy/scripts/deploy-backend.sh` 用 `envsubst` + `install 0644` 安装；另装 `jufe-algo-healthcheck.{service,timer}`（每 10 分钟 `status.sh --cron`）与 `wust-db-backup.{service,timer}`（每日 `backup-db.sh`）。**不要手改** `/etc/systemd/system/`，改模板后重跑部署。
- 目录：`/opt/jufe-algo/{tracker,frontend,bin,conf,data/{uploads,exports},infra,backups/{database,release-<时间戳>}}`；账号 `jufe:jufe`；`conf/.env` 0600；`data`（含 uploads/exports）0700；**日志只进 journald，没有 `logs/` 目录**。
- 备份：每日 `pg_dump`（`backup-db.sh`，默认与生产同盘，OSS 钩子可选未配）；**`data/` 文件目录暂无自动备份**；恢复演练见后端仓根 `OPERATIONS.md` §2。

## 10. 已知代码坑

| # | 坑 | 症状 | 处置 |
| --- | --- | --- | --- |
| 1 | sqlc 的 schema 指向 migrations/ | **会绕过 ADR-019 跨域读门禁**（跨域读被放行并生成代码）；注意「解析失败」已被实测推翻（v1.30.0 能解析迁移目录/Down 段/StatementBegin） | 用 `db/schema/*.sql`（§7）；违规样例须覆盖此绕过路径，见 `.tmp/gen/EVIDENCE-gen.log` 样例 3 |
| 2 | sqlc 非 public schema | 表未识别/生成代码引用错 | 查询显式 schema 限定；以 iam/ojdata 两域样例验证 |
| 3 | strict-server 装配 | cmd/server 巨型适配或暴露 internal/http | 用 `module.go` 窄接口 + cmd/server 组合结构体嵌入（§4） |
| 21 | multipart/二进制上传 | openapi-codegen 生成绑定不支持或 400 | 冒烟验证；不支持则手写 handler 并写 ADR-005 修订 |
| 22 | 迁移文件内未建 schema / 未带 schema 限定 | 空库迁移失败/对象落到 public | 每个文件先 `CREATE SCHEMA IF NOT EXISTS`，表名带 schema（§7） |
| 23 | sqlc 默认 pgtype | DTO 到处 pgtype.UUID/time | 配 overrides（§3） |
| 24 | 生成前未 bundle | 外部 $ref 生成失败/残留引用 | 先 `redocly bundle`（§3） |
| 25 | userscript 只有 bundle、无源码 | 「源码入仓」无法验收 | 先源码考古；找不到则以 bundle 为 oracle 重写 |
| 4 | 生成器默认错误处理 | 404/405/500 返回非 problem+json | 包一层 ErrorEncoder；契约测试断言 Content-Type |
| 5 | OpenAPI 3.1 边缘语法 | oapi-codegen 生成失败/类型错 | 锁子集；失败回退 3.0.3 需新 ADR |
| 6 | scs PG Store | 会话不持久/清理不到 | 实现 scs.Store（Delete/Find/Commit）；token_hash 主键；`session.RunCleanup` 必须在 `serve` 启动时起协程（否则过期行只增不减），每 60s 一次 |
| 7 | pgx tx in context | 内层另开事务/AfterCommit 提前 | 单测：嵌套复用、最外层提交、回调去 tx、禁止异步逃逸 |
| 8 | River v0.45 | Stop 卡住/作业重复执行 | SoftStopTimeout=15s + StopAndCancel 兜底；worker 幂等；InsertTx 同事务 |
| 9 | River migrate | 启动时报 river 表不存在 | migrate 子命令最后执行 rivermigrate |
| 10 | CrossOriginProtection | Go 版本 API 不存在/行为不符 | 实测 Go 1.27 API；不可用则双提交 CSRF 自实现 |
| 11 | Argon2id 参数 | 登录慢/内存爆 | 定参数（建议 64MiB/t=3/p=2，实测 2C3.5G）；PHC 存储 |
| 12 | excelize/GBK | 名单解析乱码/公式 | GBK 转 UTF-8、BOM、sheet 选择、行号错误；≤5MB/≤2000 行 |
| 13 | 前端 Vite 8 + Node 22 | 本地 24 与 CI 22 行为差异 | CI/部署统一 22.12+；engines 与 lockfile 固定 |
| 14 | ESLint flat config 边界 | 规则不生效 | 用 no-restricted-imports + files glob 按 features/pages 分组；违约样例进 CI |
| 15 | userscript esbuild | 脚本无 IIFE/版本不更新 | esbuild bundle IIFE + banner @version；构建产物进 `/userscript/` |
| 16 | Nginx error_page | 错误体不是 problem+json | 静态 problem 文件 + `default_type application/problem+json` |
| 17 | ServeMux 方法模式 | 405/404 行为与 OpenAPI 不一致 | Go 1.22+ 方法+通配；契约测试覆盖 404/405 |
| 18 | 时区/周边界 | 统计偏一天 | 全部用 `platform/clock` + Asia/Shanghai；golden 固定时间 |
| 19 | Windows 开发 | 路径/CRLF/测试容器 | 统一 Git Bash + Docker；lockfile 不换行；testcontainers 验证 |
| 20 | 生成物 diff | 本地生成器版本与 CI 不同 | 版本锁 + `make tools` 校验；CI 只用锁版本 |
| 27 | scs `Cookie.Persist` 默认 true | 生成的 Cookie 带 **Max-Age**（持久 Cookie），违反默认的会话 Cookie 口径 | 初始化 scs Manager 时显式 `Cookie.Persist = false`（`platform/session/manager.go`）；要持久 Cookie 只对**那一个会话**写 `RememberMe(true)`（ADR-030），不要改 manager 级开关；测试断言普通会话 `MaxAge==0` 且 `Expires` 为零值、记住我 `Max-Age≈7d` |
| 30 | 契约删 operation | strict-server 的 mux 由契约生成，删掉 operation 后路径自然变 404，但**残留的 handler 方法不会编译失败**（多出的方法只是没人调用），容易以为还对外开放 | 删 operation 时同步删 handler / 投影 / 游标 helper；用真实生成的 mux 枚举断言「已删路径全部 404、相邻路径仍 MATCHED」；只想在产品层停用而不动契约时，改标 `deprecated: true` 并保留原 2xx/4xx 响应 |
| 29 | goose 的 `DO $$ ... END $$;` 块 | 不包 `-- +goose StatementBegin/StatementEnd` 时 goose 按分号错误切分 SQL | 复杂 DDL 块显式包 StatementBegin/StatementEnd（老仓踩过） |
| 28 | oapi-codegen strict handler 默认错误体 | 400/401（及 500）返回 **`text/plain`**，不是 problem+json | 注入 `ResponseErrorHandlerFunc`=`httpapi.ErrorEncoder(logger)`、`RequestErrorHandlerFunc`=`httpapi.RequestErrorEncoder()`（`NewStrictHandlerWithOptions` 的 options）；契约测试断言 Content-Type |
| 26 | oasdiff 用法与可扩展枚举 | ① `--base/--revision` 在 v1.39.0 不存在（只有位置参数）② 不加 `-o ERR` 时 error 级变更也可能 exit 0（假门禁）③ 新增枚举值被判 error；`x-extensible-enum` 仅在**无 enum** 时抑制，并存仍误报（实测 5 error / exit 1） | 用 `oasdiff breaking -o ERR <base-bundle> <revision-bundle>`；保留 enum 保 codegen 类型，diff 前 `scripts/strip-extensible-enums.py` 剥可扩展 schema 的 enum（**仅为降假阳性，不是绕过门禁**），删码/错码由 `scripts/check-error-codes.sh` 兜底 |

### 10.2 实现期风险登记

| # | 风险 | 触发点 | 先手 |
| --- | --- | --- | --- |
| 1 | 20 万 submissions 写入/统计慢 | ingest 批量写入或更新、排行榜聚合 | 批量写入或更新（每批 500~1000）+ 必要索引；压测；避免逐条 INSERT |
| 2 | 导出 ZIP/10 万行内存爆 | EXP worker | 流式写 + 临时文件 + 原子 rename；限额；字节 golden |
| 3 | 文件上传安全 | CUL 图片 | MIME 嗅探、大小、随机名、防穿越、0600；不信任 Content-Type |
| 4 | 插件页 payload/重放 | OJI sync pages | 页 ≤20/100、digest、restart ≤3、幂等 receipt；限流 |
| 5 | 会话固定/CSRF | IAM 登录/改密 | 登录后轮换 session id；改密 session_version+1；CSRF token 绑会话 |
| 6 | 生成代码随 spec 漂移 | 每次契约改动 | operationId 稳定；生成物 diff 进 CI；禁止手改 gen |
| 7 | 幂等 key 泄漏/重放 | 导出/写接口 | 中间件按 user+method+path 作用域；24h；响应体 ≤64KB |
| 8 | 时区/周边界 | 统计/任务/榜单 | 统一 clock + Asia/Shanghai；golden 固定 2026-12-07T12:00Z |
| 9 | 角色/状态变更后旧权限残留 | IAM 改角色/禁用 | session_version+1；每次请求校验；权限矩阵 |
| 10 | 删号事务过长 | IAM Purger | 只做 DB；文件异步；分批删 submissions；集成测试 |
| 11 | River 作业重复执行 | OJI/EXP | 业务唯一键 + 状态条件更新 + 幂等；集成测试 |
| 12 | Nginx 缓冲下载大文件 | EXP 下载 | `proxy_buffering off` 或分块；Range/ETag |
| 13 | Excel 解析内存/公式 | ORG 名单 | 流式读取、限制 5MB/2000 行、忽略公式值取缓存值 |
| 14 | 前端生成类型与页面模型漂移 | 前端 | 只在 feature api 层转换；ESLint 禁页面 import gen types |
| 15 | 测试库 schema 隔离/并发 | L3 测试 | 每包独立 database；migrate once；TRUNCATE 本域；串行到域级 |
