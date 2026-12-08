package app

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
)

// ListArticlesQuery is the decoded list request (cursor parts are transport-owned).
type ListArticlesQuery struct {
	Status          string
	Category        string
	Pinned          *bool
	PageSize        int
	BeforeID        string
	BeforePinned    bool
	BeforeSortAt    *time.Time
	BeforeCreatedAt *time.Time
}

// ListArticles implements GET /api/culture/articles (08 §2.13 #7).
//
// Students may only read PUBLISHED (403 otherwise); staff can query any listable
// status. HONOR is rejected with 400 because it never appears in this list.
func (s *Service) ListArticles(ctx context.Context, actor Actor, query ListArticlesQuery) (ArticlePage, error) {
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
	rows, err := s.listRows(ctx, status, category, query)
	if err != nil {
		return ArticlePage{}, err
	}
	hasMore := len(rows) > query.PageSize
	if hasMore {
		rows = rows[:query.PageSize]
	}
	return ArticlePage{Items: rows, HasMore: hasMore}, nil
}

// listRows fetches one extra row so the handler can decide whether a next page exists.
func (s *Service) listRows(ctx context.Context, status, category string, query ListArticlesQuery) ([]domain.Article, error) {
	if status == domain.StatusPublished {
		rows, err := s.articles.ListPublished(ctx, PublishedFilter{
			Category: category, Pinned: query.Pinned, PageSize: query.PageSize + 1,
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
