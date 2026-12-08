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
