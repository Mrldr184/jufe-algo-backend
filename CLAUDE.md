# CLAUDE.md

本仓库对 AI 助手的说明已统一到 [AGENTS.md](./AGENTS.md)，**请以该文件为准**。
本文件只保留 Claude Code 特有的提示，避免与 AGENTS.md 重复维护而漂移。

## Claude Code 使用提示

- 改动前先读 `AGENTS.md` 的「协作与发布约定」
- 部署只允许走 `deploy/scripts/deploy-release.sh`，不要手工改服务器上的脚本或 nginx/配置
- 判断是否可合并以 GitHub 上 `Backend CI` 的结果为准，不要凭本地印象
- 合并后确认远端只剩 `main`：`git ls-remote --heads origin`
