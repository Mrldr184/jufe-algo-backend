# ADR-001 · 认证传输采用同源 Cookie 会话

> 状态：Accepted　日期：2026-12-07（预发布全量重构，无兼容包袱）；**部分被 [ADR-030](./ADR-030-记住我的会话时长.md) 取代**：本文件「修订（2026-12-07）」里的会话 Cookie 持久化与 30min/7d 时长那半句（2026-12-13）

## 背景

- 系统是浏览器同源管理台（前端/后端同域），唯一浏览器客户端是自家 SPA；插件为 Header Token 通道，不使用 Cookie。
- Zalando rule 104 面向开放 API 要求 bearer/oauth2，与本系统形态不符；这是有意识的形态偏离。

## 决定

- 使用服务端会话（scs）+ HttpOnly/Secure/SameSite=Lax Cookie（jufe_sid）；会话数据存 PostgreSQL，不依赖 Redis。
- 不安全方法校验双重 CSRF：CrossOriginProtection（Origin/Sec-Fetch-Site）+ X-CSRF-Token 双提交；插件接口按精确路径豁免 CSRF，只认 Header Token。

## 后果

- 开放第三方 API 时再增加 Bearer 方案，不影响现有契约。
- 会话存储随 ADR-003 放 PostgreSQL；改密/停用/删号递增 session_version 使旧会话失效。

## 修订（2026-12-07）

- 插件公开接口凭证细分：`/api/plugin/claims` 以 **body 中的 claim_code** 为凭证（此时脚本尚无 device token）；`/api/plugin/tokens`、`/api/plugin/sync-sessions*` 用 Header Token。两者都不读 Cookie。
- 创建/撤销插件授权走私有 `/api/plugin-authorizations`（Session+CSRF），不放在豁免前缀下。
- CSRF 双提交与 CrossOriginProtection 的组合保持不变；`net/http.CrossOriginProtection` **于 Go 1.25 引入**（`api/go1.25.txt`、proposal #73626），Go 1.26 稳定可用，本机 go1.26.11 实测通过。
- Cookie 形态：只含随机 session token（服务端按 SHA-256 查 `platform.sessions.data`），**不签名、不加密，不使用 SESSION_SECRET**；HttpOnly+Secure+SameSite=Lax、Path=/、不设 Domain、会话 Cookie（Max-Age=0）、空闲 30min/绝对 7d、登录成功轮换 session id。**实现注意**：scs 的 `Cookie.Persist` 默认 `true`，必须显式设 `false` 才是会话 Cookie（否则带 Max-Age，违反本条）——已由 `TestSessionCookieIsNotPersistent` 钉死，见 H §10 坑 #27。
- CSRF token = 32B crypto/rand，存 session data，常数时间比较；不引入 HMAC 密钥。

## 修订（2026-12-08，CrossOriginProtection 语义澄清）

**CrossOriginProtection 是「跨域防护」，不是「CSRF token 校验」**（实测 11 项，见 `.tmp/w0-smoke/research/RESEARCH-W0-TOOLCHAIN.md` §问题 2）：

- 它只用 `Sec-Fetch-Site` / `Origin` 判跨域，**完全不看 CSRF token**；因此**双提交 `X-CSRF-Token` 校验必须自行实现**，二者互补而非替代。
- **缺少 `Origin` 且缺少 `Sec-Fetch-Site` 的请求一律放行**（非浏览器客户端/部分代理会绕过）→ 双提交 token 是必须项，不是可选加固。
- **GET/HEAD/OPTIONS 永远放行**（即使 `Sec-Fetch-Site: cross-site` 也 200）→ 不得依赖它保护有副作用的 GET。
- `Sec-Fetch-Site: same-site` 也**判定为跨域并拒绝**（403）；将来若有子域需 `AddTrustedOrigin`。
- 默认拒绝响应是 **403 + `text/plain`**，必须用 `SetDenyHandler` 改写成 problem+json（与 00 §5.3 错误体一致）。
- 插件接口豁免按**精确路径 + 方法前缀**注册（如 `POST /api/plugin/...`）；只注册方法不符的 pattern 不会豁免 POST。
