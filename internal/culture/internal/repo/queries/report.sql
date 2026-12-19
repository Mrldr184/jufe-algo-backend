-- 周期报告：CULTURE 只读本域文章/互动/荣誉聚合。
-- name: ReportCultureCounts :one
SELECT
    (SELECT count(*) FROM culture.articles a WHERE a.status = 'PUBLISHED' AND a.published_at >= sqlc.arg(from_at)::timestamptz AND a.published_at < sqlc.arg(to_at)::timestamptz)::bigint AS articles_published,
    (SELECT count(*) FROM culture.articles a WHERE a.created_at >= sqlc.arg(from_at)::timestamptz AND a.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS articles_created,
    (SELECT count(*) FROM culture.likes l WHERE l.created_at >= sqlc.arg(from_at)::timestamptz AND l.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS likes_added,
    (SELECT count(*) FROM culture.favorites f WHERE f.created_at >= sqlc.arg(from_at)::timestamptz AND f.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS favorites_added;

-- name: ReportCultureCategories :many
SELECT a.category, count(*)::bigint AS value
FROM culture.articles a
WHERE a.status = 'PUBLISHED' AND a.published_at >= sqlc.arg(from_at)::timestamptz AND a.published_at < sqlc.arg(to_at)::timestamptz
GROUP BY a.category;

-- name: ReportCultureTopArticles :many
SELECT a.title, a.category, a.view_count::bigint AS views, a.like_count::bigint AS likes, a.favorite_count::bigint AS favorites
FROM culture.articles a
WHERE a.status = 'PUBLISHED' AND a.published_at >= sqlc.arg(from_at)::timestamptz AND a.published_at < sqlc.arg(to_at)::timestamptz
ORDER BY a.view_count DESC, a.published_at DESC, a.id ASC
LIMIT 5;

-- name: ReportCultureHonors :many
SELECT h.contest_name, h.award_level, to_char(h.awarded_on, 'YYYY-MM-DD')::text AS awarded_on
FROM culture.honors h
WHERE h.awarded_on >= sqlc.arg(lower_date)::text::date AND h.awarded_on <= sqlc.arg(upper_date)::text::date
ORDER BY h.awarded_on DESC, h.contest_name ASC, h.id ASC;
