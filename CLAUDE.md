# CLAUDE.md

这个仓库给 AI 看的完整说明都在 [AGENTS.md](./AGENTS.md)，**一切以那边为准**。这里只留 5 句最关键的提醒，免得两份文档写重了对不上：

- 动代码前先读 [AGENTS.md](./AGENTS.md)，重点看「分层铁律」「已知坑」「协作红线」。
- 分支：GitHub Flow —— `main` 是发布分支，开发从 `main` 拉 `dev/<主题>`，完成后提 PR（squash）合回 `main`；不得直接提交或推送 `main`。
- 合并前必须 Backend CI 全绿；本地等价入口是 `bash scripts/ci-local.sh`（Windows 无 bash 时以 CI 为准）。
- 上线只许走仓库里的发布脚本，别在服务器上手改 Nginx / systemd / 配置文件。
- 文档只写当前状态；计划、进度与踩坑不进仓库。
