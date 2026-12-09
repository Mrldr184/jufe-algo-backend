# JUFE Algo Backend

[![Backend CI](https://github.com/Mrldr184/jufe-algo-backend/actions/workflows/ci.yml/badge.svg)](https://github.com/Mrldr184/jufe-algo-backend/actions/workflows/ci.yml)
[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

> **校队算法训练数据平台（JUFE Algo / 枫零社）后端**：单二进制 `jufe-algo`，提供认证 / 组织 / 团队 / OJ 数据与统计 / 任务 / 文化 / 内容 / 导出 / 后台能力。服务端抓取 CodeForces、AtCoder、NowCoder、力扣中国站（`leetcode.cn`）；洛谷 / QOJ 只通过浏览器插件在学生本人登录态下同步。
>
> 前端仓库：[jufe-algo-frontend](https://github.com/Mrldr184/jufe-algo-frontend) ｜ 版本记录：[CHANGELOG.md](./CHANGELOG.md)

## 当前状态

greenfield 全量重构已完成（预发布、空库重建、无旧数据兼容、无回滚旧版承诺）。旧 v1（Kratos / GORM / Redis / asynq）已在 W0-07 清场，只保留在 git tag `legacy-before-greenfield`。设计与进度见 [docs/架构重构/README.md](./docs/架构重构/README.md)，**进度唯一权威是 [06](./docs/架构重构/06-全量重构清单.md)**。

## 技术栈

- **Go 1.26** 标准库 `net/http` + `ServeMux`；`oapi-codegen` 生成 **strict-server**
- **PostgreSQL 16** 单库 `algo`：`pgx/v5` + `sqlc`（分域 schema）+ `goose` 迁移
- **River**（PostgreSQL 作业队列 / 周期调度），业务写与 `InsertTx` 同事务
- `alexedwards/scs/v2` + 自研 PG 会话存储；Argon2id；UUIDv7
- `log/slog` JSON + Prometheus `/metrics`（仅本机）
- **没有 Redis / asynq / Kratos / GORM / gRPC**；部署组件只有 Nginx + Go + PostgreSQL

## 目录

```text
cmd/server/                  # 唯一组合根：serve / migrate / seed 子命令
cmd/seed/                    # 可选：独立 ADMIN 种子二进制
api/openapi/                 # OpenAPI 3.1 契约（root / public / private + components）
api/gen/go/                  # oapi-codegen 生成物（禁止手改）
internal/platform/           # 共享内核（config/db/tx/session/authz/httpapi/httpkit/problem/ids/...）
internal/<domain>/           # 10 个模块：iam org team oji ojdata task culture content export adm
migrations/                  # goose 单目录、全局递增编号（schema 真相源）
db/schema/                   # 迁移后的 schema 快照（sqlc 输入；禁止手改）
test/                        # 独立测试层（contract/golden/integration/arch/e2e/...）
scripts/                     # 生成链与门禁（gen/verify-gen/check-arch/ci-local/...）
deploy/                      # Nginx/systemd 模板、发布/备份脚本、ENV.md
docs/                        # 设计文档受控副本（00~08 + ADR + 附录）
```

分层规则见 [AGENTS.md](./AGENTS.md) §二；域职责见 [03](./docs/架构重构/03-业务域拆分与目标架构.md)。

## 快速开始

### 依赖

- **Go 1.26.x**（`go.mod` = 1.26.0；CI 用 1.26.11）
- **PostgreSQL 16**（本机安装或 Docker）
- 生成链需要 `sqlc` v1.30.0、`oapi-codegen` v2.9.0、Node 22 + npm（Redocly / openapi-typescript）；版本见 [工具链版本](./docs/架构重构/工具链版本.md)
- 部署脚本 / CI 本地门禁需要 `bash`；Windows 用 Git Bash 或 WSL

### 1. 起一个本地 PostgreSQL

```bash
docker run --rm --name jufe-pg \
  -e POSTGRES_PASSWORD=postgres -p 55432:5432 -d postgres:16-alpine
docker exec jufe-pg psql -U postgres -c 'CREATE DATABASE algo;'
```

没有 Docker 时，用任意 PostgreSQL 16 实例并把下面的 `DATABASE_URL` 指过去即可。

### 2. 环境变量

最小集（其余都有默认值，完整清单见 [deploy/ENV.md](./deploy/ENV.md)）：

```bash
export DATABASE_URL='postgres://postgres:postgres@127.0.0.1:55432/algo?sslmode=disable'
export APP_ENV=dev
export DATA_DIR=./data                     # dev 可省略，默认 ./data
export BOOTSTRAP_ADMIN_PASSWORD='change-me' # 仅 seed 读取
```

注意：**没有 `SESSION_SECRET`**；生产 `APP_ENV=prod` 时 `DATA_DIR` 必须是绝对路径。`deploy/.env.example` 已是 greenfield 口径（无 Redis / 旧目录），键名仍以 [deploy/ENV.md](./deploy/ENV.md) 为准。

### 3. 迁移、种子、启动

在仓库根执行（`migrations/` 默认相对当前目录；也可用 `-migrations <dir>` 或 `MIGRATIONS_DIR`）：

```bash
make build
./bin/jufe-algo migrate     # goose + River；幂等；serve 启动不迁移
./bin/jufe-algo seed        # 幂等创建初始 ADMIN；密码不落库明文、不打印
./bin/jufe-algo serve       # 默认监听 127.0.0.1:8000
curl -fsS http://127.0.0.1:8000/healthz
```

未登录访问受保护接口应得到 `401` + `application/problem+json`：

```bash
curl -s -i http://127.0.0.1:8000/api/auth/session
```

### 4. 测试

```bash
make test                    # go test ./...（PR 档，无 DB）
go test -race ./...          # 与 CI 一致
make vet
bash scripts/ci-local.sh     # 等价 CI PR 档（需要 bash / sqlc / oapi-codegen / shellcheck）
```

集成测试（L3，真实 PostgreSQL，必须串行）：

```bash
JUFE_TEST_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable' \
  go test -p 1 -tags=integration ./...
```

L3 每个测试包自建 `algo_test_*` 数据库并 DROP；未设置 DSN 时自动 skip（skip ≠ 通过）。golden 与性能基准见 [test/golden/README.md](./test/golden/README.md)。

## API 契约与生成

- 契约真相源：[`api/openapi/root.yaml`](./api/openapi/root.yaml)（引用 `public.yaml` / `private.yaml` 与 `components/`）。
- 生成链：`redocly bundle` → `sqlc generate` → `oapi-codegen`（public/private，strict-server）→ `openapi-typescript`（前端仓存在时）。
- 日常：`make gen` 重生成；`make verify` 校验生成物确定性与已提交性。**不要手改 `api/gen/go/**`、`db/schema/**`、各域 `internal/repo/db/**`**。
- CI 会跑 Redocly lint、oasdiff breaking、生成物 diff、错误码词表；本地命令见 [AGENTS.md](./AGENTS.md) §三。

## 配置与部署

- 进程只读环境变量（systemd `EnvironmentFile`），不读 YAML；完整变量见 [deploy/ENV.md](./deploy/ENV.md) 与 [附录 H §6](./docs/架构重构/附录/H-W0执行手册.md)。
- 关键项：`DATABASE_URL`（必填）、`APP_ENV`、`DATA_DIR`（prod 必填绝对路径）、`HTTP_ADDR`、`METRICS_ADDR`（仅 loopback）、`BOOTSTRAP_ADMIN_*`（仅 seed）、`UPLOAD_DIR` / `EXPORT_DIR`。
- greenfield 部署：`/opt/jufe-algo/{tracker,frontend,bin,conf,data,infra,backups}` + systemd（日志进 journald，无 `logs/`）；发布 = **构建 → `jufe-algo migrate` → 重启 `serve` → `/healthz` 200**；迁移失败中止发布；每日备份 + 恢复演练。
- **不承诺回滚旧版本**（ADR-016）；发布失败就修。禁止在服务器上手改 Nginx / systemd / 部署脚本；`deploy/.env` 不进 git、不能丢。
- 部署文档（greenfield）：[DEPLOYMENT.md](./DEPLOYMENT.md)（一页部署）、[OPERATIONS.md](./OPERATIONS.md)（日常运维）、[deploy/QUICKSTART.md](./deploy/QUICKSTART.md)（装机 / 排障）；环境变量以 [deploy/ENV.md](./deploy/ENV.md) 为准，部署契约见 [00 §8](./docs/架构重构/00-契约与架构重构总纲.md) 与 [附录 H §9](./docs/架构重构/附录/H-W0执行手册.md)。

## 文档

| 文档 | 内容 |
| --- | --- |
| [AGENTS.md](./AGENTS.md) | 开发者 / AI 必读：分层、命令、配置、测试、坑、红线 |
| [docs/README.md](./docs/README.md) | 文档唯一导航 |
| [00 总纲](./docs/架构重构/00-契约与架构重构总纲.md) / [03 架构](./docs/架构重构/03-业务域拆分与目标架构.md) | 技术栈与域边界 |
| [06 清单](./docs/架构重构/06-全量重构清单.md) | 唯一权威进度表 |
| [07 数据库](./docs/架构重构/07-数据库设计-v2.md) / [08 业务规则](./docs/架构重构/08-业务规则与流程规格.md) | 12 schema / 45 表；权限 / 指标 / 流程 / API |
| [DEPLOYMENT.md](./DEPLOYMENT.md) | 一页部署：拓扑 / 目录 / 环境变量 / 发布与回滚 / v1 切换 / 备份恢复 |
| [OPERATIONS.md](./OPERATIONS.md) | 日常运维：备份与恢复演练 / 巡检 / 日志 / 指标 / 证书 / 故障处理 |
| [CHANGELOG.md](./CHANGELOG.md) | 版本变更历史 |

## 开源协议与上游

本项目采用 **MIT License**（详见 [LICENSE](./LICENSE)，完整保留上游版权行 `Copyright (c) 2020 go-kratos`）。

- 后端改自 [WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT）。
- 主要依赖：Go 标准库、`pgx/v5`、`sqlc`、`goose`、`River`、`scs`、`argon2id`、`uuid`、`excelize`、`prometheus/client_golang` 等；精确版本见 [go.mod](./go.mod) 与 [工具链版本](./docs/架构重构/工具链版本.md)，各依赖 SPDX 协议以模块自带 `LICENSE` 为准。
- AtCoder 数据接入参考社区项目 [kenkoooo/AtCoderProblems](https://github.com/kenkoooo/AtCoderProblems)（MIT）。
