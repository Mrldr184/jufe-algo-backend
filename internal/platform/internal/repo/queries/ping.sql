-- PLATFORM 域占位查询（W0-03 生成链验证用；W1-B01 进入真实实现换成会话/幂等查询）
-- 作用：保证「每域可生成」——make sqlc 对本域 schema 列表 + 本域 queries 目录必须成功。
-- 约束：只查本域 schema（platform.sessions / platform.idempotency_keys），无跨域读。
-- name: PingPlatform :one
SELECT expiry FROM platform.sessions LIMIT 1;
