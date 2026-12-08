-- CONTENT 域占位查询（W0 占位：进入 W2-B01 换成真实查询）
-- 作用：保证「每域可生成」——make sqlc 对本域 schema 列表 + 本域 queries 目录必须成功。
-- 约束：只查本域 schema 表（ADR-019）；除 OJD 读模型作业外禁止出现其他业务域 schema 的 SELECT。
-- name: PingContent :one
SELECT id FROM content.bulletins LIMIT 1;
