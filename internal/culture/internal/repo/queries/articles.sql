-- CUL 文化文章查询（culture.articles）。schema 只有 db/schema/culture.sql（ADR-007 分域门禁）。
--
-- 语义来源：07 §3.8、08 §2.13 / §3（culture_article 状态机）。
-- 约定：
--   · 已发布列表游标 (pinned, published_at, id)；published_at 可空，排序键用
--     COALESCE(published_at, created_at) 兜底，返回行里额外带 sort_at 供游标复用。
--   · staff 列表 / 我的文章游标 (created_at, id)，不受 published_at 为空影响。
--   · HONOR 只是荣誉墙长文载体，普通文章列表不返回（08 §2.13 #7）。
--   · 计数列（view/like/favorite）增减不 bump updated_at：updated_at 只代表内容/状态变更。

-- name: CreateArticle :one
-- 插入全业务字段；status='PUBLISHED'（staff 直接发布）时 published_at 缺省取库内 now()，
-- 其余状态（DRAFT/PENDING）由调用方按需传 published_at（通常 NULL）。
INSERT INTO culture.articles (
    id, category, status, title, summary, content_md, cover_asset_id,
    author_id, author_name, pinned, published_at, reviewer_id, reject_reason, tags
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(category)::text,
    sqlc.arg(status)::text,
    sqlc.arg(title)::text,
    sqlc.narg(summary)::text,
    sqlc.narg(content_md)::text,
    sqlc.narg(cover_asset_id)::uuid,
    sqlc.arg(author_id)::uuid,
    sqlc.arg(author_name)::text,
    sqlc.arg(pinned)::boolean,
    CASE
        WHEN sqlc.arg(status)::text = 'PUBLISHED'
            THEN COALESCE(sqlc.narg(published_at)::timestamptz, now())
        ELSE sqlc.narg(published_at)::timestamptz
    END,
    sqlc.narg(reviewer_id)::uuid,
    sqlc.narg(reject_reason)::text,
    COALESCE(sqlc.arg(tags)::text[], '{}'::text[])
)
RETURNING *;

-- name: GetArticleByID :one
SELECT * FROM culture.articles WHERE id = sqlc.arg(id)::uuid;

-- name: GetArticleForUpdate :one
-- 审核/归档/互动事务内锁文章行，锁内重读状态再改（08 §2.13 #2/#3）。
SELECT * FROM culture.articles WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: ListPublishedArticles :many
-- 学生/访客视角：仅 PUBLISHED，置顶优先，再按发布时间倒序。
-- category 为空表示不限（HONOR 恒排除）；游标三元组 (pinned, sort_at, id)，before_id 为空即首屏
-- （此时 before_pinned 传 false 即可，不参与比较）。
-- sort_at = COALESCE(published_at, created_at)，保证 published_at 为历史脏数据时仍可翻页。
WITH published AS (
    SELECT a.*, COALESCE(a.published_at, a.created_at) AS sort_at
    FROM culture.articles a
    WHERE a.status = 'PUBLISHED'
      AND a.category <> 'HONOR'
      AND (sqlc.narg(category)::text IS NULL OR a.category = sqlc.narg(category)::text)
      AND (sqlc.narg(pinned)::boolean IS NULL OR a.pinned = sqlc.narg(pinned)::boolean)
)
SELECT * FROM published
WHERE (sqlc.narg(before_id)::uuid IS NULL
       OR (pinned, sort_at, id) < (
            sqlc.arg(before_pinned)::boolean,
            sqlc.narg(before_sort_at)::timestamptz,
            sqlc.narg(before_id)::uuid))
