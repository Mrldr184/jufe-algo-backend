package app

import (
	"context"

	"jufe-algo/internal/culture/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// SetLike implements PUT/DELETE /api/culture/articles/{id}/likes.
//
// Idempotent: a repeated PUT/DELETE returns the current state without changing
// the counter (《文化与公告》 #3). The article row is locked first so concurrent
// toggles serialize and the returned count is exact.
func (s *Service) SetLike(ctx context.Context, actor authz.Principal, articleID string, liked bool) (LikeState, error) {
	count := 0
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		article, err := s.articles.GetForUpdate(txCtx, articleID)
		if err != nil {
			return err
		}
		if err := domain.CheckViewable(article, actor.UserID, s.isStaff(actor)); err != nil {
			return err
		}
		if err := domain.CheckInteractable(article.Status); err != nil {
			return err
		}
		count = article.LikeCount
		if liked {
			rows, err := s.interactions.AddLike(txCtx, articleID, actor.UserID)
			if err != nil {
				return err
			}
			if rows > 0 {
				if err := s.articles.IncLike(txCtx, articleID); err != nil {
					return err
				}
				count++
			}
			return nil
		}
		rows, err := s.interactions.RemoveLike(txCtx, articleID, actor.UserID)
		if err != nil {
			return err
		}
		if rows > 0 {
			if err := s.articles.DecLike(txCtx, articleID); err != nil {
				return err
			}
			if count > 0 {
				count--
			}
		}
		return nil
	})
	if err != nil {
		return LikeState{}, AsProblem(err)
	}
	return LikeState{Liked: liked, LikeCount: count}, nil
}

// SetFavorite implements PUT/DELETE /api/culture/articles/{id}/favorites.
func (s *Service) SetFavorite(ctx context.Context, actor authz.Principal, articleID string, favorited bool) (FavoriteState, error) {
	count := 0
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		article, err := s.articles.GetForUpdate(txCtx, articleID)
		if err != nil {
			return err
		}
		if err := domain.CheckViewable(article, actor.UserID, s.isStaff(actor)); err != nil {
			return err
		}
		if err := domain.CheckInteractable(article.Status); err != nil {
			return err
		}
		count = article.FavoriteCount
		if favorited {
			rows, err := s.interactions.AddFavorite(txCtx, articleID, actor.UserID)
			if err != nil {
				return err
			}
			if rows > 0 {
				if err := s.articles.IncFavorite(txCtx, articleID); err != nil {
					return err
				}
				count++
			}
			return nil
		}
		rows, err := s.interactions.RemoveFavorite(txCtx, articleID, actor.UserID)
		if err != nil {
			return err
		}
		if rows > 0 {
			if err := s.articles.DecFavorite(txCtx, articleID); err != nil {
				return err
			}
			if count > 0 {
				count--
			}
		}
		return nil
	})
	if err != nil {
		return FavoriteState{}, AsProblem(err)
	}
	return FavoriteState{Favorited: favorited, FavoriteCount: count}, nil
}
