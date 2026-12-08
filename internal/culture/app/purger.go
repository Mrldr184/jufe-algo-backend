package app

import (
	"context"
	"fmt"
)

// DeleteUserData implements the IAM Purger port for CUL (08 §2.18).
//
// DB-only and idempotent: likes/favorites are removed; articles are kept with
// their author_name snapshot. The caller's transaction is joined via ctx, so no
// file IO and no nested commit happen here.
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := s.interactions.DeleteLikesByUser(txCtx, userID); err != nil {
			return fmt.Errorf("culture purger: likes: %w", err)
		}
		if _, err := s.interactions.DeleteFavoritesByUser(txCtx, userID); err != nil {
			return fmt.Errorf("culture purger: favorites: %w", err)
		}
		return nil
	})
}
