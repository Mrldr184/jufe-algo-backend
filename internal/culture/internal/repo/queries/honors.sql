-- CUL 荣誉墙（culture.honors）。成员展示名由 service 经 IAM Reader 批量补全，
-- 本表只存成员 uuid[]（08 §2.13 #5）。
-- 语义来源：07 §3.8、08 §2.13。
-- 游标：awarded_on DESC NULLS LAST, id DESC。awarded_on 可空，游标用「(date,id) 对」或
-- 「仅 id」两段形态：首屏两者都空；进入 NULL 区后只传 before_id。

-- name: CreateHonor :one
INSERT INTO culture.honors (
    id, contest_name, award_level, member_user_ids, awarded_on,
    certificate_asset_id, article_id, link, created_by
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(contest_name)::text,
    sqlc.arg(award_level)::text,
    COALESCE(sqlc.arg(member_user_ids)::uuid[], '{}'::uuid[]),
    sqlc.narg(awarded_on)::date,
    sqlc.narg(certificate_asset_id)::uuid,
    sqlc.narg(article_id)::uuid,
    sqlc.narg(link)::text,
    sqlc.arg(created_by)::uuid
)
RETURNING *;

-- name: GetHonor :one
SELECT * FROM culture.honors WHERE id = sqlc.arg(id)::uuid;

-- name: ListHonors :many
SELECT * FROM culture.honors
WHERE (
    -- 首屏：无游标
    (sqlc.narg(before_awarded_on)::date IS NULL AND sqlc.narg(before_id)::uuid IS NULL)
    -- 非 NULL 日期区：日期更早，或同日期下 id 更小；NULL 日期行排在所有日期之后，全部命中
    OR (
        sqlc.narg(before_awarded_on)::date IS NOT NULL
        AND (
            awarded_on IS NULL
            OR awarded_on < sqlc.narg(before_awarded_on)::date
            OR (awarded_on = sqlc.narg(before_awarded_on)::date
                AND id < sqlc.narg(before_id)::uuid)
        )
    )
    -- NULL 日期区：只按 id 继续翻页
    OR (
        sqlc.narg(before_awarded_on)::date IS NULL
        AND sqlc.narg(before_id)::uuid IS NOT NULL
        AND awarded_on IS NULL
        AND id < sqlc.narg(before_id)::uuid
    )
)
ORDER BY awarded_on DESC NULLS LAST, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: UpdateHonor :one
UPDATE culture.honors
SET contest_name = sqlc.arg(contest_name)::text,
    award_level = sqlc.arg(award_level)::text,
    member_user_ids = COALESCE(sqlc.arg(member_user_ids)::uuid[], '{}'::uuid[]),
    awarded_on = sqlc.narg(awarded_on)::date,
    certificate_asset_id = sqlc.narg(certificate_asset_id)::uuid,
    article_id = sqlc.narg(article_id)::uuid,
    link = sqlc.narg(link)::text,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: DeleteHonor :execrows
DELETE FROM culture.honors WHERE id = sqlc.arg(id)::uuid;

-- name: ClearHonorArticleRef :execrows
-- 文章归档后解绑荣誉条目（逻辑引用、无 FK；08 §2.13 #6）。
UPDATE culture.honors
SET article_id = NULL, updated_at = now()
WHERE article_id = sqlc.arg(article_id)::uuid;
