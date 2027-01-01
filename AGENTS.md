# JUFE Algo Backend — AGENTS.md

本仓唯一权威说明。架构看 [代码怎么组织](./docs/代码怎么组织.md) / [数据长什么样](./docs/数据长什么样.md)，接口看 [接口怎么走](./docs/接口怎么走.md)，部署看 [部署与运维](./docs/部署与运维.md)/[DEPLOYMENT.md](./DEPLOYMENT.md)。

## 技术栈与目录

Go 1.27.5 + net/http + oapi-codegen strict-server；PostgreSQL 16；pgx/sqlc/goose；River 作业；scs + PG 会话；Argon2id + UUIDv7。**没有 Redis、asynq、Kratos、GORM、gRPC/protobuf**。

```text
cmd/server/        唯一组合根：serve / migrate / seed / river / health / 装配
api/openapi/       契约真相源（root/public/private + components）
api/gen/go/        oapi-codegen 生成物，禁止手改
internal/platform/ 共享内核（audit/authz/clock/config/db/httpapi/ids/log/session/storage/tx）
internal/<domain>/ 10 个域：iam org team oji ojdata task culture content export adm
migrations/        goose 全局递增；db/schema/ 是 sqlc 的 schema 快照
test/ scripts/ deploy/
```

1. 域内 domain（纯规则）→ repo（sqlc）→ http（薄 handler）→ worker；跨域只 import 对方的 app。
2. sqlc schema 只指 db/schema/*.sql；不能指 migrations/（会绕过跨域读门禁）。
3. cmd/server 是唯一组合根；禁止 init()/包级可变单例/全局注册表。
4. 事务用 platform/db.WithTx（可重入）；AfterCommit 只最外层；River 不继承带 tx 的 ctx；业务写与 InsertTx 同事务，作业投递不放 AfterCommit。
5. 时间/ID 用 platform/clock、platform/ids；默认无跨请求缓存，加缓存先提 ADR。单文件 ≤400 行、handler ≤80 行、函数 ≤60 行、圈复杂度 ≤10。

## 命令与配置

```bash
make build && make test && make vet
go test -race ./...
make gen && make verify
go run ./cmd/server migrate|seed|serve
bash scripts/ci-local.sh [--with-integration]
```

L3 集成测试要真 PG，`-p 1` 串行；未设 `JUFE_TEST_POSTGRES_DSN` 时 skip，**skip 不等于通过**。Windows 无 bash 时以 CI 为准。

配置真相源是 internal/platform/config/config.go + deploy/ENV.md；只读环境变量，必填 DATABASE_URL；HTTP_ADDR 默认 127.0.0.1:8000，METRICS_ADDR 仅 loopback。无 SESSION_SECRET（Cookie 只含随机 token）；日志禁止密码、Token、Cookie、请求体。

## 迁移与发布

- migrations/ 全局递增；先 CREATE SCHEMA IF NOT EXISTS；不写 Down。migrate 幂等：goose → River → 校验 12 schema；serve 不迁移。
- 发布：构建 → 装二进制 → 渲染 conf/.env → migrate → 重启 → /healthz。生产有数据后禁止空库重建；破坏性变更要备份+窗口+预演；不承诺回滚旧版本。
- 目录 /opt/jufe-algo/{tracker,frontend,bin,conf,data,infra,backups}；日志进 journald。
- 禁止手改服务器 Nginx/systemd/脚本；deploy/.env 不进 git、不能丢。

## 测试

**独立测试**：实现者不写最终测试、不自签通过；按契约、业务篇与数据设计由独立子代理验证。

- L1 domain 纯规则；L2 app 权限/事务/副作用；L3 repo 真 PG16；L4 contract 真实响应/problem/分页；L5 e2e（PG+真二进制）；生成物查 api/gen/go。
- 只测契约与行为（状态码、错误码、权限、状态机、口径、幂等、回滚、并发结果）；不断言私有函数、SQL 文本、日志文案、字段顺序、repo 调用次数。重构红先查测试绑定；需求变更先改断言。
- golden 期望不得由实现者 -update 自签，至少一次变异自检。L3 必须真 PG，禁 sqlmock。批量改注释/文案后跑 `go vet -tags=integration ./...`（普通 go vet 默认不含集成测试）。

## 已知坑

- strict-server 错误体默认 text/plain → 注入 httpapi.ErrorEncoder/RequestErrorEncoder；契约断言 Content-Type。
- scs Cookie.Persist 默认 true → 显式 false，测试断言 MaxAge==0。
- goose 的 DO $$…$$; → 包 -- +goose StatementBegin/StatementEnd。
- 裸 git diff 看不到未跟踪文件 → 用 scripts/verify-gen.sh；oasdiff v1.39 用 `oasdiff breaking -o ERR <base> <revision>`（可扩展枚举先 strip）。
- River migrate 与运行时 client 都设 Schema: river；pgx 内层 WithTx 复用外层，异步用 WithoutTx。
- CrossOriginProtection 不校验 token → 自行实现 X-CSRF-Token 双提交；直接喂片段给生成器前先 make gen 的 redocly bundle。

## 协作

- GitHub Flow：main 只接受短命 dev/* 的 PR；squash 合并并删除分支；不直接推 main/upstream，不使用已停用旧线。发布从 main 打 tag。
- CI 不许绕过：go test -race、vet、生成物 diff、Redocly、oasdiff、错误码、arch/hygiene、shellcheck、docs。一个 PR 一个主题；git add 用显式路径。
- 不改生成物（与契约同 PR）；不提交密钥（deploy/.env、Token、Cookie、私钥不进 git）。改 docs 后跑链接检查。
- 改权限必须同一 PR 改三处：internal/platform/authz/policy.go、docs/权限与可见性.md、对应 HTTP 用例。
- 提交：type(scope): 摘要 ≤50 字、动词开头、无句号；正文 3~5 行说为什么/影响。不写阶段编号/过程/AI 自述。
- 文档只写当前状态，计划和踩坑去 worknotes；本仓自足不引用兄弟仓。注释只解释为什么，不复述 UI；界面文案不写实现细节/自证。

## 文档入口

[docs/README.md](./docs/README.md) 是阅读入口；[deploy/ENV.md](./deploy/ENV.md) 环境变量；[DEPLOYMENT.md](./DEPLOYMENT.md) / [OPERATIONS.md](./OPERATIONS.md) 部署与运维。
