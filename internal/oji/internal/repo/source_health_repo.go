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
	return sourceHealthFromGetRow(row), true, nil
}

// UpsertSourceHealth writes the absolute state of one platform (insert or update).
func (r *SourceHealthRepo) UpsertSourceHealth(ctx context.Context, state domain.SourceHealth) error {
	if err := r.queries(ctx).UpsertSourceHealth(ctx, ojirepo.UpsertSourceHealthParams{
		Platform:          state.Platform,
		Status:            string(state.Status),
		LastUpstreamAt:    state.LastUpstreamAt,
		CheckedAt:         state.CheckedAt,
		ConsecutiveEmpty:  int32(state.ConsecutiveEmpty),
		ConsecutiveFailed: int32(state.ConsecutiveFailed),
		LastError:         optionalText(state.LastError),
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
		out = append(out, sourceHealthFromListRow(row))
	}
	return out, nil
}

// sourceHealthFromGetRow maps the single-row projection onto the domain value.
//
// sqlc 为 :one / :many 各生成一个具名行结构（列顺序与表不同），字段逐项一致；
// 这里保持两个薄映射，避免为一个七列投影再引一层抽象。
func sourceHealthFromGetRow(row ojirepo.GetSourceHealthRow) domain.SourceHealth {
	return domain.SourceHealth{
		Platform:          row.Platform,
		Status:            domain.SourceStatus(row.Status),
		LastUpstreamAt:    row.LastUpstreamAt,
		CheckedAt:         row.CheckedAt,
		ConsecutiveEmpty:  int(row.ConsecutiveEmpty),
		ConsecutiveFailed: int(row.ConsecutiveFailed),
		LastError:         textPtr(row.LastError),
	}
}

// sourceHealthFromListRow maps one list projection row onto the domain value.
func sourceHealthFromListRow(row ojirepo.ListSourceHealthRow) domain.SourceHealth {
	return domain.SourceHealth{
		Platform:          row.Platform,
		Status:            domain.SourceStatus(row.Status),
		LastUpstreamAt:    row.LastUpstreamAt,
		CheckedAt:         row.CheckedAt,
		ConsecutiveEmpty:  int(row.ConsecutiveEmpty),
		ConsecutiveFailed: int(row.ConsecutiveFailed),
		LastError:         textPtr(row.LastError),
	}
}
