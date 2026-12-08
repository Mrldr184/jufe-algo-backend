package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/content/app"
	"jufe-algo/internal/content/internal/domain"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
)

// BroadcastRepo implements app.BroadcastRepo on content.broadcasts and
// content.broadcast_deliveries.
type BroadcastRepo struct {
	src Source
}

// NewBroadcastRepo binds the repository to a query source.
func NewBroadcastRepo(src Source) *BroadcastRepo { return &BroadcastRepo{src: src} }

// q returns queries bound to the pool or the ambient transaction.
func (r *BroadcastRepo) q(ctx context.Context) *contentrepo.Queries {
	return contentrepo.New(r.src(ctx))
}

// Create inserts one broadcast row (the fan-out job is enqueued in the same tx
// by the use case).
func (r *BroadcastRepo) Create(ctx context.Context, broadcast domain.Broadcast) (domain.Broadcast, error) {
	row, err := r.q(ctx).CreateBroadcast(ctx, contentrepo.CreateBroadcastParams{
		ID: broadcast.ID, AuthorID: broadcast.AuthorID, AuthorName: broadcast.AuthorName,
		Title: broadcast.Title, Body: broadcast.Body,
	})
	if err != nil {
		return domain.Broadcast{}, mapError(err, "create broadcast")
	}
	return toBroadcast(row), nil
}

// CreateDeliveries unnest-inserts one batch of recipients; ON CONFLICT keeps
// River retries idempotent. Returns the number of new rows.
func (r *BroadcastRepo) CreateDeliveries(ctx context.Context, broadcastID uuid.UUID, userIDs []uuid.UUID) (int64, error) {
	rows, err := r.q(ctx).CreateBroadcastDeliveries(ctx, contentrepo.CreateBroadcastDeliveriesParams{
		BroadcastID: broadcastID, UserIds: userIDs,
	})
	if err != nil {
		return 0, mapError(err, "create broadcast deliveries")
	}
	return rows, nil
}

// ListReceived joins my deliveries and returns broadcast rows with my read_at.
// Ordering matches the contract: unread first, then broadcasts.created_at DESC, id DESC.
func (r *BroadcastRepo) ListReceived(ctx context.Context, userID uuid.UUID,
	before *app.BroadcastCursor, limit int) ([]app.BroadcastInboxRow, error) {
	params := contentrepo.ListMyBroadcastMessagesUnreadFirstParams{UserID: userID, PageSize: int32(limit)}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
		if before.Unread != nil {
			params.BeforeUnread = *before.Unread
		}
	}
	rows, err := r.q(ctx).ListMyBroadcastMessagesUnreadFirst(ctx, params)
	if err != nil {
		return nil, mapError(err, "list received broadcasts")
	}
	out := make([]app.BroadcastInboxRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.BroadcastInboxRow{
			Broadcast: domain.Broadcast{
				ID: row.ID, AuthorID: row.AuthorID, AuthorName: row.AuthorName,
				Title: row.Title, Body: row.Body, CreatedAt: row.CreatedAt,
			},
			ReadAt: row.ReadAt,
		})
	}
	return out, nil
}

// ListSent returns my own broadcasts, newest first (scope=sent).
func (r *BroadcastRepo) ListSent(ctx context.Context, authorID uuid.UUID,
	before *app.BroadcastCursor, limit int) ([]domain.Broadcast, error) {
	params := contentrepo.ListSentBroadcastsParams{AuthorID: &authorID, PageSize: int32(limit)}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
	}
	rows, err := r.q(ctx).ListSentBroadcasts(ctx, params)
	if err != nil {
		return nil, mapError(err, "list sent broadcasts")
	}
	out := make([]domain.Broadcast, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBroadcast(row))
	}
	return out, nil
}

// MarkDeliveryRead sets read_at only when it is still NULL (idempotent).
func (r *BroadcastRepo) MarkDeliveryRead(ctx context.Context, broadcastID, userID uuid.UUID) (int64, error) {
	rows, err := r.q(ctx).MarkBroadcastDeliveryRead(ctx, contentrepo.MarkBroadcastDeliveryReadParams{
		BroadcastID: broadcastID, UserID: userID,
	})
	if err != nil {
		return 0, mapError(err, "mark broadcast read")
	}
	return rows, nil
}

// GetDelivery reads my delivery row; found=false means broadcast absent, not
// delivered to me, or purged with my account.
func (r *BroadcastRepo) GetDelivery(ctx context.Context, broadcastID, userID uuid.UUID) (*time.Time, bool, error) {
	readAt, err := r.q(ctx).GetBroadcastDelivery(ctx, contentrepo.GetBroadcastDeliveryParams{
		BroadcastID: broadcastID, UserID: userID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mapError(err, "get broadcast delivery")
	}
	return readAt, true, nil
}

// CountUnread counts my unread broadcast deliveries (sidebar badge).
func (r *BroadcastRepo) CountUnread(ctx context.Context, userID uuid.UUID) (int64, error) {
	count, err := r.q(ctx).CountUnreadBroadcasts(ctx, userID)
	if err != nil {
		return 0, mapError(err, "count unread broadcasts")
	}
	return count, nil
}

// DeleteDeliveriesByUser removes my delivery rows; broadcasts themselves stay
// (08 §2.18: the CNT Purger only clears conversations/messages/deliveries).
func (r *BroadcastRepo) DeleteDeliveriesByUser(ctx context.Context, userID uuid.UUID) (int64, error) {
	rows, err := r.q(ctx).DeleteBroadcastDeliveriesByUser(ctx, userID)
	if err != nil {
		return 0, mapError(err, "delete broadcast deliveries by user")
	}
	return rows, nil
}

// app.BroadcastRepo assertion.
var _ app.BroadcastRepo = (*BroadcastRepo)(nil)
