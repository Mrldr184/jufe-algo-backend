# JUFE Algo 后端部署与运维实战手册

> 适用于 Ubuntu 22.04+，默认安装在 `/opt/wust-algo`，运行用户 `acm_tracker`。
> 线上只需要：**Nginx + 1 个后端程序 `jufe-algo`（`127.0.0.1:8000`）+ 2 个容器（PostgreSQL 16 和 Redis 7）**。
> **死规矩**：服务器上的所有改动都走仓库脚本，不要手工改 `/etc/nginx` 或 systemd 服务文件。

## 1. 先把基础环境装好

```bash
sudo apt update
sudo apt install -y git curl nginx gettext-base postgresql-client build-essential
docker compose version    # 确认 Docker 和 Compose 插件已装好

# 安装 Go 1.26+（与 go.mod 一致）
cd /tmp
wget https://go.dev/dl/go1.26.11.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.26.11.linux-amd64.tar.gz
echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.bashrc
source ~/.bashrc
```

建一个专门的部署账号并拉下前后端代码：

```bash
sudo adduser acm_tracker
sudo usermod -aG sudo acm_tracker
getent group docker >/dev/null && sudo usermod -aG docker acm_tracker

sudo mkdir -p /opt/wust-algo
sudo chown -R acm_tracker:acm_tracker /opt/wust-algo
sudo -iu acm_tracker
cd /opt/wust-algo
git clone https://github.com/Mrldr184/jufe-algo-backend.git tracker
git clone https://github.com/Mrldr184/jufe-algo-frontend.git frontend
```

## 2. 首次部署后端

```bash
cd /opt/wust-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env
```

打开 `.env` 后至少把这 6 项改成自己的值：`POSTGRES_PASSWORD`、`REDIS_PASSWORD`、`JWT_SECRET`（至少 32 位随机字符）、`TEACHER_INVITE_CODE`（教师注册邀请码）、`BOOTSTRAP_ADMIN_USERNAME` / `BOOTSTRAP_ADMIN_PASSWORD`（首次启动创建的初始管理员，密码不写日志）。
其余保持默认即可（`SERVER_HTTP_ADDR=127.0.0.1:8000`）。
历史做题记录导出的异步 ZIP 目录 `EXPORT_DIR`（默认 `/opt/wust-algo/data/exports`）和开关 `EXPORT_ENABLED` 也已在模板里；`preflight.sh` 会检查这两项必须显式写在 `.env`，部署脚本会自动建目录并交给运行用户。

然后先自检、再部署：

```bash
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh
```

脚本会自动帮你做完：启动 PostgreSQL 和 Redis 容器 → 建单库 `algo` → 渲染 `conf/server/config.yaml` → 编译 `bin/jufe-algo` → 在启动服务前执行一次性 v1 迁移（`migrate`，空库建 36 表）→ 安装 systemd 服务和备份/巡检定时器 → 启动并等程序就绪。

迁移只在发布时执行一次，服务启动只校验 schema 版本（缺失/落后会拒绝启动）。如果服务器上已有旧库（v1 之前的 1..11 结构），不要直接跑首次部署：请走 `deploy-release.sh`，它会先备份，再执行「停服 → 旧库改名 `algo_pre_v1` → 建空库 → `migrate` → 起服务」，回滚步骤见 [DEPLOYMENT.md](../DEPLOYMENT.md)。

部署完看一眼状态：

```bash
systemctl status jufe-algo --no-pager
journalctl -u jufe-algo -n 100 --no-pager
bash deploy/scripts/status.sh
```

## 3. 首次部署前端 & 检查 HTTPS 登录链路

```bash
cd /opt/wust-algo/frontend
cp deploy/.env.example deploy/.env
nano deploy/.env      # 填 DOMAIN；上 HTTPS 时填 SSL_CERT_PATH 和 SSL_KEY_PATH
bash deploy/scripts/deploy-frontend.sh
```

确认后端 `deploy/.env` 里 `SESSION_COOKIE_SECURE=true`（线上 HTTPS 必须开），然后按顺序验一下链路通没通：

```bash
sudo nginx -t

# 1) 直接问后端：/healthz 返回 200 且 {"status":"ok"} 就说明进程与 DB 都活着
curl -s -i http://127.0.0.1:8000/healthz

# 2) 经 Nginx 问受保护接口：未登录必须 401 + Content-Type: application/problem+json
curl -s -i https://<你的域名或IP>/api/auth/session

# 3) 登录（W2 起真实实现；W1 在 APP_ENV!=prod 时是 DEV_FAKE_LOGIN），确认下发 jufe_sid
curl -s -i -c /tmp/jufe-cookie.txt -H 'Content-Type: application/json' \
  -d '{"username":"<用户名>","password":"<密码>"}' \
  https://<你的域名或IP>/api/auth/session
grep jufe_sid /tmp/jufe-cookie.txt
```

## 4. 把第一个注册账号升成管理员

