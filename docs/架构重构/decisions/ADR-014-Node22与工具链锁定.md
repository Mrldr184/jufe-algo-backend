# ADR-014 · Node 22 与工具链锁定

> 状态：Accepted　日期：2026-12-07

## 背景

- 旧前端 engines 允许 Node 20.19，而 Scalar/Redocly 等工具有 22+ 要求；生成链版本未锁。
- 预发布可统一开发/CI/服务器 Node 版本。

## 决定

- Node 22 LTS（>=22.12）统一开发、CI、部署构建；frontend engines 与 CI/服务器同步。
- 工具版本锁精确版本：Redocly 2.87.x、oasdiff 1.39.x、oapi-codegen **v2.9.0 + runtime v1.9.1+**、kin-openapi、openapi-typescript 7.13.x、openapi-fetch 0.17.x、@tanstack/vue-query 5.x、testcontainers-go、River **v0.45.x**、sqlc **≥1.30（W0 smoke 后钉 patch）**、goose 锁版本。
- P0 先做一次 codegen 全链路 smoke 并记录命令/耗时。

## 修订（2026-12-07，W0 文档整改）

- oapi-codegen 精确版本定为 v2.9.0（2026-11-21）+ runtime v1.9.1+；OpenAPI 3.1 支持 2026-07（v2.8.0）才 initial，W0 必须实测 3.1 子集，失败退回 3.0.3 需新 ADR。
- 生成链：oapi-codegen 启用 `strict-server: true`（见 ADR-005 修订）；public/private 各生成一个 StrictServerInterface，由 cmd/server 组合结构体满足。
- golangci-lint 保持可选；若启用只开 depguard + forbidigo 的最小规则，禁止默认全量拖慢 PR（depguard 不能禁 time.Now，禁 time.Now 用 forbidigo 或 AST 边界测试）。
- 精确版本统一维护在 [工具链版本](../工具链版本.md)：本 ADR 只锁选型与升级纪律；W0-04 实测后把 `+`/`x`/`≥` 全部钉 patch，升级需新 ADR。

## 修订（2026-12-08，esbuild 用途限定）

- Vite 8 的打包器已改为 **rolldown**，**不提供 esbuild**；`juxfe-algo-frontend` 现无 esbuild 依赖（实测 package.json + package-lock）。
- **esbuild 作为独立 devDependency 引入**，用途**限定**为 `packages/userscript` 的 IIFE 单文件构建（需要 IIFE 格式 + `@version` banner + 无 module 预加载），不复用于 SPA 构建；纯构建期工具、无运行时依赖。
- esbuild 版本在 W0-03 / W1-F02 骨架落地时按 [工具链版本](../工具链版本.md) 钉精确 patch（升级同样需新 ADR）。

## 现状修正（2026-12-09，代码事实）

- **@tanstack/vue-query 未被代码使用，已于 2026-12-09 从 `package.json` / `package-lock` 移除**：lock 依赖树同步减少 6 条（vue-query / query-core / match-sorter-utils / vue-demi / @vue/devtools-api / remove-accents），生成物与契约 0 漂移。
- Node 22 与其余工具版本锁定不变；本 ADR 正文保留 2026-12-07 的选型记录。
