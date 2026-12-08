package repo

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	culturerepo "jufe-algo/internal/culture/internal/repo/db"
)

// InteractionRepo implements app.InteractionRepo on culture.likes/favorites and
// the user-level purge queries.
type InteractionRepo struct {
	src func(context.Context) culturerepo.DBTX
}

// NewInteractionRepo binds the repo to a query source.
func NewInteractionRepo(src func(context.Context) culturerepo.DBTX) *InteractionRepo {
	return &InteractionRepo{src: src}
}

func (r *InteractionRepo) q(ctx context.Context) *culturerepo.Queries {
	return culturerepo.New(r.src(ctx))
}

// AddLike inserts (article,user); 0 rows means it already existed (idempotent).
func (r *InteractionRepo) AddLike(ctx context.Context, articleID, userID string) (int64, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).AddLike(ctx, culturerepo.AddLikeParams{ArticleID: article, UserID: user})
	if err != nil {
		return 0, fmt.Errorf("culture: add like: %w", err)
	}
	return rows, nil
}

// RemoveLike deletes (article,user); 0 rows means it was not liked.
func (r *InteractionRepo) RemoveLike(ctx context.Context, articleID, userID string) (int64, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).RemoveLike(ctx, culturerepo.RemoveLikeParams{ArticleID: article, UserID: user})
	if err != nil {
		return 0, fmt.Errorf("culture: remove like: %w", err)
	}
	return rows, nil
}

// LikeExists reports the current user's like state.
func (r *InteractionRepo) LikeExists(ctx context.Context, articleID, userID string) (bool, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return false, err
	}
	exists, err := r.q(ctx).GetLikeExists(ctx, culturerepo.GetLikeExistsParams{ArticleID: article, UserID: user})
	if err != nil {
		return false, fmt.Errorf("culture: like exists: %w", err)
	}
	return exists, nil
}

// AddFavorite inserts (article,user); 0 rows means it already existed.
func (r *InteractionRepo) AddFavorite(ctx context.Context, articleID, userID string) (int64, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).AddFavorite(ctx, culturerepo.AddFavoriteParams{ArticleID: article, UserID: user})
	if err != nil {
		return 0, fmt.Errorf("culture: add favorite: %w", err)
	}
	return rows, nil
}

// RemoveFavorite deletes (article,user); 0 rows means it was not favorited.
func (r *InteractionRepo) RemoveFavorite(ctx context.Context, articleID, userID string) (int64, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).RemoveFavorite(ctx, culturerepo.RemoveFavoriteParams{ArticleID: article, UserID: user})
	if err != nil {
		return 0, fmt.Errorf("culture: remove favorite: %w", err)
	}
	return rows, nil
}

// FavoriteExists reports the current user's favorite state.
func (r *InteractionRepo) FavoriteExists(ctx context.Context, articleID, userID string) (bool, error) {
	article, user, err := keys(articleID, userID)
	if err != nil {
		return false, err
	}
	exists, err := r.q(ctx).GetFavoriteExists(ctx, culturerepo.GetFavoriteExistsParams{ArticleID: article, UserID: user})
	if err != nil {
		return false, fmt.Errorf("culture: favorite exists: %w", err)
	}
	return exists, nil
}

// DeleteLikesByUser is the DB-only account purger (08 §2.18).
func (r *InteractionRepo) DeleteLikesByUser(ctx context.Context, userID string) (int64, error) {
	uid, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteLikesByUser(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: purge likes: %w", err)
	}
	return rows, nil
}

// DeleteFavoritesByUser is the DB-only account purger (08 §2.18).
func (r *InteractionRepo) DeleteFavoritesByUser(ctx context.Context, userID string) (int64, error) {
	uid, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteFavoritesByUser(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: purge favorites: %w", err)
	}
	return rows, nil
}

// keys parses the composite primary key shared by likes and favorites.
func keys(articleID, userID string) (uuid.UUID, uuid.UUID, error) {
	article, err := parseUUID(articleID)
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, err
	}
	return article, user, nil
}
