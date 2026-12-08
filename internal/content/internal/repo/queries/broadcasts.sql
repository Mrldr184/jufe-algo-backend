-- CNT 群发（content.broadcasts / broadcast_deliveries）。
-- 语义来源：07 §3.9、08 §2.14 #3。
--   · 收件人列表由 service 经 IAM Reader 取 ACTIVE 用户，再一次性 unnest 写 deliveries；
--     SQL 不做跨域 JOIN（G1 门禁）。
--   · 已读只写本人的 delivery 行。

-- name: CreateBroadcast :one
INSERT INTO content.broadcasts (
    id, author_id, author_name, title, body
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(author_id)::uuid,
    sqlc.arg(author_name)::text,
    sqlc.arg(title)::text,
    sqlc.arg(body)::text
)
RETURNING *;

-- name: CreateBroadcastDeliveries :execrows
-- 一次写全部收件人；ON CONFLICT 让 River 重试幂等，返回本次新写入的条数。
INSERT INTO content.broadcast_deliveries (broadcast_id, user_id)
SELECT sqlc.arg(broadcast_id)::uuid, recipient.user_id
FROM unnest(sqlc.arg(user_ids)::uuid[]) AS recipient(user_id)
ON CONFLICT (broadcast_id, user_id) DO NOTHING;

-- name: ListMyBroadcastMessages :many
-- 消息中心的群发：我收到的群发 + 我的已读时间，游标 broadcasts.created_at,id。
SELECT b.id,
       b.author_id,
       b.author_name,
       b.title,
       b.body,
       b.created_at,
       d.read_at
FROM content.broadcast_deliveries d
JOIN content.broadcasts b ON b.id = d.broadcast_id
WHERE d.user_id = sqlc.arg(user_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (b.created_at, b.id) < (
            sqlc.narg(before_created_at)::timestamptz,
            sqlc.narg(before_id)::uuid))
ORDER BY b.created_at DESC, b.id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: MarkBroadcastDeliveryRead :execrows
-- 限本人：只能改自己的 delivery 行；已读再点返回 0 行。
UPDATE content.broadcast_deliveries
SET read_at = now()
WHERE broadcast_id = sqlc.arg(broadcast_id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid
  AND read_at IS NULL;

-- name: CountUnreadBroadcasts :one
SELECT count(*) FROM content.broadcast_deliveries
WHERE user_id = sqlc.arg(user_id)::uuid
  AND read_at IS NULL;

-- name: ListSentBroadcasts :many
-- staff 查看已发群发；author_id 为空表示不限（管理员视角），否则只看自己发的。
-- 游标 created_at DESC, id DESC。
SELECT * FROM content.broadcasts
WHERE (sqlc.narg(author_id)::uuid IS NULL OR author_id = sqlc.narg(author_id)::uuid)
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: DeleteBroadcastDeliveriesByUser :execrows
-- 删号 CNT Purger：删除该用户收到的群发投递行（broadcasts 本身保留）（08 §2.18）。
DELETE FROM content.broadcast_deliveries WHERE user_id = sqlc.arg(user_id)::uuid;
