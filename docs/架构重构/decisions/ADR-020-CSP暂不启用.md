# ADR-020 · CSP 暂不启用

> 状态：Accepted　日期：2026-12-09

## 背景

- 现网 Nginx 模板未下发 Content-Security-Policy，只在 `deploy/nginx/algo-server.inc.tpl` 以注释形式说明「暂不设」，00/ADR 无正式记录（W7-R27）。
- 前端仍有内联样式来源：Vue scoped 样式编译为内联 `<style>`，主题切换依赖 `<html data-theme>`；ECharts / DOMPurify 在运行期注入 DOM。
- 强制 CSP 需先清内联 style/script，属 W8 级改造；本轮 greenfield 上线不做，但必须显式记录取舍，避免「沉默不设」。

## 决定

- **暂不启用 CSP**（不下发 `Content-Security-Policy` 响应头）；其余安全头（X-Content-Type-Options、Referrer-Policy、frame 限制等）按 Nginx 模板保留。
- 本 ADR 记录启用前置条件与验证方式；后续按新 ADR 变更。

## 启用前置条件

1. 前端清除内联 style/script：Vue scoped 样式改外链 CSS；移除残留 `style` 属性（主题已走 `data-theme` + CSS 变量）。
2. ECharts / DOMPurify 产物同源打包且不使用 `eval` / `new Function`（现状满足，需加 CI 断言防回潮）。
3. 第三方资源同源自托管（@fortawesome 已走打包）。
4. 先以 `Content-Security-Policy-Report-Only` 跑满一个发布窗口，收集违规后再切强制。

## 验证方式

- 报告期：Report-Only 头 + `securitypolicyviolation` 日志，发布窗口内 0 新增违规。
- 强制期：Playwright 真栈链路（登录 / 同步 / 统计 / 任务 / 导出 / 文化 / 后台）零 CSP 阻断；Deploy Drill 断言响应头存在且 `nginx -t` 通过。

## 后果

- 不设 CSP 期间，XSS 防线依赖服务端模板 + Markdown DOMPurify + 无 `eval`，缺一层防御纵深。
- 补齐属 W8 级工作量（前端样式体系 + 发布模板 + e2e），不阻塞本次 pre-release 上线；启用前不得宣称「已加固 CSP」。
