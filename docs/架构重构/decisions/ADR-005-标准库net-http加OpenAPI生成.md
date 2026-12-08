# ADR-005 · 标准库 net/http + OpenAPI 生成服务端（去掉 Kratos/proto）

> 状态：Accepted　日期：2026-12-07

## 背景

- Kratos/proto 双轨带来 1.1 万行生成代码、operation 白名单、错误编码不一致，实际项目只用了 Kratos 的 mux。
- Go 1.22+ ServeMux 支持方法+路径通配；oapi-codegen 支持 std-http-server 与 OpenAPI 3.1。

## 决定

- HTTP 使用 net/http + ServeMux；OpenAPI 为唯一契约源，oapi-codegen 生成类型与 server 接口，禁止手写路由漂移。
- 公开接口与私有接口拆两个 spec：public.yaml（/api/auth/*、/api/plugin/*、/healthz）与 private.yaml（其余 /api/*）；前端用合并 spec 生成 TS 类型。
- 中间件手写：RequestID、Recovery、Logging、Session、CSRF、CSRF 豁免、插件 Token 校验；公开/私有路由通过挂载点天然隔离，不再维护 operation 白名单。

## 后果

- 删除 api/*.proto、protobuf/kratos/grpc 依赖；契约更新只改 OpenAPI。
- 契约测试用 kin-openapi 校验真实响应；路由覆盖由生成器 + 测试共同保证。

## 修订（2026-12-07，W0 文档整改）

- 生成模式增补：oapi-codegen 启用 `strict-server: true`，同时生成 std-http server 与 StrictServerInterface；handler 返回 typed response，状态码/媒体类型由生成器约束；strict-server 不校验入参，入参校验仍由 handler + OpenAPI 契约测试负责。
- W0-02 锁定 OpenAPI 3.1 允许写法子集：禁用 webhooks/callbacks/$dynamicRef/unevaluatedProperties/复杂 oneOf 枚举；使用 3.1.2 的 `type: ["T","null"]` 前先经 W0 smoke 验证；生成失败退回 3.0.3 需新 ADR。
- 装配方式：每域 `module.go` 暴露 `<domain>api` 窄接口（方法子集），`cmd/server` 用组合结构体嵌入各域接口，直接满足生成的 StrictServerInterface；不暴露各域 internal/http。
- 精确版本：oapi-codegen v2.9.0 + runtime v1.9.1+（见 ADR-014 修订）。
