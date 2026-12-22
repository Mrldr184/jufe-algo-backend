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

-- ── W5 ADM 后台查询（operation_logs 列表 / system_configs 写入）────────────────
-- 约束不变：本条目 schema 只有 db/schema/ops.sql，只能出现 ops.*。

-- name: ListOperationLogs :many
-- 后台审计列表：actor/action/target_type/时间区间均可选过滤；
-- actor_id 是精确 UUID 过滤；actor_ids 是姓名/用户名关键词解析出的候选集合，两者同时给出取交集。
-- 游标 (created_at DESC, id DESC)，不用 OFFSET。时间区间为半开 [from_at, to_at)。
SELECT * FROM ops.operation_logs
WHERE (sqlc.narg(actor_id)::uuid IS NULL OR actor_id = sqlc.narg(actor_id)::uuid)
  AND (sqlc.narg(actor_ids)::uuid[] IS NULL OR actor_id = ANY(sqlc.narg(actor_ids)::uuid[]))
  AND (sqlc.narg(action)::text IS NULL OR action = sqlc.narg(action)::text)
  AND (sqlc.narg(target_type)::text IS NULL OR target_type = sqlc.narg(target_type)::text)
  AND (sqlc.narg(target_id)::text IS NULL OR target_id = sqlc.narg(target_id)::text)
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: UpsertSystemConfig :one
-- 后台配置写入；updated_at 一律库内 now()。value 必须是合法 JSON 对象（调用方校验）。
INSERT INTO ops.system_configs (key, value, updated_by, updated_at)
VALUES (
    sqlc.arg(key)::text,
    sqlc.arg(value)::jsonb,
    sqlc.narg(updated_by)::uuid,
    now()
)
ON CONFLICT (key) DO UPDATE
SET value = EXCLUDED.value,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING *;

-- name: ListSystemConfigKeys :many
-- 后台配置页列表：只返回 key 与最后修改审计字段（value 由单个 GetSystemConfig 读取后脱敏展示）。
SELECT key, updated_by, updated_at
FROM ops.system_configs
ORDER BY key ASC;

-- name: GetSystemConfigRecord :one
-- 后台单个配置读取：与 GetSystemConfig（configreader 只关心 value）不同，
-- 这里返回完整行，契约 GET /api/system-configs/{key} 需要 updated_at/updated_by。
SELECT key, value, updated_by, updated_at
FROM ops.system_configs
WHERE key = $1;
