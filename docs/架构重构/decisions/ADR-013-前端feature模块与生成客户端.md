# ADR-013 · 前端 feature 模块 + 生成客户端

> 状态：Accepted　日期：2026-12-07

## 背景

- 旧前端 5,910 行单文件 api.ts、7 种解包、3 套错误判定、巨型页面，无法随域演进。
- 预发布可重写前端结构，保留 v11 设计系统与纯函数资产。

## 决定

- src/features/domain 目录：每域 api.ts、components、views、composables；共享 src/shared 下 ui/utils/stores。**（2026-12-07 修订：目录以本 ADR 修订段为准；views/composables 取消，页面编排放 src/pages）**
- openapi-typescript 生成类型 + openapi-fetch 极简客户端；@tanstack/vue-query 管服务端状态；页面禁止直接 fetch/axios。
- 传输层转换（UUID string、RFC3339、cursor、problem）只在 api 层做一次；页面用领域模型。
- 表单校验用手写 domain 校验 + HTML 约束，不引入重型表单库。

## 后果

- 生成类型文件入库、CI diff；openapi-typescript 处于维护模式，锁定版本并预留换生成器（types-only，无运行时锁定）。
- 旧 api.ts/旧 views 删除，纯函数与设计系统按需迁移。

## 修订（2026-12-07，W0 文档整改）

- 目录细化为四层：`src/app`（入口/router/store/query provider）、`src/pages`（路由级编排，可组合多个 feature）、`src/features/<domain>/{api,queries,components,index.ts}`、`src/shared`。
- 边界：features 之间禁止互相 import；pages 只能 import feature 的 `index.ts`；页面不直接 import `src/api/gen/types.ts`（传输转换只在 feature api 层）。用 ESLint 核心 `no-restricted-imports` 实现，不引入 `eslint-plugin-boundaries`。
- 油猴脚本源码收编进 `packages/userscript/`（esbuild 出 IIFE），随前端版本构建与发布。

## 现状修正（2026-12-09，代码事实）

- **@tanstack/vue-query 从未被业务代码使用**（`git grep` 0 引用），依赖与 `VueQueryPlugin` 注册已于 2026-12-09 移除；当前服务端状态由 feature composable（`use<X>.ts`）+ `ref/computed` + 显式轮询承载。
- 本 ADR 的 feature 模块、生成客户端、传输转换决定仍然有效，与 vue-query 无关；上述 2026-12-07 正文作为历史设计口径保留不改。
