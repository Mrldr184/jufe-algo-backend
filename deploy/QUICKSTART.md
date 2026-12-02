# JUXFE Algo 后端部署与运维 Quickstart

> 适用于 Ubuntu 22.04+，默认部署根目录 `/opt/wust-algo`，运行用户 `acm_tracker`。
> 终态架构：Nginx + 单进程 `juxfe-algo`（`127.0.0.1:8000`）+ 2 个容器（PostgreSQL 16 / Redis 7）。
> 服务器上的变更一律走本仓库脚本，不要手工改 `/etc/nginx`、systemd 单元或 `deploy/.env` 以外的配置。

## 1. 前置条件

```bash
sudo apt update
sudo apt install -y git curl nginx gettext-base postgresql-client build-essential
docker compose version    # 需要 Docker 与 Compose 插件

# Go 1.26+（与 go.mod 对齐）
cd /tmp
wget https://go.dev/dl/go1.26.11.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.26.11.linux-amd64.tar.gz
echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.bashrc
source ~/.bashrc
```

创建部署用户并准备目录：

```bash
sudo adduser acm_tracker
sudo usermod -aG sudo acm_tracker
getent group docker >/dev/null && sudo usermod -aG docker acm_tracker

sudo mkdir -p /opt/wust-algo
sudo chown -R acm_tracker:acm_tracker /opt/wust-algo
sudo -iu acm_tracker
cd /opt/wust-algo
git clone https://github.com/Mrldr184/juxfe-algo-backend.git tracker
git clone https://github.com/Mrldr184/juxfe-algo-frontend.git frontend
```

## 2. 首次部署后端

```bash
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env
```

`.env` 至少确认：`POSTGRES_PASSWORD`、`REDIS_PASSWORD`、`JWT_SECRET`（≥32 字符随机串）、`REGISTER_INVITE_CODE`。
`SERVER_HTTP_ADDR` 默认 `127.0.0.1:8000`；`ENABLE_AGENT=0` 直到 AI/SMTP 配置就绪。

```bash
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh
```

脚本会依次：安装并启动 PostgreSQL/Redis 容器 → 创建单库 `algo` → 渲染 `conf/server/config.yaml` →
编译 `bin/juxfe-algo` → 安装 `juxfe-algo.service` 与备份/巡检 timer → 停用旧单元 → 启动并等待健康应答。

```bash
systemctl status juxfe-algo --no-pager
journalctl -u juxfe-algo -n 100 --no-pager
bash deploy/scripts/status.sh
```

## 3. 首次部署前端与 HTTPS + Cookie 巡检

```bash
cd /opt/wust-algo/frontend
cp deploy/.env.example deploy/.env
nano deploy/.env      # 至少配置 DOMAIN；启用 HTTPS 时填 SSL_CERT_PATH / SSL_KEY_PATH
bash deploy/scripts/deploy-frontend.sh
```

HTTPS 就绪后确认后端 `deploy/.env` 中 `SESSION_COOKIE_SECURE=true`（生产必须），然后巡检：

```bash
sudo nginx -t

# 后端进程：未登录访问受保护接口必须 401（不是 502/500）
curl -i http://127.0.0.1:8000/v1/user/auth/me

# Nginx 入口（HTTPS）：同样应返回 401，说明反代与鉴权链路正常
curl -i https://<你的域名或IP>/api/user/auth/me

# 登录后检查 Cookie 属性（HttpOnly / Secure / SameSite=Lax / Path=/）
curl -i -c /tmp/juxfe-cookie.txt -H 'Content-Type: application/json' \
  -d '{"username":"<用户名>","password":"<密码>"}' \
  https://<你的域名或IP>/api/user/auth/login
grep juxfe_sid /tmp/juxfe-cookie.txt
```

## 4. 创建首位管理员

先在前端注册普通账号，然后执行：

```bash
cd /opt/wust-algo/tracker
bash deploy/scripts/init-admin.sh your_username
```

退出登录再重新登录，即可获得管理员权限。

## 5. 日常发布（自动备份 + 失败回滚）

```bash
cd /opt/wust-algo/tracker && git pull
cd /opt/wust-algo/frontend && git pull
cd /opt/wust-algo/tracker

bash deploy/scripts/preflight.sh      # 提前检查命令、变量、目录、端口
bash deploy/scripts/deploy-release.sh # 备份 → 构建 → 部署后端/前端 → nginx -t → 401 探针
```