先在网页上用邀请码注册好你的普通账号，然后上服务器跑一句：

```bash
cd /opt/wust-algo/tracker
bash deploy/scripts/init-admin.sh your_username
```

网页上退出登录再重新登进来，管理后台就会出现。

## 5. 以后日常发版（自动备份，出事自动回滚）

```bash
cd /opt/wust-algo/tracker && git pull
cd /opt/wust-algo/frontend && git pull
cd /opt/wust-algo/tracker

bash deploy/scripts/preflight.sh      # 先查环境变量、命令和端口
bash deploy/scripts/deploy-release.sh # 备份 → 构建 → 部署前后端 → nginx -t → 401 探活
```

- 每次发布前都会自动备份到 `/opt/wust-algo/backups/release-<时间戳>/`。
- 中途只要任何一步失败，脚本会自动还原备份并重启服务。

## 6. 数据库备份与恢复（单库 `algo`）

系统配了每天自动备份的定时器 `wust-db-backup.timer`，你也可以随时手动备一次：

```bash
cd /opt/wust-algo/tracker
bash deploy/scripts/backup-db.sh
systemctl list-timers wust-db-backup.timer
ls -l /opt/wust-algo/backups/database/latest   # 指向最新的 db-<时间戳>.tar.gz
```

默认留最近 **5 份**且不超过 **7 天**；如果你在 `.env` 里填了 `OSS_BUCKET`，脚本会顺手往同地域对象存储也传一份。

真要恢复数据库时，照下面做：

```bash
cd /opt/wust-algo/tracker
set -a && . deploy/.env && set +a
cd /opt/wust-algo/backups/database
tar -xzf latest -C /tmp

# 先核对文件没损坏
sha256sum /tmp/db-<时间戳>/algo.dump
cat /tmp/db-<时间戳>/SHA256SUMS

# 停后端 → 重建空库 → 导入备份 → 重启后端
sudo systemctl stop jufe-algo
docker exec -i wust-algo-postgres psql -U "$POSTGRES_USER" -d postgres \
  -c "DROP DATABASE IF EXISTS \"$POSTGRES_DB\";" -c "CREATE DATABASE \"$POSTGRES_DB\";"
docker exec -i wust-algo-postgres pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
  --clean --if-exists --no-owner --no-privileges < /tmp/db-<时间戳>/algo.dump
sudo systemctl start jufe-algo
```

## 7. 平时巡检与常见问题排查

```bash
systemctl status jufe-algo --no-pager                  # 看后端进程状态
journalctl -u jufe-algo -n 200 --no-pager              # 看后端最近 200 行日志
journalctl -u jufe-algo-healthcheck -n 100 --no-pager  # 看每 10 分钟定时巡检有没有报警
bash deploy/scripts/status.sh                           # 一键看服务、容器、端口、Redis 内存水位和队列
bash deploy/scripts/preflight.sh                        # 发布前环境体检
```

**常见状况怎么查：**
- **登录后一刷新就掉线**：八成是没走 HTTPS 或者后端 `.env` 里 `SESSION_COOKIE_SECURE` 配反了，检查浏览器有没有收到并回传 `jufe_sid`。
- **突然登录不了或缓存报错**：跑 `bash deploy/scripts/status.sh` 看 Redis 是不是 `noeviction` 且内存快顶满 80% 了。
- **爬虫任务一直排队不动**：看 `status.sh` 里的 asynq 队列数量，再翻 `journalctl -u jufe-algo` 里的抓取报错。
- **洛谷或 QOJ 抓不到**：属预期现象——两个平台的服务端抓取已下线，只能由学生用浏览器同步插件上传；不要往 `/opt/wust-algo/conf/oj.env` 填账号（发布脚本会拦截）。
- **发版失败**：脚本会自动退回上一版；如果还不正常，看它打印出的备份目录核对文件，再跑 `systemctl restart jufe-algo` 和 `nginx -t`。

## 8. 坦诚说明：目前还没彻底解决的 2 个运维风险

下面两件事现在先按“个人自维护可接受”搁着，不假装已经修完，心里要有数：

- **服务账号权限偏大（`OPS-05`）**：部署账号 `acm_tracker` 目前在 `sudo` 和 `docker` 组里（进 `docker` 组基本就等同于 `root`）。一个人自己管机器图省事还能接受；**如果以后换新服务器、拉别人一起维护或准备大范围开放**，建议收紧：把 `acm_tracker` 移出 `docker` 组，用 `/etc/sudoers.d/` 白名单只放行 `nginx -t` 和 `systemctl` 等必要命令。
- **备份还和数据库在同一块云盘（`OPS-04`）**：目前备份默认写在 `/opt/wust-algo/backups/database`，万一这块云盘坏了，生产数据和备份会一起丢。脚本里已经留好了 `OSS_BUCKET` 上传钩子，建议正式开放学生注册前配一个同地域阿里云 OSS（走内网免费传，开启版本控制防误删）。