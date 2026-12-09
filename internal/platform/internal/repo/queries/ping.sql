-- PLATFORM 生成链哨兵查询（不是业务查询）。
-- 说明：platform 域当前没有业务查询；sqlc 要求每个域条目至少一条查询（空 queries
-- 目录会报 no queries contained in paths），arch 门禁（test/arch G1）又要求
-- 11 个域条目齐全，故保留这条最小查询作为哨兵，待本域出现真实查询后删除。
-- 约束：只查本域 schema（platform.sessions），无跨域读。
-- name: PingPlatform :one
SELECT expiry FROM platform.sessions LIMIT 1;
