# CLAUDE.md

这个仓库给 AI 看的完整说明都在 [AGENTS.md](./AGENTS.md)，**一切以那边为准**。这里只留 4 句最关键的提醒，免得两份文档写重了对不上：

- 动代码前先看 [AGENTS.md](./AGENTS.md) 里的「协作和发版的 3 条死规矩」
- 上线只许走 `deploy/scripts/deploy-release.sh`，别在服务器上直接改脚本、Nginx 或配置文件
- 能不能合并看 GitHub 上 `Backend CI` 有没有全绿，别凭感觉判断
- 合并完顺手确认远端只剩 `main`：`git ls-remote --heads origin`
