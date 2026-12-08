-- CUL 文章收藏（culture.favorites，PK(article_id,user_id)）。
-- 与 likes 同口径：toggle 幂等，计数由 service 在事务内 ±1。
-- 语义来源：08 §2.13 #3。

-- name: AddFavorite :execrows
INSERT INTO culture.favorites (article_id, user_id)
VALUES (sqlc.arg(article_id)::uuid, sqlc.arg(user_id)::uuid)
ON CONFLICT (article_id, user_id) DO NOTHING;

-- name: RemoveFavorite :execrows
DELETE FROM culture.favorites
WHERE article_id = sqlc.arg(article_id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid;

-- name: GetFavoriteExists :one
SELECT EXISTS (
    SELECT 1 FROM culture.favorites
    WHERE article_id = sqlc.arg(article_id)::uuid
      AND user_id = sqlc.arg(user_id)::uuid
);

-- name: DeleteFavoritesByUser :execrows
-- 删号 CUL Purger：只删收藏行（08 §2.18）。
DELETE FROM culture.favorites WHERE user_id = sqlc.arg(user_id)::uuid;
