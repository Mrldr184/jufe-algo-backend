-- CNT 私信消息（content.messages）。
-- 语义来源：07 §3.9、08 §2.14 #2。消息只允许双方读写，权限由 service 经
-- GetConversation 校验；SQL 只按 conversation_id 过滤。
-- 游标：created_at DESC, id DESC。

-- name: CreateMessage :one
INSERT INTO content.messages (
    id, conversation_id, sender_id, receiver_id, body
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(conversation_id)::uuid,
    sqlc.arg(sender_id)::uuid,
    sqlc.arg(receiver_id)::uuid,
    sqlc.arg(body)::text
)
RETURNING *;

-- name: ListMessagesByConversation :many
SELECT * FROM content.messages
WHERE conversation_id = sqlc.arg(conversation_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: MarkConversationRead :execrows
-- 打开会话即把「该会话内我收到的未读」全部置已读；返回本次置读条数。
UPDATE content.messages
SET read_at = now()
WHERE conversation_id = sqlc.arg(conversation_id)::uuid
  AND receiver_id = sqlc.arg(receiver_id)::uuid
  AND read_at IS NULL;

-- name: CountUnreadMessages :one
-- 消息中心红点：我收到的全部未读私信数。
SELECT count(*) FROM content.messages
WHERE receiver_id = sqlc.arg(receiver_id)::uuid
  AND read_at IS NULL;