ORDER BY pinned DESC, sort_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: ListArticlesForStaff :many
-- staff 列表/待审列表：status/category 可选过滤，按创建时间倒序（游标 created_at,id）。
SELECT * FROM culture.articles
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(category)::text IS NULL OR category = sqlc.narg(category)::text)
  AND (sqlc.narg(pinned)::boolean IS NULL OR pinned = sqlc.narg(pinned)::boolean)
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: ListArticlesByAuthor :many
-- 我的文章：作者的全部状态，按创建时间倒序（游标 created_at,id）。
SELECT * FROM culture.articles
WHERE author_id = sqlc.arg(author_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: UpdateArticleContent :one
-- 作者编辑正文：学生编辑已发布/被驳回文章重新进入 PENDING 复核并清置顶（08 §2.13 #1）。
-- published_at 置 NULL（Lead 裁决）：卡片不再携带旧发布时间，重新发布时由
-- UpdateArticleStatus 重写 published_at。
UPDATE culture.articles
SET title = sqlc.arg(title)::text,
    summary = sqlc.narg(summary)::text,
    content_md = sqlc.narg(content_md)::text,
    cover_asset_id = sqlc.narg(cover_asset_id)::uuid,
    tags = COALESCE(sqlc.arg(tags)::text[], '{}'::text[]),
    status = 'PENDING',
    pinned = false,
    published_at = NULL,
    reject_reason = NULL,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: UpdateArticleStatus :one
-- 审核/发布状态迁移。status='PUBLISHED' 时 published_at 缺省取库内 now()；
-- 驳回（REJECTED）由调用方传 published_at=NULL 并写 reject_reason。
UPDATE culture.articles
SET status = sqlc.arg(status)::text,
    reviewer_id = sqlc.narg(reviewer_id)::uuid,
    reject_reason = sqlc.narg(reject_reason)::text,
    published_at = CASE
        WHEN sqlc.arg(status)::text = 'PUBLISHED'
            THEN COALESCE(sqlc.narg(published_at)::timestamptz, now())
        ELSE sqlc.narg(published_at)::timestamptz
    END,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: SetArticlePinned :one
-- 置顶/取消置顶；≤3 的额度由 service 在 advisory lock 内用 CountPinnedPublished 校验。
UPDATE culture.articles
SET pinned = sqlc.arg(pinned)::boolean,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: LockCulturePin :exec
-- 置顶额度检查的跨事务互斥锁（08 §2.13 #2：advisory lock + 计数）。
-- 事务结束自动释放；key 固定 hashtext('culture.pin')，全库唯一命名空间。
SELECT pg_advisory_xact_lock(hashtext('culture.pin'));

-- name: CountPinnedPublished :one
SELECT count(*) FROM culture.articles
WHERE pinned = true AND status = 'PUBLISHED';

-- name: ArchiveArticle :execrows
-- 归档不物理删除；幂等（已归档再归档返回 0 行）。
UPDATE culture.articles
SET status = 'ARCHIVED',
    pinned = false,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND status <> 'ARCHIVED';

-- name: CountArticlesByStatus :one
-- 后台待办红点：culture/badge 的待审数等。
SELECT count(*) FROM culture.articles WHERE status = sqlc.arg(status)::text;

-- name: IncArticleView :execrows
UPDATE culture.articles SET view_count = view_count + 1 WHERE id = sqlc.arg(id)::uuid;

-- name: IncArticleLike :execrows
UPDATE culture.articles SET like_count = like_count + 1 WHERE id = sqlc.arg(id)::uuid;

-- name: DecArticleLike :execrows
-- 取消点赞：GREATEST 保证计数不为负（08 §2.13 #3）。
UPDATE culture.articles SET like_count = GREATEST(like_count - 1, 0) WHERE id = sqlc.arg(id)::uuid;

-- name: IncArticleFavorite :execrows
UPDATE culture.articles SET favorite_count = favorite_count + 1 WHERE id = sqlc.arg(id)::uuid;

-- name: DecArticleFavorite :execrows
UPDATE culture.articles SET favorite_count = GREATEST(favorite_count - 1, 0) WHERE id = sqlc.arg(id)::uuid;

-- name: ListFavoriteArticles :many
-- 我的收藏：文章全字段 + 收藏时间，游标 (favorites.created_at, article_id)。
SELECT a.*, f.created_at AS favorited_at
FROM culture.favorites f
JOIN culture.articles a ON a.id = f.article_id
WHERE f.user_id = sqlc.arg(user_id)::uuid
  AND (sqlc.narg(before_article_id)::uuid IS NULL
       OR (f.created_at, a.id) < (
            sqlc.narg(before_favorited_at)::timestamptz,
            sqlc.narg(before_article_id)::uuid))
ORDER BY f.created_at DESC, a.id DESC
LIMIT sqlc.arg(page_size)::int;