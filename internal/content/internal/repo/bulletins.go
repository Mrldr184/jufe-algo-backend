package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/content/app"
	"jufe-algo/internal/content/internal/domain"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
)

// BulletinRepo implements app.BulletinRepo on content.bulletins.
type BulletinRepo struct {
	src Source
}

// NewBulletinRepo binds the repository to a query source (pool or ambient tx).
func NewBulletinRepo(src Source) *BulletinRepo { return &BulletinRepo{src: src} }

// q returns queries bound to the pool or the ambient transaction.
func (r *BulletinRepo) q(ctx context.Context) *contentrepo.Queries {
	return contentrepo.New(r.src(ctx))
}

// Create inserts one announcement.
func (r *BulletinRepo) Create(ctx context.Context, bulletin domain.Bulletin) (domain.Bulletin, error) {
	row, err := r.q(ctx).CreateBulletin(ctx, contentrepo.CreateBulletinParams{
		ID: bulletin.ID, Title: bulletin.Title, ContentMd: bulletin.ContentMD,
		IsPinned: bulletin.IsPinned, AuthorID: bulletin.AuthorID, AuthorName: bulletin.AuthorName,
	})
	if err != nil {
		return domain.Bulletin{}, mapError(err, "create bulletin")
	}
	return toBulletin(row), nil
}

// Get loads one announcement; a missing row is domain.NotFound.
func (r *BulletinRepo) Get(ctx context.Context, id uuid.UUID) (domain.Bulletin, error) {
	row, err := r.q(ctx).GetBulletin(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Bulletin{}, domain.NotFound("公告不存在。")
	}
	if err != nil {
		return domain.Bulletin{}, mapError(err, "get bulletin")
	}
	return toBulletin(row), nil
}

// List returns one keyset page ordered is_pinned DESC, created_at DESC, id DESC.
func (r *BulletinRepo) List(ctx context.Context, before *app.BulletinCursor, limit int) ([]domain.Bulletin, error) {
	params := contentrepo.ListBulletinsParams{PageSize: int32(limit)}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
		params.BeforePinned = before.IsPinned
	}
	rows, err := r.q(ctx).ListBulletins(ctx, params)
	if err != nil {
		return nil, mapError(err, "list bulletins")
	}
	out := make([]domain.Bulletin, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBulletin(row))
	}
	return out, nil
}

// Update rewrites title/content/is_pinned; a vanished row is domain.NotFound.
func (r *BulletinRepo) Update(ctx context.Context, bulletin domain.Bulletin) (domain.Bulletin, error) {
	row, err := r.q(ctx).UpdateBulletin(ctx, contentrepo.UpdateBulletinParams{
		Title: bulletin.Title, ContentMd: bulletin.ContentMD,
		IsPinned: bulletin.IsPinned, ID: bulletin.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Bulletin{}, domain.NotFound("公告不存在。")
	}
	if err != nil {
		return domain.Bulletin{}, mapError(err, "update bulletin")
	}
	return toBulletin(row), nil
}

// Delete physically removes one announcement; false means the row was absent.
func (r *BulletinRepo) Delete(ctx context.Context, id uuid.UUID) (bool, error) {
	rows, err := r.q(ctx).DeleteBulletin(ctx, id)
	if err != nil {
		return false, mapError(err, "delete bulletin")
	}
	return rows > 0, nil
}

// app.BulletinRepo assertion.
var _ app.BulletinRepo = (*BulletinRepo)(nil)
