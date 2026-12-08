package repo

import (
	"context"

	"github.com/google/uuid"

	"jufe-algo/internal/content/app"
	"jufe-algo/internal/content/internal/domain"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
)

// MessageRepo implements app.MessageRepo on content.messages.
type MessageRepo struct {
	src Source
}

// NewMessageRepo binds the repository to a query source.
func NewMessageRepo(src Source) *MessageRepo { return &MessageRepo{src: src} }

// q returns queries bound to the pool or the ambient transaction.
func (r *MessageRepo) q(ctx context.Context) *contentrepo.Queries {
	return contentrepo.New(r.src(ctx))
}

// Create inserts one message.
func (r *MessageRepo) Create(ctx context.Context, message domain.Message) (domain.Message, error) {
	row, err := r.q(ctx).CreateMessage(ctx, contentrepo.CreateMessageParams{
		ID: message.ID, ConversationID: message.ConversationID,
		SenderID: message.SenderID, ReceiverID: message.ReceiverID, Body: message.Body,
	})
	if err != nil {
		return domain.Message{}, mapError(err, "create message")
	}
	return toMessage(row), nil
}

// List returns one keyset page ordered created_at DESC, id DESC.
func (r *MessageRepo) List(ctx context.Context, conversationID uuid.UUID,
	before *app.MessageCursor, limit int) ([]domain.Message, error) {
	params := contentrepo.ListMessagesByConversationParams{
		ConversationID: conversationID, PageSize: int32(limit),
	}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
	}
	rows, err := r.q(ctx).ListMessagesByConversation(ctx, params)
	if err != nil {
		return nil, mapError(err, "list messages")
	}
	out := make([]domain.Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, toMessage(row))
	}
	return out, nil
}

// LastBodies returns the newest message body per conversation (preview source).
func (r *MessageRepo) LastBodies(ctx context.Context, conversationIDs []uuid.UUID) (map[uuid.UUID]string, error) {
	bodies := make(map[uuid.UUID]string, len(conversationIDs))
	if len(conversationIDs) == 0 {
		return bodies, nil
	}
	rows, err := r.q(ctx).ListLastMessageBodies(ctx, conversationIDs)
	if err != nil {
		return nil, mapError(err, "list last message bodies")
	}
	for _, row := range rows {
		bodies[row.ConversationID] = row.Body
	}
	return bodies, nil
}

// MarkConversationRead marks every unread message I received; returns the count.
func (r *MessageRepo) MarkConversationRead(ctx context.Context, conversationID, receiverID uuid.UUID) (int64, error) {
	rows, err := r.q(ctx).MarkConversationRead(ctx, contentrepo.MarkConversationReadParams{
		ConversationID: conversationID, ReceiverID: receiverID,
	})
	if err != nil {
		return 0, mapError(err, "mark conversation read")
	}
	return rows, nil
}

// CountUnreadInConversation counts my remaining unread messages in one conversation.
func (r *MessageRepo) CountUnreadInConversation(ctx context.Context, conversationID, receiverID uuid.UUID) (int64, error) {
	count, err := r.q(ctx).CountUnreadConversationMessages(ctx, contentrepo.CountUnreadConversationMessagesParams{
		ConversationID: conversationID, ReceiverID: receiverID,
	})
	if err != nil {
		return 0, mapError(err, "count unread conversation messages")
	}
	return count, nil
}

// CountUnread counts every unread message I received (sidebar badge).
func (r *MessageRepo) CountUnread(ctx context.Context, receiverID uuid.UUID) (int64, error) {
	count, err := r.q(ctx).CountUnreadMessages(ctx, receiverID)
	if err != nil {
		return 0, mapError(err, "count unread messages")
	}
	return count, nil
}

// app.MessageRepo assertion.
var _ app.MessageRepo = (*MessageRepo)(nil)
