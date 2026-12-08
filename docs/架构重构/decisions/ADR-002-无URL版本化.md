# ADR-002 · 无 URL 版本化：/api 为唯一基线

> 状态：Accepted　日期：2026-12-07

## 背景

- 系统尚未发布、无外部消费者；SPA 与后端同版本发布，插件通过协议版本头协商。
- Zalando rule 115 禁止 URL 版本化、rule 114 要求媒体类型版本化；不引入 /v1、/v2。

## 决定

- 所有 HTTP API 固定在 /api 下；OpenAPI 作为唯一契约，破坏性变更通过 CI 门禁（oasdiff）阻止，需与 SPA 同版本发布。
- 插件协议通过 X-Plugin-Protocol-Version 与风险版本号协商；不支持时返回 426 Upgrade Required。

## 后果

- 删除历史 v1/v2 方案；文档、Nginx、探针、前端都只认 /api。
- 未来若开放第三方 API，再写 ADR 讨论版本化策略。
