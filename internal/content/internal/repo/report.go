package repo

import (
	"context"
	"fmt"
	"time"

	contentdb "jufe-algo/internal/content/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) BulletinsCreated(ctx context.Context, from, to time.Time) (int64, error) {
	n, err := contentdb.New(r.database.Querier(ctx)).ReportBulletinsCreated(ctx, contentdb.ReportBulletinsCreatedParams{FromAt: from, ToAt: to})
	if err != nil {
		return 0, fmt.Errorf("content report bulletins: %w", err)
	}
	return n, nil
}
