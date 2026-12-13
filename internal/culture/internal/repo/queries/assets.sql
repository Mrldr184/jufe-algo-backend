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

-- name: CountAssetRefs :one
-- 引用计数：同一 asset 可能被多篇文章的封面、或多条荣誉的证书复用（上传只校验归属，不校验唯一性）。
-- 只有计数为 0 才允许删行 + 删文件（08 §2.13-4）。
SELECT (SELECT count(*) FROM culture.articles WHERE cover_asset_id = sqlc.arg(id)::uuid)
     + (SELECT count(*) FROM culture.honors WHERE certificate_asset_id = sqlc.arg(id)::uuid) AS refs;

-- name: DeleteAsset :execrows
-- 只删元数据行；磁盘文件由 service 在提交后 best-effort 删除（事务内零文件 IO）。
DELETE FROM culture.assets WHERE id = sqlc.arg(id)::uuid;

-- name: ListOrphanAssetsForUpdate :many
-- 孤儿候选（08 §2.13-4 周期清理）：没有任何文章封面或荣誉证书引用，且上传时间早于宽限期
-- （宽限期保证「刚上传还没写进文章」的图不会被误删）。FOR UPDATE 锁住候选行，
-- 调用方在同一事务内复查引用后再删；单批上限由调用方给。
SELECT * FROM culture.assets a
WHERE a.created_at < sqlc.arg(created_before)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM culture.articles ar WHERE ar.cover_asset_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM culture.honors h WHERE h.certificate_asset_id = a.id)
ORDER BY a.created_at, a.id
LIMIT sqlc.arg(batch_size)::int
FOR UPDATE;

-- name: DeleteOrphanAsset :execrows
-- 删行前在同一事务内再判一次引用（行已锁）：任一引用存在则影响 0 行，绝不误删。
-- 注意：文章行含 ARCHIVED 历史行，同样是引用，同样阻止删除。
DELETE FROM culture.assets
WHERE id = sqlc.arg(id)::uuid
  AND NOT EXISTS (SELECT 1 FROM culture.articles ar WHERE ar.cover_asset_id = culture.assets.id)
  AND NOT EXISTS (SELECT 1 FROM culture.honors h WHERE h.certificate_asset_id = culture.assets.id);
