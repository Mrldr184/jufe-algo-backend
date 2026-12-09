package repo

// Account-deletion existence check (06 W2-07, 08 §2.18).
//
// GetUserByID filters deleted_at IS NULL, so a repeated DELETE of a soft-deleted
// account must be told apart from an id that never existed. Keeping this query in
// its own file keeps user_repo.go inside the 400-line budget (附录 I §1).

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// UserExistsIncludingDeleted reports whether the id ever existed, soft-deleted
// rows included. Account deletion uses it to answer 204 for a repeated DELETE
// without re-running the purgers (08 §2.18 / private.yaml#deleteUser).
func (r *UserRepo) UserExistsIncludingDeleted(ctx context.Context, userID string) (bool, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return false, nil // malformed ids cannot exist; the caller maps them to 404
	}
	exists, err := r.queriesFor(ctx).UserExistsIncludingDeleted(ctx, id)
	if err != nil {
		return false, fmt.Errorf("iam: user exists including deleted: %w", err)
	}
	return exists, nil
}
