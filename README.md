# JUXFE Algo Backend

[![Backend CI](https://github.com/Mrldr184/juxfe-algo-backend/actions/workflows/ci.yml/badge.svg)](https://github.com/Mrldr184/juxfe-algo-backend/actions/workflows/ci.yml)
[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

> **校队算法训练数据平台（JUXFE Algo / 枫零社）后端服务**：定时聚合 CodeForces / AtCoder / NowCoder / LuoGu / QOJ 的公开提交与比赛数据，
> 提供统计排行、热力图、团队协作、站内私信与运维审计能力。
>
> 前端仓库：[juxfe-algo-frontend](https://github.com/Mrldr184/juxfe-algo-frontend) ｜ 版本变更：[CHANGELOG.md](./CHANGELOG.md)

## 核心特性

- **单进程模块化单体**：唯一二进制 `juxfe-algo` 同时承载 `user` / `core_data` /（可选）`agent` 模块，模块间用显式契约通信，不再有内部 RPC 与网关。
- **单库 PostgreSQL + 版本化迁移**：业务数据统一落单库 `algo`，由 `pressly/goose/v3` 在启动时执行内嵌 SQL 迁移（带咨询锁，多实例安全）。
- **服务端会话**：登录态为 HttpOnly Cookie `juxfe_sid`（`alexedwards/scs` + Redis），30 天绝对有效期 / 7 天滑动有效期，登录换 token 防会话固定，支持秒级吊销。
- **5 平台 OJ 异步抓取**：`hibiken/asynq`（Redis 队列）承载抓取任务，指数退避重试 + 死信归档；统一 30s 超时、verdict 归一化、提交去重与幂等写入。
- **精确去重过题物化表**：`user_solved_problems` 与提交事实表同事务维护，排行榜/明细页按用户 + 平台 + 题去重，AC 口径可追溯。
- **统计与可视化数据**：周期统计（单条 FILTER SQL）、热力图（Asia/Shanghai 自然日）、批量排行榜、成就与训练周报快照。
- **团队 / 私信 / 公告 / 运维审计**：团队生命周期与权限、站内私信与群发、公告富文本清洗、操作日志与抓取审计。
- **可回滚的一键发布**：`deploy-release.sh` 自动备份并用真实 401 探针检查，失败自动回滚；数据库备份按单库压缩归档。

## 架构概览

```mermaid
flowchart LR
    U["浏览器 / 移动端"] -->|HTTPS 443| N["Nginx<br/>静态站点 + /api/* 反代 + 限流"]
    N -->|"/api/* → /v1/*"| A["juxfe-algo 单体进程<br/>127.0.0.1:8000<br/>user · core_data · agent（可选）"]
    A -->|GORM| P[("PostgreSQL 16<br/>单库 algo")]
    A -->|"缓存 / Session / 队列"| R[("Redis 7<br/>noeviction")]
    A -->|"异步抓取（asynq）"| OJ["CodeForces · AtCoder · NowCoder · LuoGu · QOJ"]
```

生产终态：**Nginx + 1 个 Go 单体进程 + 2 个容器（PostgreSQL、Redis）**；除 Nginx 的 443/80 外，其余组件只监听 `127.0.0.1`。

| 目录 | 职责 |
| --- | --- |
| `cmd/server/` | 唯一入口：装配 DB/Redis、执行迁移、构造模块、注册 HTTP 中间件与后台 Worker |
| `app/user/` | 注册登录（会话）、资料、角色权限、团队、私信 |
| `app/core_data/` | OJ 绑定与抓取、提交/比赛数据、统计与缓存、公告、功能快照 |
| `app/agent/` | 可选 AI 训练总结（`ENABLE_AGENT=1` 时挂载） |
| `app/common/` | 配置、数据库/Redis、迁移、asynq 事件、鉴权与会话、跨模块契约 |
| `api/` | Protobuf 定义的 HTTP 契约（`openapi.yaml` 覆盖全部注册路由：proto 生成 + 手写扩展） |
| `migrations/` | goose/v3 版本化 SQL 迁移（内嵌进二进制） |
| `deploy/` | 部署脚本、配置模板、systemd 单元、容器编排 |

## 环境要求

- Go **1.26+**（CI 使用 1.26.11）
- Docker 与 Docker Compose（本地 PostgreSQL 16 / Redis 7；生产同一套编排）
- Ubuntu 22.04+（生产部署）
- Node.js 22+（仅构建前端时需要，前端仓库自带脚本）
- `envsubst`（`gettext-base`）、`psql`/`pg_dump`、`nginx`、`sudo`、`systemctl`（生产发布脚本依赖）

## 快速开始

### 本地开发（PostgreSQL + Redis + 单进程）

```bash
# 1) 启动本地 PostgreSQL 16 + Redis 7（均只监听 127.0.0.1）
cd deploy
cp .env.example .env
# 按需修改 POSTGRES_PASSWORD / REDIS_PASSWORD / REGISTER_INVITE_CODE 等字段
set -a && source .env && set +a
docker compose --env-file .env -f docker-compose.infra.yml up -d

# 创建单库 algo（容器初始化只建 postgres 维护库；生产由 deploy-backend.sh 自动创建）
docker exec -i wust-algo-postgres psql -U "$POSTGRES_USER" -d postgres -c 'CREATE DATABASE algo;'

# 2) 写一份本地运行配置（字段与 deploy/config/server.config.yaml.tpl 一致）
mkdir -p ../.local/conf/server
cat > ../.local/conf/server/config.yaml <<'YAML'
server:
  http:
    addr: 127.0.0.1:8000
    timeout: 10s
  jwt_secret: replace-with-at-least-32-random-characters
data:
  database:
    driver: postgres
    source: host=127.0.0.1 user=cwxu password=replace-with-strong-password dbname=algo port=5432 sslmode=disable TimeZone=Asia/Shanghai
  redis:
    addr: 127.0.0.1:6379
    password: replace-with-strong-password
    read_timeout: 1s
    write_timeout: 1s
agent:
  model: ""
  secret: ""
smtp:
  host: ""
  port: 0
  username: ""
  password: ""
  from: ""
YAML

# 3) 启动单进程（首次启动自动执行 goose 迁移；本地 HTTP 联调要关闭 Secure Cookie）
cd ..
SESSION_COOKIE_SECURE=false go run ./cmd/server -conf .local/conf/server
```

验证：未登录访问受保护接口应返回 `401`。

```bash
curl -i http://127.0.0.1:8000/v1/user/auth/me
```

前端联调：在前端仓库执行 `npm run dev`，Vite 会把 `/api/*` 代理到 `http://127.0.0.1:8000`。

### 常用命令

| 命令 | 说明 |
| --- | --- |
| `make build` | 编译单二进制到 `bin/juxfe-algo` |
| `make test` / `go test ./...` | 全量单测（集成测试默认跳过） |
| `make vet` / `go vet ./...` | 静态检查 |
| `make ci` | 本地执行 test + vet + build |

### 生产部署与日常发布

```bash
# 首次部署：只改 deploy/.env，其余步骤由仓库脚本完成
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env                    # 必填：POSTGRES_PASSWORD / REDIS_PASSWORD / JWT_SECRET / REGISTER_INVITE_CODE
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh

# 日常发布（后端 + 前端）：自动备份，失败自动回滚
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

完整步骤（创建用户、安装 Go/Node、前端与 HTTPS、备份恢复、巡检命令）见 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)。

## 核心环境变量

配置文件 `deploy/.env` 由 `deploy/.env.example` 复制而来，**严禁提交到 Git**。

| 变量 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `APP_ROOT` | 是 | `/opt/wust-algo` | 生产部署根目录 |
| `APP_USER` | 是 | `acm_tracker` | systemd 运行用户 |
| `POSTGRES_HOST` / `POSTGRES_PORT` | 是 | `127.0.0.1` / `5432` | 数据库连接 |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` | 是 | - | 数据库账号与强密码 |
| `POSTGRES_DB` | 是 | `algo` | 单库名，旧 .env 缺失时脚本回退为 `algo` |
| `REDIS_HOST` / `REDIS_PORT` / `REDIS_PASSWORD` | 是 | `127.0.0.1` / `6379` / - | 缓存、会话与队列共用 |
| `SERVER_HTTP_ADDR` | 是 | `127.0.0.1:8000` | 单体监听地址，渲染时强制收口 `127.0.0.1` |
| `JWT_SECRET` | 是 | - | ≥32 字符随机串（preflight 强制校验；当前鉴权走 Cookie 会话，该值作为配置保留位） |
| `SESSION_COOKIE_SECURE` | 建议 | `true` | 生产 HTTPS 必须 `true`；本地 HTTP 联调显式 `false` |
| `REGISTER_INVITE_CODE` | 是 | - | 注册邀请码，不再有硬编码默认值 |
| `ENABLE_AGENT` | 否 | `0` | `1` 时挂载 AI 总结模块 |
| `AI_BASE_URL` / `AI_MODEL` / `AI_API_KEY` | 否 | - | OpenAI-compatible 模型配置（`ENABLE_AGENT=1` 时必需） |
| `SMTP_*` | 否 | - | 邮件通知；缺失只影响邮件，不影响站内功能 |
| `DB_BACKUP_DIR` / `DB_BACKUP_KEEP_RECENT` / `DB_BACKUP_RETENTION_DAYS` | 否 | 见 `.env.example` | 备份目录与保留策略（最近 5 份 / 7 天） |
| `OSS_BUCKET` / `OSS_PREFIX` / `OSS_ENDPOINT` | 否 | - | 可选：数据库备份上传同地域对象存储 |

> 安全提示：`deploy/.env` 含数据库/Redis 密码与注册邀请码，只保存在服务器；仓库内只保留 `.env.example`。

## 目录结构

```text
.
├── cmd/server/        # 唯一入口（模块化单体装配）
├── api/               # Protobuf 定义的 HTTP 契约
├── app/
│   ├── common/        # 配置、DB/Redis、迁移、事件、鉴权、跨模块契约
│   ├── user/          # 认证/会话、资料、角色、团队、私信
│   ├── core_data/     # OJ 抓取、提交、统计、比赛、公告
│   └── agent/         # 可选 AI 总结
├── migrations/        # goose/v3 版本化 SQL
└── deploy/            # 部署脚本、配置模板、systemd、容器编排
```

## 相关文档

- API 契约：[openapi.yaml](./openapi.yaml)（覆盖全部注册路由，Cookie Session 鉴权 `juxfe_sid`）
- 完整部署与运维指南：[deploy/QUICKSTART.md](./deploy/QUICKSTART.md)
- 协作者与 AI 开发规范：[AGENTS.md](./AGENTS.md)
- 变更日志：[CHANGELOG.md](./CHANGELOG.md)

## 开源协议与致谢

本项目以 **MIT License** 开源（见 [LICENSE](./LICENSE)，原始版权行 `Copyright (c) 2020 go-kratos` 完整保留）。

### 上游溯源

- 后端基于 [WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker) 二次开发，上游源自 **CWXU-Algo** 开源项目。
- 前端基于 [WUSTACM/WUST-Algo-Frontend](https://github.com/WUSTACM/WUST-Algo-Frontend) 二次开发。

### 第三方依赖与许可证（SPDX，与 `go.mod` 同步）

| 项目 / 组件 | 用途 | 许可证（SPDX） |
| --- | --- | --- |
| [WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（源自 CWXU-Algo） | 上游基础工程与业务原型 | MIT（见 `LICENSE`） |
| [go-kratos/kratos](https://github.com/go-kratos/kratos) | Go Web / 服务框架（HTTP 传输与中间件） | `MIT` |
| [pressly/goose](https://github.com/pressly/goose)（v3） | PostgreSQL 版本化 SQL 迁移与咨询锁 | `MIT` |
| [alexedwards/scs](https://github.com/alexedwards/scs)（v2 + `goredisstore`） | 服务端 HttpOnly Cookie Session（Redis 存储） | `MIT` |
| [hibiken/asynq](https://github.com/hibiken/asynq) | 基于 Redis 的异步任务队列、重试与死信归档 | `MIT` |
| [go-gorm/gorm](https://github.com/go-gorm/gorm) | PostgreSQL 数据访问层 | `MIT` |
| [redis/go-redis](https://github.com/redis/go-redis)（v9） | Redis 客户端（缓存 / Session / 队列底层） | `BSD-2-Clause` |
| [microcosm-cc/bluemonday](https://github.com/microcosm-cc/bluemonday) | 公告富文本 HTML 白名单清洗（服务端 XSS 防护） | `BSD-3-Clause` |
| [PuerkitoBio/goquery](https://github.com/PuerkitoBio/goquery) | OJ 网页 DOM 解析 | `BSD-3-Clause` |
| [robfig/cron](https://github.com/robfig/cron) | 定时抓取调度 | `MIT` |
| [gorm.io/driver/postgres](https://github.com/go-gorm/postgres) | GORM 的 PostgreSQL 驱动 | `MIT` |
| [golang.org/x/sync](https://github.com/golang/sync) | 并发编排与 singleflight | `BSD-3-Clause` |
| [golang.org/x/crypto](https://github.com/golang/crypto) | 密码哈希与加密工具 | `BSD-3-Clause` |
| [golang.org/x/time](https://github.com/golang/time) | 抓取限流（rate limiter） | `BSD-3-Clause` |
| [go.uber.org/automaxprocs](https://github.com/uber-go/automaxprocs) | 容器 CPU 配额自适应 GOMAXPROCS | `MIT` |
| [go-kratos/blades](https://github.com/go-kratos/blades)（含 openai 适配） | 可选 AI 训练总结编排 | `MIT` |
| [volcengine/volcengine-go-sdk](https://github.com/volcengine/volcengine-go-sdk) | 可选 AI 模型服务 SDK | `Apache-2.0` |
| [go-gomail/gomail](https://github.com/go-gomail/gomail)（v2） | 邮件通知（SMTP） | `MIT` |
| [protobuf](https://github.com/protocolbuffers/protobuf-go) / [grpc-go](https://github.com/grpc/grpc-go) / [genproto](https://github.com/googleapis/go-genproto) | API 契约类型与框架传输依赖 | `BSD-3-Clause` |
| Go 标准库（含 `net/http` Cookie 与 HTTP 基础设施） | 运行时与 HTTP 基础设施 | `BSD-3-Clause` |

### 致谢

- 感谢 WUSTACM 与 CWXU-Algo 开源社区提供的原始工程。
- AtCoder 提交数据借用社区开源接口 [kenkoooo/AtCoderProblems](https://github.com/kenkoooo/AtCoderProblems)（`MIT`），特此致谢。

> 项目隶属关系与学校全称以负责人确认为准，此处使用通用表述「校队算法训练数据平台」。
