package app

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// UpdateArticleInput is one PATCH request. Field presence (non-nil) drives the
// permission split: content fields belong to the author, status/pinned to staff.
// NOTE: the generated contract cannot distinguish JSON null from an absent field
// for summary/cover_asset_id/reject_reason, so null is treated as "not provided".
type UpdateArticleInput struct {
	Title        *string
	Summary      *string
	ContentMD    *string
	CoverAssetID *string
	Tags         *[]string
	Status       *string
	RejectReason *string
	Pinned       *bool
}

// HasContent reports whether any author-owned content field is present.
func (in UpdateArticleInput) HasContent() bool {
	return in.Title != nil || in.Summary != nil || in.ContentMD != nil ||
		in.CoverAssetID != nil || in.Tags != nil
}

// HasAny reports whether the PATCH carries at least one field.
func (in UpdateArticleInput) HasAny() bool {
	return in.HasContent() || in.Status != nil || in.RejectReason != nil || in.Pinned != nil
}

// UpdateArticle implements PATCH /api/culture/articles/{id}.
//
// Three actions share the endpoint, split by field:
//  1. author content edit -> back to PENDING, unpinned, reject_reason/published_at NULL
//  2. staff review status (PENDING/DRAFT -> PUBLISHED|REJECTED)
//  3. staff pin (teacher/admin; global <= 3, advisory lock + count)
//
// status + content in one request is 422 (project owner ruling).
func (s *Service) UpdateArticle(ctx context.Context, actor authz.Principal, articleID string, input UpdateArticleInput) (ArticleDetail, error) {
	if err := domain.CheckPatchCombination(input.Status != nil, input.HasContent()); err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	if !input.HasAny() {
		return ArticleDetail{}, AsProblem(domain.EmptyPatch("请求体不能为空。"))
	}
	if input.RejectReason != nil && input.Status == nil {
		return ArticleDetail{}, AsProblem(domain.Validation("reject_reason 只能与 status=REJECTED 一起提交。"))
	}
	var updated domain.Article
	var audits []pendingAudit
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		current, err := s.articles.GetForUpdate(txCtx, articleID)
		if err != nil {
			return err
		}
		result := current
		if input.HasContent() {
			if result, err = s.applyContent(txCtx, actor, current, input); err != nil {
				return err
			}
		}
		if input.Status != nil {
			entry := pendingAudit{}
			if result, entry, err = s.applyReview(txCtx, actor, result, input); err != nil {
				return err
			}
			audits = append(audits, entry)
		}
		if input.Pinned != nil {
			entry := pendingAudit{}
			if result, entry, err = s.applyPin(txCtx, actor, result, *input.Pinned); err != nil {
				return err
			}
			audits = append(audits, entry)
		}
		updated = result
		return nil
	})
	if err != nil {
		return ArticleDetail{}, AsProblem(err)
	}
	s.writeAudits(ctx, actor, audits)
	return s.detailFor(ctx, actor, updated)
}

// applyContent rewrites the author-owned content block and re-enters review.
func (s *Service) applyContent(ctx context.Context, actor authz.Principal, current domain.Article, input UpdateArticleInput) (domain.Article, error) {
	if err := domain.CheckContentEditor(actor.UserID, current); err != nil {
		return domain.Article{}, err
	}
	if err := domain.CheckContentEditable(current.Status); err != nil {
		return domain.Article{}, err
	}
	content := domain.ArticleContent{
		Title: current.Title, Summary: current.Summary, ContentMD: current.ContentMD,
		CoverAssetID: current.CoverAssetID, Tags: current.Tags,
	}
	if input.Title != nil {
		content.Title = *input.Title
	}
	if input.Summary != nil {
		content.Summary = input.Summary
	}
	if input.ContentMD != nil {
		content.ContentMD = *input.ContentMD
	}
	if input.Tags != nil {
		content.Tags = *input.Tags
	}
	if input.CoverAssetID != nil {
		content.CoverAssetID = input.CoverAssetID
	}
	normalized, err := domain.ValidateContent(content)
	if err != nil {
		return domain.Article{}, err
	}
	if input.CoverAssetID != nil {
		if err := s.ensureOwnedAsset(ctx, actor.UserID, *input.CoverAssetID); err != nil {
			return domain.Article{}, err
		}
	}
	return s.articles.UpdateContent(ctx, current.ID, normalized)
}

// applyReview applies one staff review transition and records its audit row.
func (s *Service) applyReview(ctx context.Context, actor authz.Principal, current domain.Article, input UpdateArticleInput) (domain.Article, pendingAudit, error) {
	if !s.can(actor, authz.CultureReview) {
		return domain.Article{}, pendingAudit{}, domain.Forbidden("没有审核文章的权限。")
	}
	target, err := domain.ValidateReviewTarget(*input.Status)
	if err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	if err := domain.CheckReviewTransition(current.Status, target); err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	reason, err := domain.ReviewReason(target, input.RejectReason)
	if err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	var publishedAt *time.Time
	if target == domain.StatusPublished {
		now := s.clock.Now().UTC()
		publishedAt = &now
	}
	updated, err := s.articles.UpdateStatus(ctx, current.ID, StatusUpdate{
		Status: target, ReviewerID: actor.UserID, RejectReason: reason, PublishedAt: publishedAt,
	})
	if err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	entry := pendingAudit{
		Action: "culture.article.review", TargetID: current.ID,
		Detail: map[string]any{"status": target},
	}
	return updated, entry, nil
}

// applyPin flips the pin flag under the advisory lock, enforcing the 3-pin budget.
func (s *Service) applyPin(ctx context.Context, actor authz.Principal, current domain.Article, pinned bool) (domain.Article, pendingAudit, error) {
	if !s.can(actor, authz.CulturePin) {
		return domain.Article{}, pendingAudit{}, domain.Forbidden("只有教师或管理员可以置顶文章。")
	}
	if !pinned {
		updated, err := s.articles.SetPinned(ctx, current.ID, false)
		entry := pendingAudit{Action: "culture.article.unpin", TargetID: current.ID}
		return updated, entry, err
	}
	if err := domain.CheckPinTarget(current.Status); err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	if err := s.articles.LockPin(ctx); err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	fresh, err := s.articles.GetForUpdate(ctx, current.ID)
	if err != nil {
		return domain.Article{}, pendingAudit{}, err
	}
	if !fresh.Pinned {
		count, err := s.articles.CountPinnedPublished(ctx)
		if err != nil {
			return domain.Article{}, pendingAudit{}, err
		}
		if err := domain.CheckPinLimit(count, false); err != nil {
			return domain.Article{}, pendingAudit{}, err
		}
	}
	updated, err := s.articles.SetPinned(ctx, current.ID, true)
	entry := pendingAudit{Action: "culture.article.pin", TargetID: current.ID}
	return updated, entry, err
}