- 发布前备份写入 `/opt/wust-algo/backups/release-<时间戳>/`（bin / conf / 前端 dist / nginx / systemd）。
- 任一步失败会自动回滚到该备份并重启服务；备份保留供人工核对。

## 6. 数据库备份与恢复（单库 algo）

备份由 `wust-db-backup.timer` 定时执行，也可手动触发：

```bash
cd /opt/wust-algo/tracker
bash deploy/scripts/backup-db.sh
systemctl list-timers wust-db-backup.timer
ls -l /opt/wust-algo/backups/database/latest   # 指向 db-<时间戳>.tar.gz
```

保留策略：最近 5 份且不超过 7 天；配置 `OSS_BUCKET` 时会额外上传对象存储（未配置只保留本地归档）。
归档内容为 `db-<时间戳>/algo.dump`（pg_dump custom 格式）与 `SHA256SUMS`。恢复步骤：

```bash
cd /opt/wust-algo/tracker
set -a && . deploy/.env && set +a
cd /opt/wust-algo/backups/database
tar -xzf latest -C /tmp

# 校验：与备份时记录的 SHA256SUMS 人工比对
sha256sum /tmp/db-<时间戳>/algo.dump
cat /tmp/db-<时间戳>/SHA256SUMS

sudo systemctl stop juxfe-algo
docker exec -i wust-algo-postgres psql -U "$POSTGRES_USER" -d postgres \
  -c "DROP DATABASE IF EXISTS \"$POSTGRES_DB\";" -c "CREATE DATABASE \"$POSTGRES_DB\";"
docker exec -i wust-algo-postgres pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
  --clean --if-exists --no-owner --no-privileges < /tmp/db-<时间戳>/algo.dump
sudo systemctl start juxfe-algo
```

## 7. 巡检与故障排查速查

```bash
systemctl status juxfe-algo --no-pager              # 单元状态
journalctl -u juxfe-algo -n 200 --no-pager          # 应用日志
journalctl -u juxfe-algo-healthcheck -n 100 --no-pager  # 定时巡检告警（默认每 10 分钟）
bash deploy/scripts/status.sh                       # 单元/容器/端口/Redis 水位/asynq 队列
bash deploy/scripts/preflight.sh                    # 发布前环境自检
```

常见问题：

- 登录后立刻掉线：确认 HTTPS 已启用、`SESSION_COOKIE_SECURE=true`，浏览器正常回传 `juxfe_sid`。
- 缓存或登录随机失败：检查 Redis 是否 noeviction 且内存水位低于 80%（`status.sh` 会告警）。
- 抓取任务堆积：查看 `status.sh` 的 asynq 队列计数与 `journalctl -u juxfe-algo` 中的抓取日志。
- 发布失败：脚本已自动回滚；按输出的备份路径人工核对，仍异常时 `systemctl restart juxfe-algo` 并检查 `nginx -t`。

## 8. 已知风险与建议（未完全闭环）

以下两项是终验收审计（docs/04 的 OPS-04 / OPS-05）确认仍未闭环的风险，**当前按风险接受处理，不代表已解决**：

- **服务账号权限过大（OPS-05）**：部署账号 acm_tracker 仍在 sudo 与 docker 组中。
  docker 组等价于宿主机 root，因此该账号一旦泄露即等同 root 失守。当前为单管理员自维服务器，
  接受该风险以换取部署便利；**更换服务器 / 增加协作者 / 开放注册前**应按最小权限收紧：
  - 把服务账号移出 docker 组，容器操作改用受限 helper（或由 root 执行 compose 相关单元）；
  - 用 /etc/sudoers.d/ 白名单替换全量 sudo（仅保留 nginx -t、systemctl、部署脚本所需命令）；
  - 部署目录与备份目录按最小可写范围授权，不要整盘 chown。
- **备份未异地（OPS-04）**：数据库备份默认写入 DB_BACKUP_DIR（缺省 /opt/wust-algo/backups/database），
  与生产数据同盘；OS/磁盘故障会同时丢生产与备份。OSS_BUCKET 上传只是可选钩子且当前未配置。
  建议后续接入**同地域对象存储**（开启版本化 + 生命周期），并给 status.sh 增加"最近一次备份时间/大小"检查；
  在完成异地备份前，应把该风险视为灾备缺口。
