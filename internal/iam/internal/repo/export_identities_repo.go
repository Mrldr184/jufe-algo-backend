package repo

// IAM export identity read (08 §2.15 #8): only the EXP worker calls it and the
// projection exists solely to name export files. Kept in its own file so the
// shared user repository stays inside the 400-line budget (附录 I §1).

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/iam/app"
)

// UsersExportIdentities loads the export-only projection in one query.
//
// Unlike UsersByIDs this includes soft-deleted users: an export job can finish
// after the account deletion races with the worker, and the file name still needs
// the last known identity. It returns the student number, so it is never used by
// a public contract (08 §2.15 #9).
func (r *UserRepo) UsersExportIdentities(ctx context.Context, ids []uuid.UUID) ([]app.ExportIdentity, error) {
	if len(ids) == 0 {
		return []app.ExportIdentity{}, nil
	}
	rows, err := r.queriesFor(ctx).GetUsersExportIdentities(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("iam: load export identities: %w", err)
	}
	identities := make([]app.ExportIdentity, 0, len(rows))
	for _, row := range rows {
		identities = append(identities, app.ExportIdentity{
			UserID:    row.ID.String(),
			StudentID: textOrNil(row.StudentID),
			Name:      row.Name,
			Username:  row.Username,
		})
	}
	return identities, nil
}
