# ADR-022 · Go 1.26.12 与 x/net v0.64.0 安全升级

> 状态：Superseded by [ADR-028](./ADR-028-升级Go-1.27.5清除安全公告.md)（2026-12-11 升级到 1.27.5）　日期：2026-12-11

## 背景

- 2026-12-11 向 main 推送后，Backend CI 的 govulncheck 失败；同一 commit（dfacb28）在 2026-12-10 通过，变化来自漏洞库索引刷新。
- 5 条标准库公告（GO-2026-7037/7039/7049/7051/7052，net/http 与 mime/multipart）固定于 go1.26.12；golang.org/x/net v0.62.0 有 module 级条目，固定于 v0.64.0。
- 生产二进制由 go1.26.11 构建；名单导入、文化资产上传、OJ 抓取等 multipart/net/http 路径在生产可达，需要重发一次。

## 决定

- CI、本地、服务器构建统一使用 Go 1.26.12；`.github/actions/setup-go` 仍是唯一版本入口。
- `go.mod` 增加 `toolchain go1.26.12`，旧 Go 构建时自动切换；`golang.org/x/net` 升到 v0.64.0（连带 `golang.org/x/crypto` v0.60.0，indirect）。
- 工具链版本表、AGENTS、README、deploy/QUICKSTART、本地与部署篇以及 CI 注释同步。
- 修复合入后重发生产一次（构建 → migrate 幂等 → 重启 → healthz）。

## 选项

1. 只升 Go 1.26.12、不动 x/net：govulncheck 可通过（x/net 条目不可达），但留下 module 级告警；不采用。
2. 升到 Go 1.27.5 彻底清 GO-2026-7038：跨 minor 升级，超出安全补丁范围；本次不做。
3. 采用：Go patch + x/net patch + toolchain 指令。

## 后果

- 本地 Go 1.26.11 首次构建会自动下载 1.26.12（需 GOPROXY）；离线环境需要预装。
- govulncheck 仍可能报告不可达的 module 级条目或未来新公告；门禁以 govulncheck 的退出码为准，不为过门禁放宽。
- ADR-014 的「升级工具链需新 ADR」纪律由本篇满足；ADR-014 正文不改。
