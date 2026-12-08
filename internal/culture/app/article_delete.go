package app

import (
	"context"

	"jufe-algo/internal/culture/internal/domain"
)

// DeleteArticle implements DELETE /api/culture/articles/{id}: archive, never
// physical delete (08 §2.13 #6, Lead ruling).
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
	return AsProblem(err)
}
