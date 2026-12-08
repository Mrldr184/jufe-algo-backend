-- ADM 域查询（W1-B25：audit.Writer / config.Reader 的最小实现）
--
-- 约束（G1 / ADR-019）：本条目 schema 只有 db/schema/ops.sql，因此这里只能出现
-- ops.*；任何跨域读写都会在 sqlc 生成期失败（主门禁）。

-- name: InsertOperationLog :one
INSERT INTO ops.operation_logs (
    id,
    actor_id,
    actor_name,
    actor_role,
    action,
    target_type,
    target_id,
    detail,
    request_id
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9
)
RETURNING id;

-- name: GetSystemConfig :one
SELECT key, value
FROM ops.system_configs
WHERE key = $1;
