package app

import (
	"context"

	"jufe-algo/internal/culture/internal/domain"
)

// GetArticle implements GET /api/culture/articles/{id} (08 §2.13).
//
// Non-PUBLISHED articles are visible only to their author and staff; everyone
// else gets 404 (no existence leak). view_count is read-only in this slice
// (00 §5.1: GET must not mutate state).
func (s *Service) GetArticle(ctx context.Context, actor Actor, articleID string) (ArticleDetail, error) {
	article, err := s.articles.Get(ctx, articleID)
	if err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	if err := domain.CheckViewable(article, actor.UserID, s.isStaff(actor)); err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	return s.detailFor(ctx, actor, article)
}
