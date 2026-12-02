# JUXFE Algo Backend — Agent Guide

本文件是本仓库对 AI 助手的**唯一权威说明**。动代码前先读完本文；
其他文档的职责见文末「文档地图」，不要在别处重复维护同类信息。

## 项目概览

校队算法训练数据平台后端。聚合多个 OJ 的公开提交记录，提供统计、排名、
团队与后台管理，数据落在自有服务器上。

- 上游：[WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT）
- 前端仓库：[Mrldr184/juxfe-algo-frontend](https://github.com/Mrldr184/juxfe-algo-frontend)
- 支持平台：CodeForces、NowCoder、LuoGu、AtCoder、QOJ
- **不支持 LeetCode（力扣）**

## 技术栈

Go 1.26 · [Kratos](https://go-kratos.dev) v2 · PostgreSQL + GORM · Redis ·
RabbitMQ · Consul · Wire · Protobuf/gRPC

## 目录结构

```
app/
├── common/      # 配置、DB/Redis 初始化、服务发现、事件、鉴权
├── gateway/     # HTTP 网关（独立 Go module，路由/JWT/CORS/熔断）
├── user/        # 认证、资料、角色、团队、私信
├── core_data/   # 提交日志、OJ 爬虫、统计、比赛、定时任务
└── agent/       # AI 训练总结（默认关闭）
api/             # Protobuf 定义
deploy/          # 部署脚本、配置模板、systemd 单元
```

每个服务遵循 Kratos 标准分层：`cmd`（入口 + wire）→ `internal/biz`（用例）→
`internal/data`（模型与 DAL）→ `internal/server`（装配）→ `internal/service`（接口实现）。

## 常用命令

```bash
make build                                  # 编译全部服务到 ./bin/
make test                                   # 运行测试
make vet                                    # go vet
make all                                    # 生成 api + config + wire

go test ./app/user/...                      # 单服务测试
go build -o /tmp/user ./app/user/cmd/user   # 单服务编译
cd app/gateway && go build ./...            # gateway 是独立 module，需单独构建
```

CI（`.github/workflows/ci.yml`）会执行：gitleaks 密钥扫描 → shellcheck →
`make test` → `make vet` → govulncheck（主模块与 gateway）→ 编译 → 上传产物。

## 爬虫工作机制

```
业务请求 → 投递事件到 RabbitMQ「spider」队列 → core_data 消费
        → 按平台插件抓取 → 清洗去重 → 写 submit_logs → 失效 Redis 统计缓存
```

新增平台：在 `app/core_data/internal/spider/platform/` 实现
`SubmitLogFetcher`（`FetchSubmitLog`）与 `Provider`（`Name`），
在 `init()` 中调用 `spider.Register()`，并在
`app/core_data/internal/spider/registry.go` 添加平台常量。

统计口径：AC 按 `user_id + platform + problem` 去重，problem 为空时回退到 submit_id。
与 OJ 主页数字不保证一致。

## 配置与密钥

| 项 | 位置 | 说明 |
| --- | --- | --- |
| 服务配置 | `deploy/.env` → 渲染为 `/opt/wust-algo/conf/<service>/config.yaml` | **不进 git**，含数据库、Redis、RabbitMQ 密码与 JWT 密钥 |
| JWT 密钥 | `server.jwt_secret` | 必填且 **≥32 字符**，否则服务拒绝启动 |
| OJ 抓取账号 | `/opt/wust-algo/conf/oj.env` | 洛谷 `LUOGU_USERNAME`/`LUOGU_PASSWORD`，QOJ `QOJ_USERNAME`/`QOJ_PASSWORD`；未配置时这两个平台返回「账号未配置」，其余平台不受影响 |
| 默认邀请码 | `app/user/internal/service/auth.go` 的 `defaultRegisterInviteCode` | 修改后需同步 `auth_rules_test.go` |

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
与已初始化的 PostgreSQL / RabbitMQ 凭据不一致，服务将无法启动。

### 2. 先验证，再推送

依赖升级、构建相关改动，先在本地或服务器实际执行验证，再 commit / push：

```bash
go build ./...
cd app/gateway && go build ./...
govulncheck ./... && cd app/gateway && govulncheck ./...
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
| `README.md` | 人类 | 功能概览、完整部署流程、接口清单、运维命令 |
| `DEPLOYMENT.md` | 人类 | 部署要点与发布流程（README 的精简补充） |
| `CHANGELOG.md` | 人类 | 版本变更记录 |
