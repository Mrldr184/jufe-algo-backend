# JUXFE Algo Backend — Agent Guide

本文件是本仓库对 AI 助手的**唯一权威说明**。动代码前先读完本文；
其他文档的职责见文末「文档地图」，不要在别处重复维护同类信息。

## 项目概览

校队算法训练数据平台（JUXFE Algo / 枫零社）后端。聚合多个 OJ 的公开提交记录，
提供统计、排名、团队、公告与后台管理，数据全部落在自有服务器。

- 上游：[WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT，源自 CWXU-Algo）
- 前端仓库：[Mrldr184/juxfe-algo-frontend](https://github.com/Mrldr184/juxfe-algo-frontend)
- 支持平台：CodeForces、AtCoder、NowCoder、LuoGu、QOJ
- **不支持 LeetCode（力扣）**

## 技术栈

Go 1.26 · [Kratos](https://go-kratos.dev) v2 · PostgreSQL 16 单库 `algo`（GORM + `pressly/goose/v3`）·
Redis 7（统计缓存 + `scs` 服务端 Cookie Session + `hibiken/asynq` 任务队列）·
单进程 `cmd/server` 模块化单体（模块边界由 `app/common/contracts` 强制）

## 目录结构

```text
cmd/server/                  # 唯一入口：装配 DB/Redis、执行迁移、构造模块、HTTP 中间件、后台 Worker
migrations/                  # goose/v3 版本化 SQL 迁移（embed.go 内嵌进二进制）
api/                         # Protobuf 定义的 HTTP 契约（openapi.yaml 覆盖 proto 生成 + 手写扩展全部路由）
app/
├── common/                  # 配置、DB/Redis、迁移执行、asynq 事件、鉴权/会话、跨模块契约
│   └── contracts/           # 模块间接口契约与 boundary_test.go（CI 强制模块边界）
├── user/                    # 认证与会话、资料、角色、团队、私信
│   ├── module.go            # 模块装配入口（NewModule + 对外 Bridge）
│   └── internal/{biz,data,server,service}
├── core_data/               # OJ 绑定/抓取、提交与比赛、统计、公告、定时任务
│   ├── module.go
│   ├── task/                # asynq 任务、cron、抓取任务状态机
│   └── internal/{biz,data,spider,server,service}
└── agent/                   # 可选 AI 训练总结（ENABLE_AGENT=1 时才构造）
deploy/                      # 部署脚本、配置模板、systemd 单元、容器编排
.github/scripts/             # check-docs.sh：文档防回潮门禁（CI 在 shellcheck 后执行）
```

模块遵循 Kratos 分层：`internal/biz`（用例）→ `internal/data`（模型与 DAL）→
`internal/server`（路由装配）→ `internal/service`（接口实现）。跨模块只允许通过
`app/common/contracts` 的契约与各模块 `module.go` 暴露的 Bridge 交互，禁止直接 import 其他模块 internal。

## 常用命令

```bash
make build            # 编译单二进制到 ./bin/juxfe-algo
make test             # 运行测试（go test ./...）
make vet              # go vet ./...
make ci               # 本地执行 test + vet + build

go run ./cmd/server -conf <配置目录>   # 本地启动（首次启动自动执行 goose 迁移）
go test ./app/core_data/...            # 单模块测试
go build -o /tmp/juxfe-algo ./cmd/server
```

CI（`.github/workflows/ci.yml`）会执行：gitleaks 密钥扫描 → shellcheck →
文档门禁（`.github/scripts/check-docs.sh`）→ `make test` → `make vet` →
govulncheck → 编译 `cmd/server` 并上传产物。

## 爬虫工作机制

```text
业务请求（手动/绑定/定时/重爬）→ 任务落库 spider_refresh_jobs（活跃任务部分唯一索引防竞态）
        → 投递 asynq「spider」队列（Redis）→ core_data worker 按 job 串行消费
        → 平台插件 FetchSubmitLog / FetchContestLog → 清洗去重 + verdict 归一化
        → 同一事务写 submit_logs + user_solved_problems（幂等 upsert / 精确重算）
        → 失效该用户相关统计缓存（精确 key，无全库 SCAN）
```

- 任务语义为 At-Least-Once：所有写回幂等，任务状态更新带 `WHERE status IN ('queued','running')` 前置条件。
- 换绑后 `platforms.pending_full_sync=TRUE`，任务结束后自动补跑一次全量抓取。
- 新增平台：在 `app/core_data/internal/spider/platform/` 实现
  `SubmitLogFetcher`（`FetchSubmitLog`）与 `Provider`（`Name`），在 `init()` 调用
  `spider.Register()`，并在 `app/core_data/internal/spider/registry.go` 添加平台常量与
  `CanonicalPlatform` 归一；HTTP Client 统一 30s 超时，并补 `NormalizeVerdict` 单测。
- 统计口径：AC 按 `user_id + platform + problem_key` 去重，problem 为空时回退 `submit_id`；
  时区统一 `Asia/Shanghai`；与各 OJ 主页数字不保证一致。

## 配置与密钥

| 项 | 位置 | 说明 |
| --- | --- | --- |
| 服务配置 | `deploy/.env` → 渲染为 `/opt/wust-algo/conf/server/config.yaml`（0600） | **不进 git**；生产只改服务器上的 `.env` |
| 单库 | `POSTGRES_DB`（缺省 `algo`） | 版本化迁移由 goose/v3 在启动时执行 |
| 会话 Cookie | `SESSION_COOKIE_SECURE` | 生产必须 `true`（HTTPS + HttpOnly + SameSite=Lax，Cookie 名 `juxfe_sid`） |
| 注册邀请码 | `REGISTER_INVITE_CODE` + `system_configs` 库内记录 | 不再有硬编码默认邀请码；两者皆空时注册接口拒绝 |
| 配置保留位 | `server.jwt_secret`（`JWT_SECRET`） | preflight 强制 ≥32 字符；当前鉴权走 Cookie 会话，该值为配置保留字段 |
| OJ 抓取账号 | 进程环境变量 `LUOGU_USERNAME/LUOGU_PASSWORD/QOJ_USERNAME/QOJ_PASSWORD` | 模板见 `deploy/oj.env.example`；未配置时洛谷/QOJ 返回「账号未配置」，其余平台不受影响 |
| AI / 邮件 | `ENABLE_AGENT` / `AI_*` / `SMTP_*` | 默认关闭；`ENABLE_AGENT=1` 时才构造 agent 模块 |

## 协作与发布约定

### 1. 不在服务器上临时改脚本

服务器上的代码更新与发布只允许使用仓库自带脚本：

```bash
cd /opt/wust-algo/tracker
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

禁止在服务器上用 `cat >`、`sed -i` 等方式修改脚本或配置，也禁止
`rm -rf` 仓库目录：`deploy/.env` 不在 git 里，删除后会以新随机密码重新生成，
与已初始化的 PostgreSQL 凭据不一致，服务将无法启动。

### 2. 先验证，再推送

依赖升级、构建相关改动，先在本地实际执行验证，再 commit / push：

```bash
go build ./...
make test
make vet
govulncheck ./...
bash deploy/scripts/preflight.sh   # 涉及部署脚本/环境变量时
```

CI 单次运行约 3-5 分钟，不要用它当调试器。

### 3. 走 GitHub Flow，不绕过检查

- 分支命名：`fix/xxx`、`feat/xxx`、`docs/xxx`
- 推送后开 PR，CI 全绿再 squash 合并
- **合并后必须验证分支已删除**：

  ```bash
  git ls-remote --heads origin   # 应只剩 refs/heads/main
  ```

  `gh pr merge --delete-branch` 并非总是生效，必要时手动
  `git push origin --delete <分支名>`。
- 遇到 CI 或脚手架本身的缺陷（例如镜像源不支持 `npm audit` 接口），
  修它并提 PR，而不是删除检查或加 `|| true` 糊过去

## 文档地图

| 文档 | 面向 | 内容 |
| --- | --- | --- |
| `AGENTS.md`（本文） | AI 助手 | 权威说明：结构、命令、约定、坑 |
| `CLAUDE.md` | Claude Code | 仅指针，指向本文 |
| `README.md` | 人类 | 项目定位、架构概览、快速开始、环境变量、SPDX 许可 |
| `deploy/QUICKSTART.md` | 人类 | 完整部署、HTTPS + Cookie 巡检、备份恢复、故障排查 |
| `openapi.yaml` | 人类 + 前端 | HTTP API 契约（覆盖全部注册路由，Cookie Session 鉴权） |
| `DEPLOYMENT.md` | 人类 | 部署速览（详细步骤以 QUICKSTART 为准） |
| `CHANGELOG.md` | 人类 | 版本变更记录 |
