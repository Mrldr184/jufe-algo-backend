-- CUL 文章点赞（culture.likes，PK(article_id,user_id)）。
-- toggle 幂等：Add 用 ON CONFLICT DO NOTHING，Remove 按影响行数判断是否真的取消；
-- 计数 ±1 只在影响行数为 1 时由 service 调用 articles.sql 的 Inc/Dec。
-- 语义来源：08 §2.13 #3。

-- name: AddLike :execrows
INSERT INTO culture.likes (article_id, user_id)
VALUES (sqlc.arg(article_id)::uuid, sqlc.arg(user_id)::uuid)
ON CONFLICT (article_id, user_id) DO NOTHING;

-- name: RemoveLike :execrows
DELETE FROM culture.likes
WHERE article_id = sqlc.arg(article_id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid;

-- name: GetLikeExists :one
SELECT EXISTS (
    SELECT 1 FROM culture.likes
    WHERE article_id = sqlc.arg(article_id)::uuid
      AND user_id = sqlc.arg(user_id)::uuid
);

-- name: DeleteLikesByUser :execrows
-- 删号 CUL Purger：只删点赞行，文章保留 author_name 快照（08 §2.18）。
DELETE FROM culture.likes WHERE user_id = sqlc.arg(user_id)::uuid;
