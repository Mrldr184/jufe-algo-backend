# JUXFE Algo Backend 部署说明（精简版）

> 本文是部署速览。完整步骤（创建用户、安装 Go/Node、HTTPS、备份恢复、故障排查）见
> [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)；项目定位、架构与依赖许可见 [README.md](./README.md)。

## 部署形态

- **Nginx** 对外提供 HTTPS 443（80 只做 ACME 校验与跳转），并承载前端静态站点与 `/api/*` 反向代理。
- **单进程 `juxfe-algo`**（systemd 单元 `juxfe-algo.service`）默认监听 `127.0.0.1:8000`，内含
  `user` / `core_data` /（可选）`agent` 模块。
- **2 个容器**：PostgreSQL 16（单库 `algo`）与 Redis 7（统计缓存 + 服务端会话 + asynq 队列），均只监听 `127.0.0.1`。
- 版本化迁移由 `pressly/goose/v3` 在进程启动时自动执行；配置由 `deploy/.env` 渲染为
  `conf/server/config.yaml`（0600）。
- 登录态为 HttpOnly Cookie `juxfe_sid`（Secure + SameSite=Lax）；生产必须在 `deploy/.env` 中设置
  `SESSION_COOKIE_SECURE=true`。

## 服务器目录

```text
/opt/wust-algo/
├── tracker/        # 后端仓库
├── frontend/       # 前端仓库
├── bin/            # juxfe-algo 二进制
├── conf/           # 渲染后的配置与 OJ 抓取账号（oj.env）
├── infra/          # 容器编排与 .env
└── backups/        # 发布备份与数据库归档
```

默认部署用户 `acm_tracker`，根目录可用 `deploy/.env` 的 `APP_ROOT` / `APP_USER` 调整。

## 首次部署

```bash
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env     # 至少修改：POSTGRES_PASSWORD / REDIS_PASSWORD / JWT_SECRET / REGISTER_INVITE_CODE

bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh

# 前端在其仓库内单独部署一次（之后统一走 deploy-release.sh）
cd /opt/wust-algo/frontend
cp deploy/.env.example deploy/.env && nano deploy/.env
bash deploy/scripts/deploy-frontend.sh
```

## 日常发布（自动备份 + 失败回滚）

```bash
cd /opt/wust-algo/tracker && git pull
cd /opt/wust-algo/frontend && git pull
cd /opt/wust-algo/tracker

bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

`deploy-release.sh` 会先备份 `bin / conf / 前端 dist / nginx 站点 / systemd 单元` 到
`/opt/wust-algo/backups/release-<时间戳>/`，随后构建并部署后端与前端、执行 `nginx -t`，
并用真实探针（未登录访问受保护接口返回 401）校验；任一步失败自动回滚到该备份。

## 数据库备份与恢复（单库 algo）

- 定时备份由 `wust-db-backup.timer` 执行（也可 `bash deploy/scripts/backup-db.sh` 手动触发）：
  产物为 `backups/database/db-<时间戳>.tar.gz`（内含 `algo.dump` 与 `SHA256SUMS`），
  `latest` 为最近一次归档软链；保留最近 5 份且不超过 7 天。
- 恢复：停止 `juxfe-algo` → 解压归档 → 重建空库 `algo` → `pg_restore --clean --if-exists --no-owner --no-privileges`
  → 启动服务。完整命令见 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md) 第 6 节。

## 巡检命令

```bash
systemctl status juxfe-algo --no-pager
journalctl -u juxfe-algo -n 100 --no-pager
bash deploy/scripts/status.sh
bash deploy/scripts/preflight.sh
```

## 配置要点

- `deploy/.env` 含数据库/Redis 密码与会话配置，**不进 git，也不要提交到任何仓库**。
- 注册需要邀请码：`REGISTER_INVITE_CODE`（库内 `system_configs` 可覆盖），没有硬编码默认值。
- 洛谷/QOJ 抓取需要进程环境变量 `LUOGU_USERNAME/LUOGU_PASSWORD/QOJ_USERNAME/QOJ_PASSWORD`，
  模板见 `deploy/oj.env.example`；未配置时这两个平台返回「账号未配置」。
- `ENABLE_AGENT=0` 为默认；启用 AI 总结需同时配置 `AI_*` 与 `SMTP_*`。

## 注意

- 服务器上禁止手工改脚本、nginx 配置或 systemd 单元；一切通过仓库脚本发布。
- 禁止 `rm -rf` 仓库目录：`deploy/.env` 不在 git 里，删除会重新生成随机密码并与已初始化数据库不一致。
