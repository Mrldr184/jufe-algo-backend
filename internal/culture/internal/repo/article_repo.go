package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	culturerepo "jufe-algo/internal/culture/internal/repo/db"
)

// ArticleRepo implements app.ArticleRepo on culture.articles plus the article
// counters (like/favorite totals live on the same row).
type ArticleRepo struct {
	src func(context.Context) culturerepo.DBTX
}

// NewArticleRepo binds the repo to a query source (pool or ambient tx).
func NewArticleRepo(src func(context.Context) culturerepo.DBTX) *ArticleRepo {
	return &ArticleRepo{src: src}
}

func (r *ArticleRepo) q(ctx context.Context) *culturerepo.Queries {
	return culturerepo.New(r.src(ctx))
}

// Create inserts one article row.
func (r *ArticleRepo) Create(ctx context.Context, article domain.Article) (domain.Article, error) {
	id, err := parseUUID(article.ID)
	if err != nil {
		return domain.Article{}, err
	}
	authorID, err := parseUUID(article.AuthorID)
	if err != nil {
		return domain.Article{}, err
	}
	coverID, err := optionalUUID(article.CoverAssetID)
	if err != nil {
		return domain.Article{}, err
	}
	reviewerID, err := optionalUUID(article.ReviewerID)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).CreateArticle(ctx, culturerepo.CreateArticleParams{
		ID: id, Category: article.Category, Status: article.Status, Title: article.Title,
		Summary: textValue(article.Summary), ContentMd: textValue(&article.ContentMD),
		CoverAssetID: coverID, AuthorID: authorID, AuthorName: article.AuthorName,
		Pinned: article.Pinned, PublishedAt: article.PublishedAt,
		ReviewerID: reviewerID, RejectReason: textValue(article.RejectReason), Tags: article.Tags,
	})
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: create article: %w", err)
	}
	return toArticle(row), nil
}

// Get loads an article by id; a missing row becomes domain.NotFound.
func (r *ArticleRepo) Get(ctx context.Context, id string) (domain.Article, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).GetArticleByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Article{}, domain.NotFound("文章不存在。")
	}
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: get article: %w", err)
	}
	return toArticle(row), nil
}

// GetForUpdate locks the article row for the duration of the transaction.
func (r *ArticleRepo) GetForUpdate(ctx context.Context, id string) (domain.Article, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).GetArticleForUpdate(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Article{}, domain.NotFound("文章不存在。")
	}
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: lock article: %w", err)
	}
	return toArticle(row), nil
}

// ListPublished returns PUBLISHED, non-HONOR articles ordered pinned/sort_at/id.
func (r *ArticleRepo) ListPublished(ctx context.Context, filter cultureapp.PublishedFilter) ([]domain.Article, error) {
	params := culturerepo.ListPublishedArticlesParams{
		PageSize: int32(filter.PageSize), BeforePinned: filter.BeforePinned,
		BeforeSortAt: filter.BeforeSortAt, Category: optionalText(filter.Category),
		Pinned: boolValue(filter.Pinned),
	}
	if filter.BeforeID != "" {
		id, err := parseUUID(filter.BeforeID)
		if err != nil {
			return nil, err
		}
		params.BeforeID = &id
	}
	if filter.ViewerID != "" {
		viewer, err := parseUUID(filter.ViewerID)
		if err != nil {
			return nil, err
		}
		params.ViewerID = &viewer
	}
	rows, err := r.q(ctx).ListPublishedArticles(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("culture: list published articles: %w", err)
	}
	out := make([]domain.Article, 0, len(rows))
	for _, row := range rows {
		out = append(out, toPublishedArticle(row))
	}
	return out, nil
}

// ListForStaff returns articles of any status ordered created_at/id descending.
func (r *ArticleRepo) ListForStaff(ctx context.Context, filter cultureapp.StaffFilter) ([]domain.Article, error) {
	params := culturerepo.ListArticlesForStaffParams{
		Status: optionalText(filter.Status), Category: optionalText(filter.Category),
		BeforeCreatedAt: filter.BeforeCreatedAt, PageSize: int32(filter.PageSize),
		Pinned: boolValue(filter.Pinned),
	}
	if filter.BeforeID != "" {
		id, err := parseUUID(filter.BeforeID)
		if err != nil {
			return nil, err
		}
		params.BeforeID = &id
	}
	rows, err := r.q(ctx).ListArticlesForStaff(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("culture: list staff articles: %w", err)
	}
	out := make([]domain.Article, 0, len(rows))
	for _, row := range rows {
		out = append(out, toArticle(row))
	}
	return out, nil
}

