# 后端部署速览

> 这篇是 1 分钟速查版。要从零装环境、配 HTTPS、做数据库恢复或排错，请看详细手册 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)；项目介绍见 [README.md](./README.md)。

## 线上跑着什么

- **Nginx**：对外开 HTTPS 443（80 端口只做跳 HTTPS 和证书续期校验），托管前端静态文件，并把 `/api/*` 转给后端。
- **1 个 Go 后端程序 `juxfe-algo`**：由 systemd 管理（`juxfe-algo.service`），只听本机 `127.0.0.1:8000`，里面装了 `user`、`core_data` 和可选的 `agent` 模块。
- **2 个 Docker 容器**：PostgreSQL 16（单库 `algo`）和 Redis 7（缓存、登录会话、抓取队列共用），都只听本机 `127.0.0.1`。
- **表结构和配置**：程序启动时用 `pressly/goose/v3` 自动升级表结构；配置文件由 `deploy/.env` 渲染到 `conf/server/config.yaml`（权限 `0600`）。
- **登录态**：走 HttpOnly Cookie `juxfe_sid`（Secure + SameSite=Lax），线上 `.env` 里必须开 `SESSION_COOKIE_SECURE=true`。

## 服务器目录长什么样

```text
/opt/wust-algo/
├── tracker/        # 后端代码仓库（里面有没进 git 的 deploy/.env）
├── frontend/       # 前端代码仓库
├── bin/            # 编译出来的后端程序 juxfe-algo
├── conf/           # 脚本生成的配置文件；oj.env 已废弃（洛谷/QOJ 服务端抓取已下线，禁止配置其凭据）
├── infra/          # PostgreSQL / Redis 容器编排和数据
└── backups/        # 发版自动备份和每日数据库归档
```

默认运行用户叫 `acm_tracker`，路径和用户名可以在 `deploy/.env` 里通过 `APP_ROOT` / `APP_USER` 改。

## 首次部署

```bash
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env     # 至少改好：POSTGRES_PASSWORD / REDIS_PASSWORD / JWT_SECRET / REGISTER_INVITE_CODE

bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh

# 前端先去前端目录部署一次（以后日常更新就都统一走 deploy-release.sh）
cd /opt/wust-algo/frontend
cp deploy/.env.example deploy/.env && nano deploy/.env
bash deploy/scripts/deploy-frontend.sh
```

## 日常更新（带自动备份和失败回滚）

```bash
cd /opt/wust-algo/tracker && git pull
cd /opt/wust-algo/frontend && git pull
cd /opt/wust-algo/tracker

bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

`deploy-release.sh` 会先把旧的二进制、配置、前端网页、Nginx 和 systemd 配置备份到 `/opt/wust-algo/backups/release-<时间戳>/`，再构建上线，最后发真实接口请求验收（未登录必须返回 401）。哪一步失败就会自动退回备份。

## 数据库备份和恢复（单库 `algo`）

- 每天由 `wust-db-backup.timer` 自动备份（也可以手动跑 `bash deploy/scripts/backup-db.sh`），生成 `backups/database/db-<时间戳>.tar.gz`（含 `algo.dump` 和 `SHA256SUMS` 校验文件），`latest` 软链指向最新一份；默认保留最近 5 份且不超过 7 天。
- 恢复流程：停掉 `juxfe-algo` → 解压并核对校验码 → 重建空库 `algo` → `pg_restore` 导入 → 重启服务。完整复制粘贴命令见 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md) 第 6 节。

## 常用检查命令

```bash
systemctl status juxfe-algo --no-pager
journalctl -u juxfe-algo -n 100 --no-pager
bash deploy/scripts/status.sh
bash deploy/scripts/preflight.sh
```

## 千万注意这 3 件事

- `deploy/.env` 里全是密码和邀请码，**绝对不能提交到 Git**，也**千万别 `rm -rf` 服务器上的代码目录**（删了重生成会导致数据库密码对不上）。
- 别上服务器手工改脚本、Nginx 配置或 systemd 服务文件，统一改完仓库再跑脚本发布。
- **洛谷和 QOJ 的服务端抓取已下线（v5 §6.7 / D9）**：`/opt/wust-algo/conf/oj.env` 禁止再出现 `LUOGU_USERNAME`/`LUOGU_PASSWORD`/`QOJ_USERNAME`/`QOJ_PASSWORD`；这两个平台只能通过浏览器同步插件上传，`preflight.sh` 会拦截残留凭据。
