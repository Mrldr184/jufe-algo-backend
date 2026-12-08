-- ORG 归属投影（W2-09/W2-12/W2-14）：org.memberships 唯一写者 ORG。
-- 一个用户一行；admin/elective 两列分别对应两类班级。

-- name: GetMembership :one
SELECT * FROM org.memberships WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: UpsertAdminMembership :exec
-- ADMIN 名单行：只改 admin_class_id，保留 elective（两列互不影响）。
INSERT INTO org.memberships (user_id, admin_class_id, source_batch_id, updated_at)
VALUES (sqlc.arg(user_id)::uuid, sqlc.arg(class_id)::uuid, sqlc.arg(batch_id)::uuid, now())
ON CONFLICT (user_id) DO UPDATE
SET admin_class_id = EXCLUDED.admin_class_id,
    source_batch_id = EXCLUDED.source_batch_id,
    updated_at = now();

-- name: UpsertElectiveMembership :exec
INSERT INTO org.memberships (user_id, elective_class_id, source_batch_id, updated_at)
VALUES (sqlc.arg(user_id)::uuid, sqlc.arg(class_id)::uuid, sqlc.arg(batch_id)::uuid, now())
ON CONFLICT (user_id) DO UPDATE
SET elective_class_id = EXCLUDED.elective_class_id,
    source_batch_id = EXCLUDED.source_batch_id,
    updated_at = now();

-- name: MoveAdminMemberships :execrows
UPDATE org.memberships
SET admin_class_id = sqlc.arg(target_class_id)::uuid,
    updated_at = now()
WHERE admin_class_id = sqlc.arg(source_class_id)::uuid;

-- name: MoveElectiveMemberships :execrows
UPDATE org.memberships
SET elective_class_id = sqlc.arg(target_class_id)::uuid,
    updated_at = now()
WHERE elective_class_id = sqlc.arg(source_class_id)::uuid;

-- name: DeleteMembership :exec
DELETE FROM org.memberships WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: ListMembersByAdminClass :many
SELECT user_id FROM org.memberships
WHERE admin_class_id = sqlc.arg(class_id)::uuid
ORDER BY user_id;

-- name: ListMembersByElectiveClass :many
SELECT user_id FROM org.memberships
WHERE elective_class_id = sqlc.arg(class_id)::uuid
ORDER BY user_id;

-- name: ListMemberships :many
-- W2-14 Reader：ListRankingSnapshot 的组织部分一次取全量（500 用户规模）。
SELECT * FROM org.memberships ORDER BY user_id;
