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

// ConversationRepo implements app.ConversationRepo on content.conversations.
type ConversationRepo struct {
	src Source
}

// NewConversationRepo binds the repository to a query source.
func NewConversationRepo(src Source) *ConversationRepo { return &ConversationRepo{src: src} }

// q returns queries bound to the pool or the ambient transaction.
func (r *ConversationRepo) q(ctx context.Context) *contentrepo.Queries {
	return contentrepo.New(r.src(ctx))
}

// Get loads one conversation; a missing row is domain.NotFound.
func (r *ConversationRepo) Get(ctx context.Context, id uuid.UUID) (domain.Conversation, error) {
	row, err := r.q(ctx).GetConversation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, domain.NotFound("会话不存在。")
	}
	if err != nil {
		return domain.Conversation{}, mapError(err, "get conversation")
	}
	return toConversation(row), nil
}

// GetForUpdate loads and row-locks one conversation (send/read transactions).
func (r *ConversationRepo) GetForUpdate(ctx context.Context, id uuid.UUID) (domain.Conversation, error) {
	row, err := r.q(ctx).GetConversationForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, domain.NotFound("会话不存在。")
	}
	if err != nil {
		return domain.Conversation{}, mapError(err, "lock conversation")
	}
	return toConversation(row), nil
}

// GetByPair finds the normalized pair; found=false is a normal first-contact case.
func (r *ConversationRepo) GetByPair(ctx context.Context, userA, userB uuid.UUID) (domain.Conversation, bool, error) {
	row, err := r.q(ctx).GetConversationByPair(ctx, contentrepo.GetConversationByPairParams{
		UserAID: userA, UserBID: userB,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, false, nil
	}
	if err != nil {
		return domain.Conversation{}, false, mapError(err, "get conversation by pair")
	}
	return toConversation(row), true, nil
}

// GetOrCreatePair inserts the pair or returns the existing row in one statement.
func (r *ConversationRepo) GetOrCreatePair(ctx context.Context, id, userA, userB uuid.UUID) (domain.Conversation, error) {
	row, err := r.q(ctx).GetOrCreatePair(ctx, contentrepo.GetOrCreatePairParams{
		ID: id, UserAID: userA, UserBID: userB,
	})
	if err != nil {
		return domain.Conversation{}, mapError(err, "get or create conversation")
	}
	return toConversation(row), nil
}

// ListByUser returns one keyset page of my conversations with peer/unread data.
// Ordering matches the contract: last_message_at DESC NULLS LAST, created_at DESC,
// id DESC (empty conversations therefore sort last).
func (r *ConversationRepo) ListByUser(ctx context.Context, userID uuid.UUID,
	before *app.ConversationCursor, limit int) ([]app.ConversationRow, error) {
	params := contentrepo.ListConversationsByUserLastMessageFirstParams{
		PageSize: int32(limit), UserID: userID,
	}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
		params.BeforeLastMessageAt = before.LastMessageAt
	}
	rows, err := r.q(ctx).ListConversationsByUserLastMessageFirst(ctx, params)
	if err != nil {
		return nil, mapError(err, "list conversations")
	}
	out := make([]app.ConversationRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ConversationRow{
			ID: row.ID, PeerID: row.PeerID, LastMessageAt: row.LastMessageAt,
			CreatedAt: row.CreatedAt, UnreadCount: int(row.UnreadCount),
		})
	}
	return out, nil
}

// Touch advances last_message_at inside the send transaction.
func (r *ConversationRepo) Touch(ctx context.Context, id uuid.UUID) error {
	if err := r.q(ctx).TouchConversation(ctx, id); err != nil {
		return mapError(err, "touch conversation")
	}
	return nil
}

// DeleteByUser removes every conversation the user participates in (messages
// follow the FK cascade) — the CNT Purger path (08 §2.18).
func (r *ConversationRepo) DeleteByUser(ctx context.Context, userID uuid.UUID) (int64, error) {
	rows, err := r.q(ctx).DeleteConversationsByUser(ctx, userID)
	if err != nil {
		return 0, mapError(err, "delete conversations by user")
	}
	return rows, nil
}

// app.ConversationRepo assertion.
var _ app.ConversationRepo = (*ConversationRepo)(nil)
