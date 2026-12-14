# ADR-028 · 升级 Go 1.27.5 清除最后一条安全公告

> 状态：Accepted　日期：2026-12-11

## 背景

- 2026-12-11 的 govulncheck 仍报 1 条 module 级公告 GO-2026-7038；该公告只在 Go 1.27.5
  修复，1.26.12 没有补丁。代码路径不可达，但 CI 的 govulncheck 门禁要求 module 级零残留。
- 现行基线是 Go 1.26.12（ADR-022）。带着一条 module 级告警发布，会让后续安全扫描长期飘红。

## 决定

1. `go.mod`：`go 1.27.5`（按 `go mod tidy` 的规范形态，不再单列 `toolchain` 行）。
2. CI 唯一版本入口 `.github/actions/setup-go` 改为 1.27.5；ci / nightly / release /
   deploy-drill 共用这一处。
3. 本机与服务器构建统一用 Go 1.27.5（`GOTOOLCHAIN` 可自动下载；离线环境需预装）。
4. 不改产品行为；升级后用 1.27.5 重跑 build、vet、test、`go mod tidy -diff` 与
   `govulncheck ./...`，全部 0 退出。

## 后果

- GO-2026-7038 清除，govulncheck 不再有 module 级告警。
- Go 1.27 标准库与 1.26 兼容（本次 build/vet/test 全绿）；今后使用 1.27 新 API 时旧工具链
  无法构建，版本已由 CI 唯一入口统一。
- 离线/内网构建需要预装 1.27.5；否则 `GOTOOLCHAIN=auto` 的按需下载会失败。
