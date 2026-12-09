# JUFE Algo 后端部署与运维手册（greenfield）

> 适用于 Ubuntu 22.04+；默认部署根 `/opt/jufe-algo`，运行账号 `jufe`（H §9）。
> 目标拓扑：**Nginx（80/443）→ jufe-algo serve（127.0.0.1:8000，systemd）→ PostgreSQL 16**；
> 没有 Redis，作业队列 River 与登录会话都在 PostgreSQL 里。
> **死规矩**：服务器上的改动一律走仓库模板 + 发布脚本；不要手改 `/etc/nginx`、systemd unit
> 或 `conf/.env`。环境变量清单见 [ENV.md](./ENV.md)。

## 1. 基础环境

~~~bash
sudo apt update
sudo apt install -y git curl nginx gettext-base postgresql-client build-essential
docker compose version    # 确认 Docker / Compose 插件可用（PostgreSQL 容器）

# Go 1.26+（与 go.mod 一致）
cd /tmp
wget https://go.dev/dl/go1.26.11.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.26.11.linux-amd64.tar.gz
echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.bashrc
source ~/.bashrc
~~~

创建运行账号，并把仓库放到部署根下（**账号名与服务 unit 的 User 必须一致**）：

~~~bash
sudo useradd -m -s /bin/bash jufe
sudo usermod -aG sudo jufe
getent group docker >/dev/null && sudo usermod -aG docker jufe

sudo mkdir -p /opt/jufe-algo
sudo chown -R jufe:jufe /opt/jufe-algo
sudo -iu jufe
cd /opt/jufe-algo
git clone https://github.com/Mrldr184/jufe-algo-backend.git tracker
git clone https://github.com/Mrldr184/jufe-algo-frontend.git frontend
~~~

## 2. 首次部署后端

~~~bash
cd /opt/jufe-algo/tracker
cp deploy/.env.example deploy/.env
nano deploy/.env
~~~

至少改这几项（其余保持默认）：

- `POSTGRES_PASSWORD`（同时用于容器与 DSN）
- `BOOTSTRAP_ADMIN_USERNAME` / `BOOTSTRAP_ADMIN_PASSWORD`（空库首次部署必须给密码，seed 幂等创建管理员）
- `APP_ROOT=/opt/jufe-algo`、`APP_USER=jufe`（应与 systemd 运行账号一致）
- `TRUST_FORWARDED_FOR=true`（生产在 Nginx 之后）

先自检、再部署：

~~~bash
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-backend.sh
~~~

`deploy-backend.sh` 会完成：启动 PostgreSQL 容器 → 等待就绪 → 渲染 `conf/.env` →
构建 `bin/jufe-algo` → 停旧进程 → `migrate-db.sh`（建库 + 幂等迁移）→ `seed`（幂等）→
安装 systemd 与备份/巡检 timer → 启动 → 等 `/healthz` 返回 **HTTP 200 且 status=ok**。

迁移只在发布窗口执行，`serve` 启动只校验 schema；**迁移失败即中止发布**，不会降级启动。

## 3. 首次部署前端与 Nginx

前端仓只负责构建 `dist`；Nginx 配置统一由后端模板渲染（顺序固定：前端构建 → 后端渲染）：

~~~bash
cd /opt/jufe-algo/frontend
bash deploy/scripts/build-frontend.sh    # 只构建 dist；前端仓没有 deploy/.env

# HTTPS 证书路径写在**后端** deploy/.env：Nginx 统一由后端 render-nginx.sh 渲染。
cd /opt/jufe-algo/tracker
nano deploy/.env      # 填 DOMAIN、SSL_CERT_PATH、SSL_KEY_PATH（两项都指向存在的证书文件）
bash deploy/scripts/render-nginx.sh
sudo nginx -t
~~~

验证链路（全部在本机执行）：

~~~bash
# 1) 直连后端：/healthz 200 且 status=ok
curl -fsS http://127.0.0.1:8000/healthz

# 2) 经 Nginx：未登录会话接口必须 401 + application/problem+json
curl -s -i https://<域名或IP>/api/auth/session | head -20

# 3) /healthz 只对本机开放：外网访问应为 404，且不是 SPA HTML
curl -s -o /dev/null -w '%{http_code}\n' https://<域名或IP>/healthz
~~~

## 4. 日常发布（自动备份，失败回滚文件）

~~~bash
cd /opt/jufe-algo/tracker && git pull
cd /opt/jufe-algo/frontend && git pull
cd /opt/jufe-algo/tracker

bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
~~~

- 发布前把二进制/配置/前端 dist/Nginx/systemd 备份到 `/opt/jufe-algo/backups/release-<时间戳>/`；
  任一步失败自动恢复这些文件并重启上一版（**数据库不做回滚、不改名**）。
