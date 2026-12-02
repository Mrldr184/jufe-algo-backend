# JUXFE Algo Backend — 开发者与 AI 必读

> **这是后端仓库对 AI 和协作者的唯一权威说明。** 动手改代码前先读完这篇；其他文档各管各的事，别在别处重复抄一份导致内容打架。

## 一、项目一句话介绍

校队算法训练数据平台（JUXFE Algo / 枫零社）的 Go 后端。定时去 5 个 OJ 抓同学们的公开提交记录，给网页提供刷题统计、排行、团队、公告和后台管理，数据全部存在自己的服务器上。

- 上游来源：[WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT，源自 CWXU-Algo）
- 配套前端：[Mrldr184/juxfe-algo-frontend](https://github.com/Mrldr184/juxfe-algo-frontend)
- 支持的 OJ：CodeForces、AtCoder、NowCoder、LuoGu、QOJ
- **不支持力扣（LeetCode）**

## 二、核心技术栈

Go 1.26 · [Kratos](https://go-kratos.dev) v2 · PostgreSQL 16 单库 `algo`（GORM + `pressly/goose/v3`）· Redis 7（缓存 + `scs` 服务端 Cookie 会话 + `hibiken/asynq` 抓取队列）· 单进程模块化单体（`cmd/server`）

## 三、代码目录怎么分的

```text
cmd/server/                  # 唯一启动入口：连库/Redis、跑迁移、组装模块、挂中间件、起后台任务
migrations/                  # goose/v3 版本化 SQL 迁移（通过 embed.go 打进二进制）
api/                         # Protobuf 定义的 HTTP 接口（openapi.yaml 覆盖全部路由）
app/
├── common/                  # 配置、DB/Redis、迁移、asynq 队列、登录会话与权限、跨模块契约
│   └── contracts/           # 模块间接口定义 + boundary_test.go（CI 自动拦截跨模块乱查表）
├── user/                    # 注册登录、个人资料、角色权限、团队、站内私信
│   ├── module.go            # 模块对外入口（NewModule 和 Bridge）
│   └── internal/{biz,data,server,service}
├── core_data/               # OJ 绑定与抓取、提交/比赛数据、统计、公告、定时任务
│   ├── module.go
│   ├── task/                # asynq 任务、定时 cron、抓取任务状态机
│   └── internal/{biz,data,spider,server,service}
└── agent/                   # 可选 AI 总结模块（ENABLE_AGENT=1 才初始化）
deploy/                      # 部署脚本、配置模板、systemd 模板、Docker 编排
.github/scripts/             # check-docs.sh：CI 文档检查脚本
```

**分层与边界铁律**：
- 模块内部遵循 `internal/biz`（业务逻辑）→ `internal/data`（模型与数据库读写）→ `internal/server`（路由注册）→ `internal/service`（接口处理）。
- **模块之间不许直接 import 对方的 `internal/`，也不许在 `user` 代码里直接写 SQL 查 `core_data` 的表**——跨模块协作一律走 `app/common/contracts`，CI 里的 `boundary_test.go` 会自动拦。

## 四、平时常用的命令

```bash
make build            # 编译单个程序到 ./bin/juxfe-algo
make test             # 跑单元测试（go test ./...）
make vet              # 静态检查（go vet ./...）
make ci               # 本地跑完 test + vet + build

go run ./cmd/server -conf <配置目录>   # 本地跑起来（首次启动自动建表）
go test ./app/core_data/...            # 只测爬虫和统计模块
go build -o /tmp/juxfe-algo ./cmd/server
```

提 PR 后 GitHub CI（`.github/workflows/ci.yml`）会自动跑：gitleaks 密钥扫描 → shellcheck → 文档检查（`.github/scripts/check-docs.sh`）→ `make test` → `make vet` → `govulncheck` → 编译 `cmd/server`。

## 五、爬虫是怎么工作的

```text
点刷新 / 绑定新号 / 定时任务
  → 写入 spider_refresh_jobs 任务表（数据库唯一索引防止重复排队）
  → 扔进 Redis 的 asynq「spider」队列
  → 后端 worker 取出任务去对应 OJ 抓数据
  → 清洗去重 + 统一判题结果（verdict 归一化为 AC/WA 等）
  → 同一个数据库事务里更新 submit_logs 和 user_solved_problems
  → 精准清掉这个学生的统计缓存（不做全库 SCAN）
```

- **重复跑也不能坏数据**：asynq 保证“至少执行一次”，所以写库一律走幂等 `ON CONFLICT`，更新任务状态必须带 `WHERE status IN ('queued','running')`。
- **换绑期间正好在抓怎么办**：`platforms.pending_full_sync` 会记成 `TRUE`，等手头这趟抓完会自动补跑一次全量同步。
- **以后要加新 OJ 平台怎么写**：在 `app/core_data/internal/spider/platform/` 实现 `SubmitLogFetcher` 和 `Provider`，在 `init()` 里调 `spider.Register()`，并在 `app/core_data/internal/spider/registry.go` 加上标准平台名与 `CanonicalPlatform` 映射；HTTP 客户端必须设 30 秒超时，记得补上 `NormalizeVerdict` 单元测试。
- **统计口径**：过题数按 `user_id + platform + problem_key` 去重（题名为空时拿 `submit_id` 兜底），时区统一 `Asia/Shanghai`；和各 OJ 官网主页数字不保证一模一样。

## 六、配置和密钥都在哪

| 东西 | 在哪 | 注意事项 |
| --- | --- | --- |
| 服务配置 | 服务器 `deploy/.env` → 脚本渲染到 `/opt/wust-algo/conf/server/config.yaml`（`0600` 权限） | **不进 git**；生产只改服务器上的 `.env` |
| 单库名称 | `POSTGRES_DB`（默认 `algo`） | 启动时由 `goose/v3` 自动升级表结构 |
| 登录 Cookie | `SESSION_COOKIE_SECURE` | 线上 HTTPS 必须 `true`（Cookie 名 `juxfe_sid`，HttpOnly + SameSite=Lax） |
| 注册邀请码 | `REGISTER_INVITE_CODE` + 库内 `system_configs` | 代码里没有默认邀请码；两边都空时会拒绝注册 |
| 保留配置字段 | `server.jwt_secret`（`JWT_SECRET`） | `preflight.sh` 仍校验至少 32 位；目前登录走 Cookie 会话，该项仅作配置保留 |
| 洛谷 / QOJ 抓取账号 | 环境变量 `LUOGU_USERNAME/LUOGU_PASSWORD/QOJ_USERNAME/QOJ_PASSWORD` | 模板见 `deploy/oj.env.example`；不配的话这两个平台提示账号未配置，其他三个照常抓 |
| AI 总结 / 发邮件 | `ENABLE_AGENT` / `AI_*` / `SMTP_*` | 默认关着，设 `ENABLE_AGENT=1` 才启动 AI 模块 |

## 七、协作和发版的 3 条死规矩

### 1. 千万别在服务器上直接改脚本或删目录
线上更新只允许拉代码后跑仓库脚本：

```bash
cd /opt/wust-algo/tracker
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

不许在服务器上用 `sed -i` / `cat >` 临时改脚本或配置，更**严禁 `rm -rf` 仓库目录**——`deploy/.env` 没进 git，删了会重新生成一套新随机密码，跟数据库原来的密码对不上，全站起不来。

### 2. 本地跑通了再 push，别把 CI 当调试器
每次推代码前，先在本地把检查跑一遍（CI 跑一次要 3~5 分钟）：

```bash
go build ./...
make test
make vet
govulncheck ./...
bash .github/scripts/check-docs.sh
bash deploy/scripts/preflight.sh   # 改了部署脚本或环境变量时
```

### 3. 走正规 PR 流程，合并完删干净分支
- 分支名按 `fix/xxx`、`feat/xxx`、`docs/xxx` 起。
- 推送 → 开 PR → 等 CI 全绿再 squash 合并。
- 合并完顺手确认远端只剩 `main`：

```bash
git ls-remote --heads origin   # 应该只看到 refs/heads/main
```

- 遇到 CI 或脚本本身有 bug，修好它再提 PR，不要删检查项或加 `|| true` 蒙混过关。

## 八、本仓库其他文档

| 文档 | 给谁看 | 写什么 |
| --- | --- | --- |
| `AGENTS.md`（本篇） | AI 和开发者 | 结构、命令、爬虫机制、协作红线 |
| `CLAUDE.md` | Claude Code | 短指针，指向本文 |
| `README.md` | 新人 / 开源访客 | 项目介绍、本地启动、环境变量、开源协议 |
| `deploy/QUICKSTART.md` | 运维 | 从零部署、HTTPS 巡检、备份恢复、排障 |
| `DEPLOYMENT.md` | 运维 | 部署一页速览 |
| `openapi.yaml` | 前后端开发 | 全部 HTTP 接口契约 |
| `CHANGELOG.md` | 所有人 | 版本变更历史 |
