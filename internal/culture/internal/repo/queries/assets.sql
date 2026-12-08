-- CUL 图片资源（culture.assets）。文件落盘由 service 负责；本表只存元数据。
-- 语义来源：07 §3.8、08 §2.13 #4。

-- name: CreateAsset :one
INSERT INTO culture.assets (
    id, uploader_id, stored_name, original_name, mime, size_bytes
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(uploader_id)::uuid,
    sqlc.arg(stored_name)::text,
    sqlc.narg(original_name)::text,
    sqlc.arg(mime)::text,
    sqlc.arg(size_bytes)::int
)
RETURNING *;

-- name: GetAssetByID :one
SELECT * FROM culture.assets WHERE id = sqlc.arg(id)::uuid;

-- name: ListAssetsByUploader :many
-- 我的图片资产（发布文章选封面时用）；游标 (created_at, id) 倒序。
SELECT * FROM culture.assets
WHERE uploader_id = sqlc.arg(uploader_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: DeleteAsset :execrows
-- 只删元数据行；磁盘文件由 service 在提交后 best-effort 删除（事务内零文件 IO）。
DELETE FROM culture.assets WHERE id = sqlc.arg(id)::uuid;
