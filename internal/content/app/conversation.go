package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// ConversationSummary is a conversation-list row from the caller's viewpoint.
type ConversationSummary struct {
	ID                 uuid.UUID
	PeerID             uuid.UUID
	PeerName           string
	LastMessageAt      *time.Time
	LastMessagePreview *string
	UnreadCount        int
	CreatedAt          time.Time
}

// ConversationPage is one keyset page; Next is nil on the last page.
type ConversationPage struct {
	Items []ConversationSummary
	Next  *ConversationCursor
}

// OpenConversationResult distinguishes get (200) from create (201).
type OpenConversationResult struct {
	Summary ConversationSummary
	Created bool
}

// ConversationReceipt is the mark-read result (idempotent: no unread => 0).
type ConversationReceipt struct {
	Read        int
	UnreadCount int
}

// MessagePage is one keyset page; Next is nil on the last page.
type MessagePage struct {
	Items []domain.Message
	Next  *MessageCursor
}

// ListConversations returns the caller's conversations, newest activity first.
func (s *Service) ListConversations(ctx context.Context, actor authz.Principal, before *ConversationCursor, limit int) (ConversationPage, error) {
	userID, err := actor.UserUUID()
	if err != nil {
		return ConversationPage{}, err
	}
	rows, err := s.conversations.ListByUser(ctx, userID, before, limit+1)
	if err != nil {
		return ConversationPage{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	ids := make([]uuid.UUID, 0, len(rows))
	peers := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
		peers = append(peers, row.PeerID)
	}
	previews, err := s.messages.LastBodies(ctx, ids)
	if err != nil {
		return ConversationPage{}, err
	}
	names, err := s.userNameMap(ctx, peers)
	if err != nil {
		return ConversationPage{}, err
	}
	page := ConversationPage{Items: make([]ConversationSummary, 0, len(rows))}
	for _, row := range rows {
		summary := ConversationSummary{
			ID: row.ID, PeerID: row.PeerID, PeerName: names[row.PeerID],
			LastMessageAt: row.LastMessageAt, UnreadCount: row.UnreadCount, CreatedAt: row.CreatedAt,
		}
		if body, ok := previews[row.ID]; ok {
			preview := domain.Preview(body)
			summary.LastMessagePreview = &preview
		}
		page.Items = append(page.Items, summary)
	}
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		page.Next = &ConversationCursor{
			LastMessageAt: last.LastMessageAt, CreatedAt: last.CreatedAt, ID: last.ID,
		}
	}
	return page, nil
}

// OpenConversation is the get-or-create pair use case (《文化与公告》 #2).
func (s *Service) OpenConversation(ctx context.Context, actor authz.Principal, peerID uuid.UUID) (OpenConversationResult, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return OpenConversationResult{}, err
	}
	if err := domain.ValidatePeer(callerID, peerID); err != nil {
		return OpenConversationResult{}, err
	}
	peer, err := s.validatePeer(ctx, peerID)
	if err != nil {
		return OpenConversationResult{}, err
	}
	userA, userB := domain.NormalizePair(callerID, peerID)
	existing, found, err := s.conversations.GetByPair(ctx, userA, userB)
	if err != nil {
		return OpenConversationResult{}, err
	}
	if found {
		summary, err := s.buildSummary(ctx, existing, peerID, peer.Name, callerID)
		return OpenConversationResult{Summary: summary}, err
	}
	id, err := s.ids.New()
	if err != nil {
		return OpenConversationResult{}, err
	}
	conv, err := s.conversations.GetOrCreatePair(ctx, id, userA, userB)
	if err != nil {
		return OpenConversationResult{}, err
	}
	summary, err := s.buildSummary(ctx, conv, peerID, peer.Name, callerID)
	if err != nil {
		return OpenConversationResult{}, err
	}
	return OpenConversationResult{Summary: summary, Created: conv.ID == id}, nil
}

