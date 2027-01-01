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

// CreateArticle implements POST /api/culture/articles (《文化与公告》 #1).
//
// Students land in PENDING; staff with culture.publish_direct land in PUBLISHED
// with published_at=now. author_name is snapshotted from IAM at creation time.
func (s *Service) CreateArticle(ctx context.Context, actor authz.Principal, input CreateArticleInput) (ArticleDetail, error) {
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
	directPublish := s.can(actor, authz.CulturePublishDirect)
	if directPublish {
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
	if directPublish {
		// Audit matrix  B1: only the staff direct-publish path is an admin
		// write; a student submission stays unaudited (self-service). Detail is
		// a status enum plus category, never the title or the body.
		s.writeAudits(ctx, actor, []pendingAudit{{
			Action: "culture.article.publish_direct", TargetID: article.ID,
			Detail: map[string]any{"status": domain.StatusPublished, "category": category},
		}})
	}
	return ArticleDetail{Article: article}, nil
}
