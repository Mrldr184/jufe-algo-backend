# ADR-036：Principal 由平台中间件每请求解析一次

- 状态：已采纳
- 范围：私有 HTTP 面、各域 handler、组合根装配、角色常量

## 背景

十个业务域各自声明「读会话里的 user_id」与「按 user_id 读 IAM 用户」的窄接口，组合根为每个域写一个 Principal/Actor 适配器；每个 handler 各自反复调用 `h.actor(ctx)` 解析当前用户。结果是：同一件事有十套类型与一个组合根适配层，新人要弄清楚「此刻谁是调用者」得翻许多文件；角色常量在 `iam/internal/domain` 与 `platform/authz` 各定义一份；三个跨域通用中间件（强制改密网关、`PATCH /api/users/{id}` 未知字段拒绝、插件协议版本闸门）落在组合根 `cmd/server`。

## 选项

1. 保持现状：各域自带会话/Principal 端口与适配器，handler 各自解析。
2. 每个 handler 从 request context 里直接读 `session.Manager` 与 IAM reader。
3. 平台中间件在私有面每请求解析一次调用者，放进 context；handler 经单一入口读取。

## 决定

- 采用选项 3。`platform/httpapi.ResolvePrincipal(sessions, source, logger)` 挂在私有面 `RequireUser` 之后：每请求经 `PrincipalSource`（实现：IAM 的 `Reader.Principal`）加载一次用户，写成 `authz.Principal{UserID, Role, Name}` 放入 context（`authz.WithPrincipal`）；匿名请求放行给 `RequireUser`；用户行不存在按 401 problem 处理，其他读取失败返回 503。
- `authz.FromContext(ctx)` 是业务代码读取当前调用者的唯一入口。各域不再持有 `Sessions` / `Principal` / `Roles` 依赖；`module.go` 的 `Deps` 相应删除。各域原有的 `Actor` 结构保留本域审计所需字段，`RequestID` 取 `problem.TraceID(ctx)`。
- `RouterDeps` 增加 `Principals`，与 `Sessions`、`Versions` 一样必填：任一缺失，启动即 panic，不存在静默跳过。
- 三个原在组合根的业务中间件搬回所属域：强制改密网关与严格用户 PATCH 校验在 `internal/iam/internal/http`，插件协议版本闸门在 `internal/oji/internal/http`；`cmd/server` 只保留装配顺序。
- 角色常量只保留 `platform/authz` 一份词表；`iam/internal/domain` 的角色常量改为引用它的字符串值，其他域不再写角色字面量。

## 后果

- 新增私有路由自动拿到当前用户；handler 不再各自写「解析会话 → 查用户 → 401」样板，也拿不到各不相同的假实现。
- 每请求仍是一次会话读取加一次用户读取；原实现里同一 handler 往往两者都做，没有增加查询次数。
- 平台层只定义 `PrincipalSource` 窄接口，不反向依赖业务域；IAM 是它的实现。
- `cmd/server` 更薄，只负责构造、延迟绑定与中间件装配；业务中间件跟所属域一起测试。