// buildSummary fills the read-time projections of one conversation. A missing
// preview query result simply leaves LastMessagePreview nil (empty conversation).
func (s *Service) buildSummary(ctx context.Context, conv domain.Conversation,
	peerID uuid.UUID, peerName string, me uuid.UUID) (ConversationSummary, error) {
	summary := ConversationSummary{
		ID: conv.ID, PeerID: peerID, PeerName: peerName,
		LastMessageAt: conv.LastMessageAt, CreatedAt: conv.CreatedAt,
	}
	previews, err := s.messages.LastBodies(ctx, []uuid.UUID{conv.ID})
	if err != nil {
		return ConversationSummary{}, err
	}
	if body, ok := previews[conv.ID]; ok {
		preview := domain.Preview(body)
		summary.LastMessagePreview = &preview
	}
	unread, err := s.messages.CountUnreadInConversation(ctx, conv.ID, me)
	if err != nil {
		return ConversationSummary{}, err
	}
	summary.UnreadCount = int(unread)
	return summary, nil
}

// ListMessages returns one conversation's messages; outsiders get 404.
func (s *Service) ListMessages(ctx context.Context, actor authz.Principal, conversationID uuid.UUID,
	before *MessageCursor, limit int) (MessagePage, error) {
	userID, err := actor.UserUUID()
	if err != nil {
		return MessagePage{}, err
	}
	conv, err := s.conversations.Get(ctx, conversationID)
	if err != nil {
		return MessagePage{}, err
	}
	if _, ok := conv.PeerOf(userID); !ok {
		return MessagePage{}, domain.NotFound("会话不存在。")
	}
	rows, err := s.messages.List(ctx, conversationID, before, limit+1)
	if err != nil {
		return MessagePage{}, err
	}
	page := MessagePage{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		last := page.Items[len(page.Items)-1]
		page.Next = &MessageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// SendMessage stores one message and advances last_message_at in one tx.
func (s *Service) SendMessage(ctx context.Context, actor authz.Principal, conversationID uuid.UUID, rawBody string) (domain.Message, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return domain.Message{}, err
	}
	body, err := domain.ValidateMessageBody(rawBody)
	if err != nil {
		return domain.Message{}, err
	}
	var sent domain.Message
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		conv, err := s.conversations.GetForUpdate(txCtx, conversationID)
		if err != nil {
			return err
		}
		receiver, ok := conv.PeerOf(callerID)
		if !ok {
			return domain.NotFound("会话不存在。")
		}
		id, err := s.ids.New()
		if err != nil {
			return err
		}
		if sent, err = s.messages.Create(txCtx, domain.Message{
			ID: id, ConversationID: conv.ID, SenderID: callerID, ReceiverID: receiver, Body: body,
		}); err != nil {
			return err
		}
		return s.conversations.Touch(txCtx, conv.ID)
	})
	if err != nil {
		return domain.Message{}, err
	}
	return sent, nil
}

// MarkConversationRead marks every unread message I received; repeat calls are
// idempotent (read = 0).
func (s *Service) MarkConversationRead(ctx context.Context, actor authz.Principal, conversationID uuid.UUID) (ConversationReceipt, error) {
	userID, err := actor.UserUUID()
	if err != nil {
		return ConversationReceipt{}, err
	}
	var receipt ConversationReceipt
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		conv, err := s.conversations.GetForUpdate(txCtx, conversationID)
		if err != nil {
			return err
		}
		if _, ok := conv.PeerOf(userID); !ok {
			return domain.NotFound("会话不存在。")
		}
		read, err := s.messages.MarkConversationRead(txCtx, conv.ID, userID)
		if err != nil {
			return err
		}
		unread, err := s.messages.CountUnreadInConversation(txCtx, conv.ID, userID)
		if err != nil {
			return err
		}
		receipt = ConversationReceipt{Read: int(read), UnreadCount: int(unread)}
		return nil
	})
	return receipt, err
}
