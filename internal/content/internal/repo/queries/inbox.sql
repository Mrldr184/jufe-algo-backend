-- CNT 契约补齐查询（W5）：上游 23 条查询覆盖主路径，下列三条补齐 openapi 明确
-- 要求、上游未包含的读/计数。全部只读 content schema，不做跨域读。
--   1. 会话列表 last_message_preview（会话最后一正文，一次取整页避免 N+1）；
--   2. 会话已读回执的剩余未读数；
--   3. 群发已读回执的原 read_at（重复标记幂等）。

-- name: ListLastMessageBodies :many
-- 会话列表 last_message_preview：一次取整页会话的最后一条消息正文（DISTINCT ON）。
SELECT DISTINCT ON (conversation_id) conversation_id, body
FROM content.messages
WHERE conversation_id = ANY(sqlc.arg(conversation_ids)::uuid[])
ORDER BY conversation_id, created_at DESC, id DESC;

-- name: CountUnreadConversationMessages :one
-- 标记已读回执：操作后该会话中 receiver=me 的剩余未读数。
SELECT count(*) FROM content.messages
WHERE conversation_id = sqlc.arg(conversation_id)::uuid
  AND receiver_id = sqlc.arg(receiver_id)::uuid
  AND read_at IS NULL;

-- name: GetBroadcastDelivery :one
-- 群发已读回执：读我的 delivery 行；重复标记返回原 read_at。
SELECT read_at FROM content.broadcast_deliveries
WHERE broadcast_id = sqlc.arg(broadcast_id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid;
-- name: ListConversationsByUserLastMessageFirst :many
-- 契约排序 last_message_at DESC NULLS LAST, created_at DESC, id DESC
-- （空会话排最后；上游 COALESCE 版本会让新建空会话排最前，故单列此查询）。
WITH conv AS (
    SELECT c.id,
           c.created_at,
           c.last_message_at,
           CAST(CASE
               WHEN c.user_a_id = sqlc.arg(user_id)::uuid THEN c.user_b_id
               ELSE c.user_a_id
           END AS uuid) AS peer_id,
           (SELECT count(*)
              FROM content.messages m
             WHERE m.conversation_id = c.id
               AND m.receiver_id = sqlc.arg(user_id)::uuid
               AND m.read_at IS NULL) AS unread_count
    FROM content.conversations c
    WHERE c.user_a_id = sqlc.arg(user_id)::uuid
       OR c.user_b_id = sqlc.arg(user_id)::uuid
)
SELECT id, peer_id, last_message_at, created_at, unread_count
FROM conv
WHERE (sqlc.narg(before_id)::uuid IS NULL
       OR (sqlc.narg(before_last_message_at)::timestamptz IS NOT NULL
           AND ((last_message_at IS NOT NULL
                 AND (last_message_at, created_at, id) <
                     (sqlc.narg(before_last_message_at)::timestamptz,
                      sqlc.narg(before_created_at)::timestamptz,
                      sqlc.narg(before_id)::uuid))
                OR last_message_at IS NULL))
       OR (sqlc.narg(before_last_message_at)::timestamptz IS NULL
           AND last_message_at IS NULL
           AND (created_at, id) <
               (sqlc.narg(before_created_at)::timestamptz,
                sqlc.narg(before_id)::uuid)))
ORDER BY last_message_at DESC NULLS LAST, created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: ListMyBroadcastMessagesUnreadFirst :many
-- 契约排序 (read_at IS NULL) DESC, broadcasts.created_at DESC, id DESC
-- （未读优先、再按时间倒序；游标键为 (unread, created_at, id)）。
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
       OR ((d.read_at IS NULL), b.created_at, b.id) <
          (sqlc.arg(before_unread)::boolean,
           sqlc.narg(before_created_at)::timestamptz,
           sqlc.narg(before_id)::uuid))
ORDER BY (d.read_at IS NULL) DESC, b.created_at DESC, b.id DESC
LIMIT sqlc.arg(page_size)::int;
