-- CNT 公告（content.bulletins）。正文统一 Markdown（content_md NOT NULL，只存源）。
-- 语义来源：07 §3.9、08 §2.14 #1。
-- 游标：is_pinned DESC, created_at DESC, id DESC；before_id 为空即首屏
-- （此时 before_pinned 传 false 即可，不参与比较）。

-- name: CreateBulletin :one
INSERT INTO content.bulletins (
    id, title, content_md, is_pinned, author_id, author_name
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(title)::text,
    sqlc.arg(content_md)::text,
    sqlc.arg(is_pinned)::boolean,
    sqlc.arg(author_id)::uuid,
    sqlc.arg(author_name)::text
)
RETURNING *;

-- name: GetBulletin :one
SELECT * FROM content.bulletins WHERE id = sqlc.arg(id)::uuid;

-- name: ListBulletins :many
SELECT * FROM content.bulletins
WHERE (sqlc.narg(before_id)::uuid IS NULL
       OR (is_pinned, created_at, id) < (
            sqlc.arg(before_pinned)::boolean,
            sqlc.narg(before_created_at)::timestamptz,
            sqlc.narg(before_id)::uuid))
ORDER BY is_pinned DESC, created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: UpdateBulletin :one
UPDATE content.bulletins
SET title = sqlc.arg(title)::text,
    content_md = sqlc.arg(content_md)::text,
    is_pinned = sqlc.arg(is_pinned)::boolean,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: DeleteBulletin :execrows
DELETE FROM content.bulletins WHERE id = sqlc.arg(id)::uuid;