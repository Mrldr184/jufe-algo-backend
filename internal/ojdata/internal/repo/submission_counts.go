package repo

// PlatformSubmissionCounts implements OJD's per-platform current submission count
// (one GROUP BY query; tx-aware via ctx when an ambient transaction is present).

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

var _ app.SubmissionCountReader = (*Repo)(nil)

// PlatformSubmissionCounts returns platform -> count(*) of ojdata.submissions for one user.
func (r *Repo) PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: parse user id: %w", err)
	}
	var queries *ojdatarepo.Queries
	if ambient, ok := tx.FromContext(ctx); ok {
		queries = ojdatarepo.New(ambient)
	} else {
		queries = r.queries
	}
	rows, err := queries.CountSubmissionsByPlatform(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: count submissions by platform: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.Platform] = row.Total
	}
	return out, nil
}
