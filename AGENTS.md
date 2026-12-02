# JUXFE Algo Backend Agent Guide

面向 AI 助手与协作者的工程约定。改动前先读本文件。

## 协作与发布约定

### 1. 不在服务器上临时改脚本

服务器上的代码更新与发布只允许使用仓库自带脚本：

```bash
cd /opt/wust-algo/tracker
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

禁止在服务器上用 `cat > 文件`、`sed -i` 等方式修改脚本或配置，
也禁止 `rm -rf` 删除仓库目录：`deploy/.env` 不在 git 里，
删除后会用新随机密码重新生成，与已初始化的数据库、RabbitMQ 凭据不一致，
服务将无法启动。

### 2. 先在能运行的环境验证，再推送

依赖升级、构建相关改动，先在服务器或本地实际执行验证，再 commit / push：

```bash
go build ./...
cd app/gateway && go build ./...
govulncheck ./...
```

CI 单次运行约 3-5 分钟，不要用它当调试器。

### 3. 走 GitHub Flow，不绕过检查

- 分支命名：`fix/xxx`、`feat/xxx`、`docs/xxx`
- 推送后开 PR，CI 全绿再 squash 合并，合并后删除分支
- 遇到 CI 或脚手架本身的缺陷（例如镜像源不支持 `npm audit` 接口），
  修它并提 PR，而不是删除检查或加 `|| true` 糊过去

## 常用命令

```bash
make build                                  # 编译全部服务到 ./bin/
make test                                   # 运行测试
make vet                                    # go vet
go test ./app/user/...                      # 单服务测试
go build -o /tmp/user ./app/user/cmd/user   # 单服务编译
```

## 代码结构

Kratos 标准分层：`cmd` 入口 + wire，`internal/biz` 用例，`internal/data` 数据访问，
`internal/server` 装配，`internal/service` 接口实现。

爬虫为插件式：在 `app/core_data/internal/spider/platform/` 实现
`SubmitLogFetcher` 与 `Provider`，在 `init()` 中 `spider.Register()`。

## 注意事项

- `deploy/.env` 含数据库、Redis、RabbitMQ 密码与 JWT 密钥，**不进 git**
- 洛谷与 QOJ 抓取需要配置账号：服务器上 `/opt/wust-algo/conf/oj.env`
  中的 `LUOGU_USERNAME` / `LUOGU_PASSWORD` / `QOJ_USERNAME` / `QOJ_PASSWORD`，
  未配置时这两个平台会返回「账号未配置」错误，其余平台不受影响
- 默认注册邀请码在 `app/user/internal/service/auth.go` 的
  `defaultRegisterInviteCode`；修改后需同步 `auth_rules_test.go`
- 当前不支持 LeetCode（力扣）抓取
