-- OJI 同步水位（08 §2.11-8）：全站最近一次「成功同步」时间。
-- 用途：TASK 任务页的「数据同步至」显示位；只读聚合，不参与同步状态机。
-- 约束：只查本域 schema oj.sync_states（ADR-019），不写、不锁行。
-- 说明：sqlc 无法推断 max() 聚合的类型，生成 interface{}（实测：加 ::timestamptz 强转
-- 会让空表返回 NULL 扫进 time.Time 而报错）；仓库层用 time.Time 类型断言归一。
-- name: GlobalLastSuccessAt :one
SELECT max(last_success_at) AS last_success_at FROM oj.sync_states;