// UpdateContent rewrites the editable block and sends the article back to PENDING.
func (r *ArticleRepo) UpdateContent(ctx context.Context, id string, content domain.ArticleContent) (domain.Article, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Article{}, err
	}
	coverID, err := optionalUUID(content.CoverAssetID)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).UpdateArticleContent(ctx, culturerepo.UpdateArticleContentParams{
		Title: content.Title, Summary: textValue(content.Summary),
		ContentMd: textValue(&content.ContentMD), CoverAssetID: coverID,
		Tags: content.Tags, ID: uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Article{}, domain.NotFound("文章不存在。")
	}
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: update article content: %w", err)
	}
	return toArticle(row), nil
}

// UpdateStatus applies one review transition and rewrites the publish stamp.
func (r *ArticleRepo) UpdateStatus(ctx context.Context, id string, update cultureapp.StatusUpdate) (domain.Article, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Article{}, err
	}
	reviewer, err := parseUUID(update.ReviewerID)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).UpdateArticleStatus(ctx, culturerepo.UpdateArticleStatusParams{
		Status: update.Status, ReviewerID: &reviewer, RejectReason: textValue(update.RejectReason),
		PublishedAt: update.PublishedAt, ID: uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Article{}, domain.NotFound("文章不存在。")
	}
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: update article status: %w", err)
	}
	return toArticle(row), nil
}

// SetPinned flips the pin flag.
func (r *ArticleRepo) SetPinned(ctx context.Context, id string, pinned bool) (domain.Article, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Article{}, err
	}
	row, err := r.q(ctx).SetArticlePinned(ctx, culturerepo.SetArticlePinnedParams{Pinned: pinned, ID: uid})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Article{}, domain.NotFound("文章不存在。")
	}
	if err != nil {
		return domain.Article{}, fmt.Errorf("culture: pin article: %w", err)
	}
	return toArticle(row), nil
}

// LockPin takes the transaction-scoped advisory lock guarding the 3-pin budget.
func (r *ArticleRepo) LockPin(ctx context.Context) error {
	if err := r.q(ctx).LockCulturePin(ctx); err != nil {
		return fmt.Errorf("culture: lock pin budget: %w", err)
	}
	return nil
}

// CountPinnedPublished counts the articles currently occupying the pin budget.
func (r *ArticleRepo) CountPinnedPublished(ctx context.Context) (int, error) {
	count, err := r.q(ctx).CountPinnedPublished(ctx)
	if err != nil {
		return 0, fmt.Errorf("culture: count pinned: %w", err)
	}
	return int(count), nil
}

// Delete physically removes one article row; likes/favorites follow by FK CASCADE
// and honors.article_id must already be cleared in the same transaction (no FK).
func (r *ArticleRepo) Delete(ctx context.Context, id string) (int64, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteArticle(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: delete article: %w", err)
	}
	return rows, nil
}

// ClearHonorArticleRef detaches honor entries from an article that is being deleted.
func (r *ArticleRepo) ClearHonorArticleRef(ctx context.Context, articleID string) (int64, error) {
	uid, err := parseUUID(articleID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).ClearHonorArticleRef(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: clear honor article ref: %w", err)
	}
	return rows, nil
}

// CountByStatus powers the badge count.
func (r *ArticleRepo) CountByStatus(ctx context.Context, status string) (int, error) {
	count, err := r.q(ctx).CountArticlesByStatus(ctx, status)
	if err != nil {
		return 0, fmt.Errorf("culture: count articles: %w", err)
	}
	return int(count), nil
}

// IncLike / DecLike / IncFavorite / DecFavorite keep the redundant counters
// non-negative (the SQL uses GREATEST for the decrements).
func (r *ArticleRepo) IncLike(ctx context.Context, id string) error {
	return r.counter(ctx, id, r.q(ctx).IncArticleLike, "inc like")
}

func (r *ArticleRepo) DecLike(ctx context.Context, id string) error {
	return r.counter(ctx, id, r.q(ctx).DecArticleLike, "dec like")
}

func (r *ArticleRepo) IncFavorite(ctx context.Context, id string) error {
	return r.counter(ctx, id, r.q(ctx).IncArticleFavorite, "inc favorite")
}

func (r *ArticleRepo) DecFavorite(ctx context.Context, id string) error {
	return r.counter(ctx, id, r.q(ctx).DecArticleFavorite, "dec favorite")
}

func (r *ArticleRepo) counter(ctx context.Context, id string, fn func(context.Context, uuid.UUID) (int64, error), op string) error {
	uid, err := parseUUID(id)
	if err != nil {
		return err
	}
	if _, err := fn(ctx, uid); err != nil {
		return fmt.Errorf("culture: %s: %w", op, err)
	}
	return nil
}
