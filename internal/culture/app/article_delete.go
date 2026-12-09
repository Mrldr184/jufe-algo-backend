package app

import (
	"context"

	"jufe-algo/internal/culture/internal/domain"
)

// DeleteArticle implements DELETE /api/culture/articles/{id}: archive, never
// physical delete (08 §2.13 #6, project owner ruling).
//
// PUBLISHED -> ARCHIVED; ARCHIVED is idempotent; PENDING/REJECTED/DRAFT -> 409.
// Archiving detaches honor entries from the article in the same transaction.
func (s *Service) DeleteArticle(ctx context.Context, actor Actor, articleID string) error {
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		current, err := s.articles.GetForUpdate(txCtx, articleID)
		if err != nil {
			return err
		}
		if current.AuthorID != actor.UserID && !s.isStaff(actor) {
			return domain.Forbidden("只有作者本人或 staff 可以归档文章。")
		}
		if current.Status == domain.StatusArchived {
			return nil
		}
		if err := domain.CheckArchive(current.Status); err != nil {
			return err
		}
		if _, err := s.articles.Archive(txCtx, articleID); err != nil {
			return err
		}
		if _, err := s.articles.ClearHonorArticleRef(txCtx, articleID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return AsProblem(err)
	}
	// Audit matrix §4.1 B4: one row per successful request (an ARCHIVED replay
	// included), status enum only. Archiving is final, so the state change must
	// be attributable even when a replayed DELETE does not touch a row again.
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.article.archive", TargetID: articleID,
		Detail: map[string]any{"status": domain.StatusArchived},
	}})
	return nil
}
