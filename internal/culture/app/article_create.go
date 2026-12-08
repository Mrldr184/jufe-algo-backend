package app

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// CreateArticleInput is one create request (status/pinned/author are server-owned).
type CreateArticleInput struct {
	Category     string
	Title        string
	Summary      *string
	ContentMD    string
	CoverAssetID *string
	Tags         []string
}

// CreateArticle implements POST /api/culture/articles (08 §2.13 #1).
//
// Students land in PENDING; staff with culture.publish_direct land in PUBLISHED
// with published_at=now. author_name is snapshotted from IAM at creation time.
func (s *Service) CreateArticle(ctx context.Context, actor Actor, input CreateArticleInput) (ArticleDetail, error) {
	category, err := domain.ValidateCategory(input.Category)
	if err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	content, err := domain.ValidateContent(domain.ArticleContent{
		Title: input.Title, Summary: input.Summary, ContentMD: input.ContentMD,
		CoverAssetID: input.CoverAssetID, Tags: input.Tags,
	})
	if err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	if content.CoverAssetID != nil {
		if err := s.ensureOwnedAsset(ctx, actor.UserID, *content.CoverAssetID); err != nil {
			return ArticleDetail{}, AsProblem(err)
		}
	}
	status := domain.StatusPending
	var publishedAt *time.Time
	if s.can(actor, authz.CulturePublishDirect) {
		status = domain.StatusPublished
		now := s.clock.Now().UTC()
		publishedAt = &now
	}
	id, err := s.ids.New()
	if err != nil {
		return ArticleDetail{}, err
	}
	article, err := s.articles.Create(ctx, domain.Article{
		ID: id.String(), Category: category, Status: status, Title: content.Title,
		Summary: content.Summary, ContentMD: content.ContentMD,
		CoverAssetID: content.CoverAssetID, AuthorID: actor.UserID,
		AuthorName: actor.Name, PublishedAt: publishedAt, Tags: content.Tags,
	})
	if err != nil {
		return ArticleDetail{}, err
	}
	return ArticleDetail{Article: article}, nil
}