- **二次发布安全**：migrate 幂等。同一个库连续发布两次，第二次 goose/river 都是 0 条（no-op），
  库名与数据不变；这也是 deploy-drill 的固定断言。
- `deploy-release.sh` 末尾跑四段探针：直连 `/healthz` 200+status=ok、经 Nginx 的
  `/api/auth/session` 401 problem+json、`/userscript/` 不存在路径 404、未知 `/api/` **401 problem+json**（登录门先于路由）。

## 5. 数据库：迁移、备份、恢复

~~~bash
# 只读检查当前版本（status=current|behind|ahead|absent|unmanaged|unreachable）
bash deploy/scripts/migrate-db.sh --check

# 单独执行迁移（幂等；发布链已自动调用）
bash deploy/scripts/migrate-db.sh

# 每日自动备份 + 手动备份
bash deploy/scripts/backup-db.sh
systemctl list-timers wust-db-backup.timer
ls -l /opt/jufe-algo/backups/database/latest
~~~

`backup-db.sh` 产出 `db-<时间戳>.tar.gz`，内含 `algo.dump`、`SHA256SUMS` 与
`FINGERPRINTS.tsv`（每张表的 `count(*)` + 内容指纹）。恢复演练必须先落到**新库**：

~~~bash
# 1) 解包/校验由脚本自动完成；目标库默认 <生产库>_restore_<时间戳>
bash deploy/scripts/db-restore.sh --dump /opt/jufe-algo/backups/database/db-<时间戳>.tar.gz

# 2) 脚本恢复后会重算表级 count+指纹并与 FINGERPRINTS.tsv 逐行比对，失败即非 0
# 3) 确认这是灾难恢复时，按脚本打印的切换命令（停服 → 旧库改名保留 → 新库改名上线）人工执行
~~~

`db-restore.sh` **只恢复到新库名**，拒绝把生产库当目标；切换是人工步骤，发布链永远不碰库名。

## 6. 从 v1 旧库一次性切换（人工窗口）

greenfield 是空库基线，旧 v1 库不能原地升级。切换脚本只跑一次，且**不属于发布链**：

~~~bash
cd /opt/jufe-algo/tracker
bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo --dry-run   # 先看计划
sudo bash deploy/scripts/legacy/cutover-v1-to-greenfield.sh --confirm algo        # 人工窗口执行
~~~

脚本会：创建 `jufe` 账号并 chown 新目录 → 停服 → 旧库整库改名为 `algo_pre_v1`（保留）→
新建空库 `algo` → 迁移 → 打印 seed 与 `deploy-release.sh` 命令。旧库保留到本学期结束；
到期只允许用 `deploy/scripts/drop-preserved-db.sh --name algo_pre_v1 --confirm algo_pre_v1`
清理（要求 24h 内有备份、无活动连接）。

## 7. 巡检与排障

~~~bash
systemctl status jufe-algo --no-pager                  # 服务状态
journalctl -u jufe-algo -n 200 --no-pager              # 最近日志
journalctl -u jufe-algo-healthcheck -n 100 --no-pager  # 每 10 分钟巡检的告警
bash deploy/scripts/status.sh                          # 服务/容器/healthz/磁盘/timer/备份
bash deploy/scripts/preflight.sh                       # 发布前体检
~~~

常见状况：

- **/healthz 非 200 或 status=degraded**：看 `journalctl -u jufe-algo`；常见是数据库连不上
  或迁移版本不符（`serve` 只校验、不迁移）。
- **发布后 502**：确认 `jufe-algo` 是否已启动并监听 `127.0.0.1:8000`，再看 `nginx -t`。
- **登录后掉线**：确认走 HTTPS（prod 的 Cookie 自动 Secure），以及 Nginx 是否覆盖了
  `X-Forwarded-For`（模板已固定，`preflight.sh` 会断言）。
- **洛谷/QOJ 抓不到**：服务端抓取已下线，只能由学生用浏览器插件同步；不要往
  `/opt/jufe-algo/conf/oj.env` 填账号（`preflight.sh` 会拦截）。

## 8. 目前没彻底解决的运维风险

- **备份与生产同盘（OPS-04）**：备份默认在 `/opt/jufe-algo/backups/database`，云盘损坏会一起丢。
  脚本已留 `OSS_BUCKET` 上传钩子，正式开放学生注册前建议配置同地域 OSS。
- **部署账号权限偏大（OPS-05）**：`jufe` 在 `sudo`/`docker` 组（进 docker 组基本等同 root）。
  换新服务器或多人维护前建议收紧 sudoers 白名单。
