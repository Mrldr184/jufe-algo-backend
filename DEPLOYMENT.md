# 后端部署速览

> 这篇是 1 分钟速查版。要从零装环境、配 HTTPS、做数据库恢复或排错，请看详细手册 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md)；项目介绍见 [README.md](./README.md)。

## 线上跑着什么

- **Nginx**：对外开 HTTPS 443（80 端口只做跳 HTTPS 和证书续期校验），托管前端静态文件，并把 `/api/*` 转给后端。
- **1 个 Go 后端程序 `jufe-algo`**：由 systemd 管理（`jufe-algo.service`），只听本机 `127.0.0.1:8000`，里面装了 `user`、`core_data` 和可选的 `agent` 模块。
- **2 个 Docker 容器**：PostgreSQL 16（单库 `algo`）和 Redis 7（缓存、登录会话、抓取队列共用），都只听本机 `127.0.0.1`。
- **表结构和配置**：迁移由 `pressly/goose/v3` 管理，只在发布窗口执行一次（`./jufe-algo -migrate`，deploy 脚本自动调用）；服务启动只校验 schema 版本（缺失/落后拒绝启动），不再自动改表。配置文件由 `deploy/.env` 渲染到 `conf/server/config.yaml`（权限 `0600`）。
- **登录态**：走 HttpOnly Cookie `jufe_sid`（Secure + SameSite=Lax），线上 `.env` 里必须开 `SESSION_COOKIE_SECURE=true`。

## 服务器目录长什么样

```text
/opt/wust-algo/
├── tracker/        # 后端代码仓库（里面有没进 git 的 deploy/.env）
├── frontend/       # 前端代码仓库
├── bin/            # 编译出来的后端程序 jufe-algo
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

`deploy-release.sh` 会先把旧的二进制、配置、前端网页、Nginx 和 systemd 配置备份到 `/opt/wust-algo/backups/release-<时间戳>/`，再构建上线，最后发真实接口请求验收（未登录必须返回 401）。哪一步失败就会自动退回备份。从 v1 起，发布流程还会在起服务前执行一次性数据库迁移（见下一节）；目标库已经是 v1 时不额外停服、不改库。

## v1 基线首次上线（空库窗口，一次性）

v1 是空库基线：旧库（v1 之前的 1..11 版结构）不能原地升级（goose 的 version=1 与 v1 新基线同号，会被误判为已迁移），必须先改名旧库再建空库。

1. `bash deploy/scripts/preflight.sh`：看输出确认本次发布走「旧库改名重建」路径，且 `algo_pre_v1` 不存在；
2. `bash deploy/scripts/deploy-release.sh`：脚本按以下顺序自动执行，任一步失败即中止发布并走既有回滚：
   - 备份上一 release（二进制/配置/前端/Nginx/systemd）并武装自动回滚；
   - 停服 `jufe-algo`；
   - `ALTER DATABASE algo RENAME TO algo_pre_v1`（旧库整库保留，不备份、不导数据、不回灌）；
   - `CREATE DATABASE algo`；
   - 用新编译的 `jufe-algo -migrate` 一次性建 v1 基线（36 表）；
   - psql 复核 goose 版本与 v1 结构签名，通过后才启动新服务、切流量。
3. 只想看计划或手工执行：`bash deploy/scripts/rebuild-db-v1.sh --dry-run` / `bash deploy/scripts/rebuild-db-v1.sh`
   （手工执行需输入确认词 `REBUILD-V1`）。
4. 已经迁到 v1 后再发布：上述步骤为 no-op（不停服、不改库）；服务启动只校验 schema 版本。

## 数据库回滚（v1 发布失败 / 上线后需回退）

- **自动回滚**：`deploy-release.sh` 发布失败时，若本次发布做过「旧库改名 + v1 迁移」，会先调用
  `rebuild-db-v1.sh --rollback` 把库名切回旧库，再恢复上一 release 的二进制/配置并重启。
- **手工回滚**（先停服，再切库，最后回退上一 release）：
  1. `sudo systemctl stop jufe-algo`；
  2. `bash deploy/scripts/rebuild-db-v1.sh --rollback --state-file <状态文件>`（幂等；已回滚过会直接退出 0）；
     状态文件默认在 `/opt/wust-algo/backups/release-<时间戳>/db-rebuild-v1.state`，发布成功后归档为
     `.state.done`（手工回滚时把路径直接指向该 `.done` 文件即可）；
  3. 从 `release-<时间戳>` 备份恢复上一版 `bin/`、`conf/` 后重启，或按既有流程重新部署上一 release。
- 回滚只改库名：不做 dump 回灌、不执行 Down；v1 新库保留为 `algo_v1_<时间戳>`，确认无事后手工 `DROP DATABASE`。

## 数据库备份和恢复（单库 `algo`）

- 每天由 `wust-db-backup.timer` 自动备份（也可以手动跑 `bash deploy/scripts/backup-db.sh`），生成 `backups/database/db-<时间戳>.tar.gz`（含 `algo.dump` 和 `SHA256SUMS` 校验文件），`latest` 软链指向最新一份；默认保留最近 5 份且不超过 7 天。
- 恢复流程：停掉 `jufe-algo` → 解压并核对校验码 → 重建空库 `algo` → `pg_restore` 导入 → 重启服务。完整复制粘贴命令见 [deploy/QUICKSTART.md](./deploy/QUICKSTART.md) 第 6 节。

## 常用检查命令

```bash
systemctl status jufe-algo --no-pager
journalctl -u jufe-algo -n 100 --no-pager
bash deploy/scripts/status.sh
bash deploy/scripts/preflight.sh
```

## 千万注意这 3 件事

- `deploy/.env` 里全是密码和邀请码，**绝对不能提交到 Git**，也**千万别 `rm -rf` 服务器上的代码目录**（删了重生成会导致数据库密码对不上）。
- 别上服务器手工改脚本、Nginx 配置或 systemd 服务文件，统一改完仓库再跑脚本发布。
- **洛谷和 QOJ 的服务端抓取已下线（v5 §6.7 / D9）**：`/opt/wust-algo/conf/oj.env` 禁止再出现 `LUOGU_USERNAME`/`LUOGU_PASSWORD`/`QOJ_USERNAME`/`QOJ_PASSWORD`；这两个平台只能通过浏览器同步插件上传，`preflight.sh` 会拦截残留凭据。
