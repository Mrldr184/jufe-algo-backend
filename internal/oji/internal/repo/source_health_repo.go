package repo

// 数据源新鲜度的仓储适配（08 §2.7-8）：oj.source_health 的读写。
//
// 与其他 OJI 仓储一致：从 ctx 取 ambient pgx.Tx，所以状态写回可以和同轮其它写操作
// 落在同一个事务里；探测本身在事务外（网络不占事务/行锁）。

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/oji/internal/domain"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
)

// SourceHealthRepo implements app.SourceHealthStore.
type SourceHealthRepo struct {
	src func(ctx context.Context) ojirepo.DBTX
}

// NewSourceHealthRepo builds the repository; src returns the tx-aware handle.
func NewSourceHealthRepo(src func(ctx context.Context) ojirepo.DBTX) *SourceHealthRepo {
	return &SourceHealthRepo{src: src}
}

// queries binds the generated query set to the ambient handle.
func (r *SourceHealthRepo) queries(ctx context.Context) *ojirepo.Queries {
	return ojirepo.New(r.src(ctx))
}

// GetSourceHealth loads one platform's stored freshness; (zero, false) when never probed.
func (r *SourceHealthRepo) GetSourceHealth(ctx context.Context, platform string) (domain.SourceHealth, bool, error) {
	row, err := r.queries(ctx).GetSourceHealth(ctx, platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SourceHealth{}, false, nil
	}
	if err != nil {
		return domain.SourceHealth{}, false, fmt.Errorf("oji: get source health: %w", err)
	}
	return sourceHealthFromRow(row), true, nil
}

// UpsertSourceHealth writes the absolute state of one platform (insert or update).
func (r *SourceHealthRepo) UpsertSourceHealth(ctx context.Context, state domain.SourceHealth) error {
	if err := r.queries(ctx).UpsertSourceHealth(ctx, ojirepo.UpsertSourceHealthParams{
		Platform:         state.Platform,
		Status:           string(state.Status),
		LastUpstreamAt:   state.LastUpstreamAt,
		CheckedAt:        state.CheckedAt,
		ConsecutiveEmpty: int32(state.ConsecutiveEmpty),
		LastError:        optionalText(state.LastError),
	}); err != nil {
		return fmt.Errorf("oji: upsert source health: %w", err)
	}
	return nil
}

// ListSourceHealth returns every stored row ordered by platform.
func (r *SourceHealthRepo) ListSourceHealth(ctx context.Context) ([]domain.SourceHealth, error) {
	rows, err := r.queries(ctx).ListSourceHealth(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: list source health: %w", err)
	}
	out := make([]domain.SourceHealth, 0, len(rows))
	for _, row := range rows {
		out = append(out, sourceHealthFromRow(row))
	}
	return out, nil
}

// sourceHealthFromRow maps one generated row onto the domain value.
func sourceHealthFromRow(row ojirepo.OjSourceHealth) domain.SourceHealth {
	return domain.SourceHealth{
		Platform:         row.Platform,
		Status:           domain.SourceStatus(row.Status),
		LastUpstreamAt:   row.LastUpstreamAt,
		CheckedAt:        row.CheckedAt,
		ConsecutiveEmpty: int(row.ConsecutiveEmpty),
		LastError:        textPtr(row.LastError),
	}
}
