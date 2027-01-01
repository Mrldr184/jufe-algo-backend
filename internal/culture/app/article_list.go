package app

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// ListArticlesQuery is the decoded list request (cursor parts are transport-owned).
type ListArticlesQuery struct {
	Status   string
	Category string
	Pinned   *bool
	// Favorited is the validated favorited filter: "" = no filter, "me" = only
	// the caller's favorites (published articles only, order unchanged).
	Favorited       string
	PageSize        int
	BeforeID        string
	BeforePinned    bool
	BeforeSortAt    *time.Time
	BeforeCreatedAt *time.Time
}

// ListArticles implements GET /api/culture/articles (《文化与公告》 #7).
//
// Students may only read PUBLISHED (403 otherwise); staff can query any listable
// status. HONOR is rejected with 400 because it never appears in this list.
func (s *Service) ListArticles(ctx context.Context, actor authz.Principal, query ListArticlesQuery) (ArticlePage, error) {
	status, err := domain.ValidateListStatus(query.Status)
	if err != nil {
		return ArticlePage{}, AsProblem(err)
	}
	if status == "" {
		status = domain.StatusPublished
	}
	if status != domain.StatusPublished && !s.isStaff(actor) {
		return ArticlePage{}, AsProblem(domain.Forbidden("学生只能查看已发布文章。"))
	}
	category, err := domain.ValidateListCategory(query.Category)
	if err != nil {
		return ArticlePage{}, AsProblem(err)
	}
	favorited, err := domain.ValidateListFavorited(query.Favorited)
	if err != nil {
		return ArticlePage{}, AsProblem(err)
	}
	// Favorites are only defined over published articles (contract: "只返回当前
	// 用户已收藏的已发布文章"); asking for favorites of a staff-only status is a
	// contradictory request, not a silently ignored filter.
	if favorited == domain.FavoriteMe && status != domain.StatusPublished {
		return ArticlePage{}, AsProblem(domain.InvalidArgument("favorited=me 只能用于已发布文章列表。"))
	}
	rows, err := s.listRows(ctx, status, category, viewerID(actor, favorited), query)
	if err != nil {
		return ArticlePage{}, err
	}
	hasMore := len(rows) > query.PageSize
	if hasMore {
		rows = rows[:query.PageSize]
	}
	return ArticlePage{Items: rows, HasMore: hasMore}, nil
}

// viewerID maps the favorited filter to the repo's viewer: "" (no filter) or the
// caller id whose favorites narrow the published list.
func viewerID(actor authz.Principal, favorited string) string {
	if favorited == domain.FavoriteMe {
		return actor.UserID
	}
	return ""
}

// listRows fetches one extra row so the handler can decide whether a next page exists.
func (s *Service) listRows(ctx context.Context, status, category, viewer string, query ListArticlesQuery) ([]domain.Article, error) {
	if status == domain.StatusPublished {
		rows, err := s.articles.ListPublished(ctx, PublishedFilter{
			Category: category, Pinned: query.Pinned, ViewerID: viewer,
			PageSize: query.PageSize + 1,
			BeforeID: query.BeforeID, BeforePinned: query.BeforePinned,
			BeforeSortAt: query.BeforeSortAt,
		})
		if err != nil {
			return nil, AsProblem(err)
		}
		return rows, nil
	}
	rows, err := s.articles.ListForStaff(ctx, StaffFilter{
		Status: status, Category: category, Pinned: query.Pinned,
		PageSize: query.PageSize + 1, BeforeID: query.BeforeID,
		BeforeCreatedAt: query.BeforeCreatedAt,
	})
	if err != nil {
		return nil, AsProblem(err)
	}
	return rows, nil
}

// CountPending returns the number of PENDING articles (admin review badge).
func (s *Service) CountPending(ctx context.Context) (int, error) {
	count, err := s.articles.CountByStatus(ctx, "PENDING")
	if err != nil {
		return 0, err
	}
	return count, nil
}

// GetArticle implements GET /api/culture/articles/{id} (《文化与公告》).
//
// Non-PUBLISHED articles are visible only to their author and staff; everyone
// else gets 404 (no existence leak). view_count is read-only in this slice
// (《接口怎么走》: GET must not mutate state).
func (s *Service) GetArticle(ctx context.Context, actor authz.Principal, articleID string) (ArticleDetail, error) {
	article, err := s.articles.Get(ctx, articleID)
	if err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	if err := domain.CheckViewable(article, actor.UserID, s.isStaff(actor)); err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	return s.detailFor(ctx, actor, article)
}
