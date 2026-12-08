-- CNT 私信会话（content.conversations）。
-- 语义来源：07 §3.9、08 §2.14 #2。
--   · 唯一 pair：user_a_id < user_b_id（DB CHECK），调用方先归一顺序。
--   · 列表游标按 sort_at = COALESCE(last_message_at, created_at) 倒序，避免 NULL 破坏 keyset。

-- name: GetConversationByPair :one
SELECT * FROM content.conversations
WHERE user_a_id = sqlc.arg(user_a_id)::uuid
  AND user_b_id = sqlc.arg(user_b_id)::uuid;

-- name: GetOrCreatePair :one
-- 单语句幂等取/建会话。用 ON CONFLICT DO UPDATE（同值回写）而不是 DO NOTHING + 回读：
-- 后者的两条分支共享同一语句快照，并发事务刚提交的冲突行可能不可见，会返回 0 行。
-- 代价是每次调用产生一个同值行版本；会话创建只在发消息低热路径发生，可接受。
INSERT INTO content.conversations (id, user_a_id, user_b_id)
VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(user_a_id)::uuid,
    sqlc.arg(user_b_id)::uuid
)
ON CONFLICT (user_a_id, user_b_id) DO UPDATE
SET user_a_id = EXCLUDED.user_a_id
RETURNING *;

-- name: GetConversation :one
SELECT * FROM content.conversations WHERE id = sqlc.arg(id)::uuid;

-- name: GetConversationForUpdate :one
-- 发消息/清未读事务内锁会话行，串行化 last_message_at 推进。
SELECT * FROM content.conversations WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: ListConversationsByUser :many
-- 我的会话：对方 id（peer_id）、最后消息时间、该会话内我未读条数。
-- 返回行自带 sort_at（= COALESCE(last_message_at, created_at)）作为游标键：
-- 下一页传 BeforeSortAt=行.sort_at、BeforeID=行.id 即可，避免调用方自己处理 NULL。
WITH conv AS (
    SELECT c.id,
           c.created_at,
           c.last_message_at,
           COALESCE(c.last_message_at, c.created_at) AS sort_at,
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
SELECT id, peer_id, last_message_at, created_at, sort_at, unread_count
FROM conv
WHERE (sqlc.narg(before_id)::uuid IS NULL
       OR (sort_at, id) < (sqlc.narg(before_sort_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY sort_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: TouchConversation :exec
-- 发消息后推进 last_message_at（与 CreateMessage 同事务）。
UPDATE content.conversations
SET last_message_at = now()
WHERE id = sqlc.arg(id)::uuid;

-- name: DeleteConversationsByUser :execrows
-- 删号 CNT Purger：删除该用户参与的全部会话，messages 靠 FK CASCADE 一并删除（08 §2.18）。
DELETE FROM content.conversations
WHERE user_a_id = sqlc.arg(user_id)::uuid
   OR user_b_id = sqlc.arg(user_id)::uuid;