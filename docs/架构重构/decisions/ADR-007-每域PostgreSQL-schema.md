# ADR-007 · 每个限界上下文一个 PostgreSQL schema

> 状态：Accepted　日期：2026-12-07

## 背景

- 模块边界需要物理可检查；单 schema 靠约定与 CI 容易腐化。
- PostgreSQL schema 提供命名空间与权限边界，sqlc 可限定 schema，跨域写可直接审查。

## 决定

- schema：platform、iam、org、team、oj、ojdata（含读模型表）、task、culture、content、export、ops、river。
- 每域只写自己的 schema；跨域强一致事务通过 context 传递 pgx.Tx，由用例编排；OJD 的读模型派生作业只读 ojdata/iam/org/team。
- CI 断言：非 owner 域不得出现目标 schema 的写 SQL（INSERT/UPDATE/DELETE），跨域读只能出现在 OJD 读模型作业/明确 allowlist。

## 后果

- 迁移单目录全局递增编号（单 goose 版本表），文件内建 schema/表名带 schema 限定；本地/测试可整库重建。
- 查询需带 schema 限定，sqlc 生成代码稍长但边界清晰。

## 修订（2026-12-07）

- 「明确 allowlist」由 **ADR-019** 定义：不建跨域 v_* 只读视图（本域读模型视图见 ADR-029）；仅 OJD 的读模型派生作业可直读 iam.users / org.memberships / team.team_members / ojdata.*；其余跨域读必须经 owner 域 app Reader。
- G1 扩展为「非 owner 不得写 + 跨 schema SELECT 仅白名单/Reader」；CI 由 boundary test + 分域 sqlc（codegen 期）双层检查。
- 07 §2 的「主要只读消费者」列同步标注为「经 app Reader」；ojdata 行标注可直读。
