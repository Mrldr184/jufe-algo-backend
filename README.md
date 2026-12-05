# JUFE Algo Backend

[![Backend CI](https://github.com/Mrldr184/jufe-algo-backend/actions/workflows/ci.yml/badge.svg)](https://github.com/Mrldr184/jufe-algo-backend/actions/workflows/ci.yml)
[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

> **校队算法训练数据平台（JUFE Algo / 枫零社）后端**：定时去 CodeForces、AtCoder、NowCoder 和力扣中国站（`leetcode.cn`）抓公开提交与比赛记录；洛谷/QOJ 走浏览器同步插件（阶段 2 上线，阶段 1 先完成账号底座），给网页提供刷题统计、排行榜、热力图、团队、私信和后台管理接口。
>
> 前端仓库：[jufe-algo-frontend](https://github.com/Mrldr184/jufe-algo-frontend) ｜ 版本记录：[CHANGELOG.md](./CHANGELOG.md)

## 这个后端能做什么

- **一个程序跑全站**：打包出来只有 1 个二进制 `jufe-algo`，内部按目录拆成 `user`（账号/团队/私信）、`core_data`（爬虫/统计/比赛/公告）和可选的 `agent`（AI 总结），跨模块通过接口直调，省内存也好维护。
- **一个数据库 + 发布时一次性迁移**：所有数据都存在 PostgreSQL 单库 `algo` 里，由 `pressly/goose/v3` 管理版本化 SQL。迁移只在发布窗口执行一次（`./jufe-algo -migrate`，deploy 脚本自动调用），服务启动只校验 schema 版本，缺失/落后直接拒绝启动，不会在启动时改表。
- **更稳的登录方式**：用 HttpOnly Cookie（`jufe_sid`）+ Redis 会话（`alexedwards/scs`），最长 30 天、连续 7 天不活跃自动失效；前端摸不到凭证，改密码或降级后旧登录态立刻失效。
- **6 大 OJ 统一接入**：CodeForces / AtCoder / NowCoder / 力扣中国站由服务端队列（Redis + `hibiken/asynq`）定时抓取，网络抖动自动退避重试、彻底失败进归档记录；洛谷/QOJ 阶段 1 完成账号底座（用户名解析 UID、34 种语言映射、无服务端凭据时跳过定时重爬），浏览器插件在阶段 2 接入。所有平台统一 30 秒超时，判题状态归一化为 `AC`/`WA` 等标准词。
- **算题数又快又准**：提交记录和去重过题表 `user_solved_problems` 在同一事务里更新，同一道题 AC 十次只算 1 题；力扣中国站采用零假行双汇总表（`user_platform_stats` / `user_platform_daily_stats`）避免流水膨胀；周期统计走覆盖索引，排行榜支持一次请求算完。
- **力扣中国站口径（仅 `leetcode.cn`）**：每次同步 1 次日历 GET（增量窗口 90 天、全量按接口返回抓）+ 1 次合并 GraphQL POST（生涯总提交 / 生涯 AC 提交 `acSubmits` / 去重 AC + 最近 30 条全状态提交，接口降级时兜底最近 15 条 AC）；`submit_logs` 只存真实近期明细，绝不为凑数写合成假行。周赛公开接口只有官方排名与积分、不公开单场过题数，页面「通过」列显示 `-`。
- **完整的校队协作和后台**：团队管理、站内私信、公告富文本防 XSS 清洗、后台操作审计日志与抓取状态排查。
- **发布自带安全网**：`deploy-release.sh` 上线前先备份，发完用真实接口探活，出问题自动退回上一版。

## 整体长什么样

```mermaid
flowchart LR
    U["浏览器 / 手机"] -->|HTTPS 443| N["Nginx<br/>静态网页 + /api/* 反代 + 限流"]
    N -->|"/api/* → /v1/*"| A["jufe-algo 单进程<br/>127.0.0.1:8000<br/>user · core_data · agent（可选）"]
    A -->|GORM| P[("PostgreSQL 16<br/>单库 algo")]
    A -->|"缓存 / 登录会话 / 抓取队列"| R[("Redis 7<br/>noeviction")]
    A -->|"排队抓取（asynq）"| OJ["CodeForces · AtCoder · NowCoder · LuoGu · QOJ · LeetCode(CN)"]
```

线上只需要 **Nginx + 1 个 Go 程序 + 2 个容器（PostgreSQL 和 Redis）**。除了 Nginx 的 443/80，其余所有组件只监听本机 `127.0.0.1`。

| 目录 | 负责什么 |
| --- | --- |
| `cmd/server/` | 唯一启动入口：连数据库和 Redis、校验 schema 版本（`-migrate` 模式只执行一次性发布迁移）、组装各模块、起 HTTP 服务和后台任务 |
| `app/user/` | 注册登录、个人资料、角色权限、团队、站内私信 |
| `app/core_data/` | OJ 账号绑定与爬虫、提交/比赛记录、统计和缓存、公告、周报/成就快照 |
| `app/agent/` | 可选的 AI 训练总结模块（`ENABLE_AGENT=1` 才启用，默认关闭） |
| `app/common/` | 公共配置、数据库/Redis 初始化、迁移、队列、登录鉴权、模块间接口契约 |
| `api/` | Protobuf 接口定义（[openapi.yaml](./openapi.yaml) 覆盖全部注册接口） |
| `migrations/` | 数据库 SQL 迁移文件（直接编译进二进制） |
| `deploy/` | 部署脚本、配置模板、systemd 服务模板、Docker 容器编排 |

## 运行前需要装什么

- Go **1.26+**（CI 用的是 1.26.11）
- Docker 和 Docker Compose（用来跑 PostgreSQL 16 和 Redis 7）
- 生产服务器用 Ubuntu 22.04+，需装 `envsubst`（`gettext-base`）、`psql`/`pg_dump`、`nginx`、`sudo`、`systemctl`（构建前端需要 Node.js 22+）

## 快速跑起来

### 本地开发

```bash
# 1) 启动本地 PostgreSQL 16 和 Redis 7（只绑本机 127.0.0.1）
cd deploy
cp .env.example .env
# 打开 .env 把里面的密码和邀请码改成自己的
set -a && source .env && set +a
docker compose --env-file .env -f docker-compose.infra.yml up -d

# 建出单库 algo（线上部署脚本会自动建，本地手动建一次就行）
docker exec -i wust-algo-postgres psql -U "$POSTGRES_USER" -d postgres -c 'CREATE DATABASE algo;'

# 2) 准备一份本地配置文件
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
    source: host=127.0.0.1 user=jufe password=replace-with-strong-password dbname=algo port=5432 sslmode=disable TimeZone=Asia/Shanghai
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

# 3) 先执行一次性 v1 迁移（发布时迁移；启动只校验 schema，不会自动建表）
cd ..
SESSION_COOKIE_SECURE=false go run ./cmd/server -migrate -conf .local/conf/server
# 4) 启动后端（本地走 HTTP 调试要关掉 Secure Cookie）
SESSION_COOKIE_SECURE=false go run ./cmd/server -conf .local/conf/server
```

试一下通没通——没登录调这个接口，返回 `401` 就对了：

```bash
curl -i http://127.0.0.1:8000/v1/user/auth/me
```

前端那边跑 `npm run dev` 后，Vite 会自动把 `/api/*` 转到这里的 `127.0.0.1:8000`。

### 常用开发命令

| 命令 | 干嘛的 |
| --- | --- |
| `make build` | 编译单个程序到 `bin/jufe-algo` |
| `make test` / `go test ./...` | 跑单元测试（含模块边界检查） |
| `make vet` / `go vet ./...` | 静态代码检查 |
| `make ci` | 本地一口气跑完 test + vet + build |

### 服务器首次部署和日常发版

```bash
# 首次部署：填好 deploy/.env 后交给脚本
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env                    # 必填：POSTGRES_PASSWORD / REDIS_PASSWORD / JWT_SECRET / REGISTER_INVITE_CODE
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh

# 日常更新（前后端一起发，失败自动回滚）
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

完整一步步部署、HTTPS 巡检、备份恢复和排障命令，看 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)。

## 重要环境变量（`deploy/.env`）

从 `deploy/.env.example` 复制一份改，**绝对不要把 `deploy/.env` 提交到 Git**。

| 变量名 | 必填 | 默认值 | 人话说明 |
| --- | --- | --- | --- |
| `APP_ROOT` / `APP_USER` | 是 | `/opt/wust-algo` / `acm_tracker` | 服务器部署目录和运行账号 |
| `POSTGRES_HOST` / `POSTGRES_PORT` | 是 | `127.0.0.1` / `5432` | 数据库地址 |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` | 是 | - | 数据库用户名和强密码 |
| `POSTGRES_DB` | 是 | `algo` | 数据库名 |
| `REDIS_HOST` / `REDIS_PORT` / `REDIS_PASSWORD` | 是 | `127.0.0.1` / `6379` / - | 缓存、登录会话和抓取队列共用这一个 Redis |
| `SERVER_HTTP_ADDR` | 是 | `127.0.0.1:8000` | 后端监听地址（脚本强制锁在 `127.0.0.1`） |
| `JWT_SECRET` | 是 | - | 至少 32 位随机字符（配置保留字段，自检会校验长度） |
| `SESSION_COOKIE_SECURE` | 建议 | `true` | 线上 HTTPS 必须 `true`；只有本地 HTTP 调试才写 `false` |
| `REGISTER_INVITE_CODE` | 是 | - | 校队注册邀请码，代码里不再写死默认值 |
| `ENABLE_AGENT` | 否 | `0` | 改成 `1` 才会开启 AI 训练总结模块 |
| `AI_BASE_URL` / `AI_MODEL` / `AI_API_KEY` | 否 | - | 兼容 OpenAI 格式的模型配置（开 AI 模块时必填） |
| `SMTP_*` | 否 | - | 发邮件配置；不配只是发不了邮件，不影响网站使用 |
| `DB_BACKUP_*` | 否 | 见 `.env.example` | 数据库备份目录和保留策略（默认留最近 5 份且 7 天内） |
| `OSS_BUCKET` / `OSS_PREFIX` / `OSS_ENDPOINT` | 否 | - | 可选：配了会把数据库备份顺手传到同地域阿里云 OSS |

## 其他文档去哪看

- 全部接口清单：[openapi.yaml](./openapi.yaml)
- 完整部署与运维手册：[deploy/QUICKSTART.md](./deploy/QUICKSTART.md)（精简速览：[DEPLOYMENT.md](./DEPLOYMENT.md)）
- 给开发者和 AI 看的规矩：[AGENTS.md](./AGENTS.md)
- 历史版本变更：[CHANGELOG.md](./CHANGELOG.md)

## 开源协议与致谢

本项目采用 **MIT License** 开源（详见 [LICENSE](./LICENSE)，完整保留原始版权行 `Copyright (c) 2020 go-kratos`）。

### 上游来源

- 后端改自 [WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT 协议）。
- 前端改自 [WUSTACM/WUST-Algo-Frontend](https://github.com/WUSTACM/WUST-Algo-Frontend)。

### 用到的主要开源组件（与 `go.mod` 一致）

| 项目 / 组件 | 拿来干嘛的 | 许可证（SPDX） |
| --- | --- | --- |
| [WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker) | 上游基础代码与业务原型 | MIT（见 `LICENSE`） |
| [go-kratos/kratos](https://github.com/go-kratos/kratos) | Go Web 框架与中间件 | `MIT` |
| [pressly/goose](https://github.com/pressly/goose)（v3） | PostgreSQL SQL 迁移与数据库锁 | `MIT` |
| [alexedwards/scs](https://github.com/alexedwards/scs)（v2 + `goredisstore`） | HttpOnly Cookie 登录会话（存 Redis） | `MIT` |
| [hibiken/asynq](https://github.com/hibiken/asynq) | 基于 Redis 的抓取任务队列、重试与死信归档 | `MIT` |
| [go-gorm/gorm](https://github.com/go-gorm/gorm) | PostgreSQL 数据库访问层 | `MIT` |
| [gorm.io/driver/postgres](https://github.com/go-gorm/postgres) | GORM 的 PostgreSQL 驱动 | `MIT` |
| [redis/go-redis](https://github.com/redis/go-redis)（v9） | Redis 客户端 | `BSD-2-Clause` |
| [microcosm-cc/bluemonday](https://github.com/microcosm-cc/bluemonday) | 公告富文本 HTML 白名单清洗（防 XSS） | `BSD-3-Clause` |
| [PuerkitoBio/goquery](https://github.com/PuerkitoBio/goquery) | 解析 OJ 网页 HTML | `BSD-3-Clause` |
| [robfig/cron](https://github.com/robfig/cron) | 定时触发自动抓取 | `MIT` |
| [golang.org/x/sync](https://github.com/golang/sync) | 并发编排与 `singleflight` 防缓存击穿 | `BSD-3-Clause` |
| [golang.org/x/crypto](https://github.com/golang/crypto) | bcrypt 密码哈希与加密工具 | `BSD-3-Clause` |
| [golang.org/x/time](https://github.com/golang/time) | 抓取限流 | `BSD-3-Clause` |
| [go.uber.org/automaxprocs](https://github.com/uber-go/automaxprocs) | 按容器 CPU 配额自动设 GOMAXPROCS | `MIT` |
| [go-kratos/blades](https://github.com/go-kratos/blades)（含 openai 适配） | 可选 AI 训练总结编排 | `MIT` |
| [volcengine/volcengine-go-sdk](https://github.com/volcengine/volcengine-go-sdk) | 可选 AI 模型 SDK | `Apache-2.0` |
| [go-gomail/gomail](https://github.com/go-gomail/gomail)（v2） | 发邮件通知（SMTP） | `MIT` |
| [protobuf](https://github.com/protocolbuffers/protobuf-go) / [grpc-go](https://github.com/grpc/grpc-go) / [genproto](https://github.com/googleapis/go-genproto) | 接口类型生成与框架依赖 | `BSD-3-Clause` |
| Go 标准库（含 `net/http` Cookie 与防 CSRF） | 运行时与 HTTP 基础能力 | `BSD-3-Clause` |

### 特别感谢

- 感谢 WUSTACM 开源社区提供的原始工程。
- AtCoder 提交数据借用了社区开源接口 [kenkoooo/AtCoderProblems](https://github.com/kenkoooo/AtCoderProblems)（`MIT`），非常感谢。
