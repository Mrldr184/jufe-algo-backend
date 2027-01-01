package app

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// Broadcast scopes accepted by GET /api/broadcasts (openapi enum).
const (
	BroadcastScopeReceived = "received"
	BroadcastScopeSent     = "sent"
)

// broadcastFanOutBatch bounds one unnest INSERT (room for the UUID array param).
const broadcastFanOutBatch = 1000

// CreateBroadcastInput is the send payload (author comes from the session).
type CreateBroadcastInput struct {
	Title string
	Body  string
}

// BroadcastInboxItem is one message-center row.
type BroadcastInboxItem struct {
	Broadcast domain.Broadcast
	ReadAt    *time.Time
}

// BroadcastPage is one keyset page; Next is nil on the last page.
type BroadcastPage struct {
	Items []BroadcastInboxItem
	Next  *BroadcastCursor
}

// BroadcastReadResult carries the (possibly pre-existing) delivery read time.
type BroadcastReadResult struct {
	BroadcastID uuid.UUID
	ReadAt      time.Time
}

// UnreadCounts is the sidebar badge payload.
type UnreadCounts struct {
	Messages   int
	Broadcasts int
	Total      int
}

// CreateBroadcast stores the broadcast and enqueues fan-out in one transaction
// (202 semantics; openapi PostBroadcast).
func (s *Service) CreateBroadcast(ctx context.Context, actor authz.Principal, in CreateBroadcastInput) (domain.Broadcast, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return domain.Broadcast{}, err
	}
	if err := s.authorize(actor, authz.BroadcastSend); err != nil {
		return domain.Broadcast{}, err
	}
	if s.enqueuer == nil {
		return domain.Broadcast{}, problem.ErrInternal("群发作业入队端口未接线。")
	}
	title, err := domain.ValidateBroadcastTitle(in.Title)
	if err != nil {
		return domain.Broadcast{}, err
	}
	body, err := domain.ValidateBroadcastBody(in.Body)
	if err != nil {
		return domain.Broadcast{}, err
	}
	id, err := s.ids.New()
	if err != nil {
		return domain.Broadcast{}, err
	}
	var created domain.Broadcast
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		broadcast, err := s.broadcasts.Create(txCtx, domain.Broadcast{
			ID: id, AuthorID: callerID, AuthorName: actor.Name, Title: title, Body: body,
		})
		if err != nil {
			return err
		}
		created = broadcast
		return s.enqueuer.EnqueueBroadcast(txCtx, broadcast.ID)
	})
	if err != nil {
		return domain.Broadcast{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "content.broadcast.send", "broadcast", created.ID.String(),
		titleDetail(created.Title))
	return created, nil
}

// ListBroadcasts renders the message center: received (default) or sent.
func (s *Service) ListBroadcasts(ctx context.Context, actor authz.Principal, scope string,
	before *BroadcastCursor, limit int) (BroadcastPage, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return BroadcastPage{}, err
	}
	switch scope {
	case "", BroadcastScopeReceived:
		return s.listReceivedBroadcasts(ctx, callerID, before, limit)
	case BroadcastScopeSent:
		if err := s.authorize(actor, authz.BroadcastSend); err != nil {
			return BroadcastPage{}, err
		}
		return s.listSentBroadcasts(ctx, callerID, before, limit)
	default:
		return BroadcastPage{}, problem.ErrInvalid("scope 只允许 received 或 sent。")
	}
}

// listReceivedBroadcasts joins my deliveries (unread-first ordering lives in SQL).
func (s *Service) listReceivedBroadcasts(ctx context.Context, userID uuid.UUID,
	before *BroadcastCursor, limit int) (BroadcastPage, error) {
	rows, err := s.broadcasts.ListReceived(ctx, userID, before, limit+1)
	if err != nil {
		return BroadcastPage{}, err
	}
	page := BroadcastPage{Items: make([]BroadcastInboxItem, 0, len(rows))}
	for i, row := range rows {
		if i == limit {
			break
		}
		page.Items = append(page.Items, BroadcastInboxItem{Broadcast: row.Broadcast, ReadAt: row.ReadAt})
	}
	if len(rows) > limit && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		unread := last.ReadAt == nil
		page.Next = &BroadcastCursor{Unread: &unread, CreatedAt: last.Broadcast.CreatedAt, ID: last.Broadcast.ID}
	}
	return page, nil
}

// listSentBroadcasts shows the caller's own broadcasts (read_at is always nil).
func (s *Service) listSentBroadcasts(ctx context.Context, authorID uuid.UUID,
	before *BroadcastCursor, limit int) (BroadcastPage, error) {
	rows, err := s.broadcasts.ListSent(ctx, authorID, before, limit+1)
	if err != nil {
		return BroadcastPage{}, err
	}
	page := BroadcastPage{Items: make([]BroadcastInboxItem, 0, len(rows))}
	for i, row := range rows {
		if i == limit {
			break
		}
		page.Items = append(page.Items, BroadcastInboxItem{Broadcast: row})
	}
	if len(rows) > limit && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1].Broadcast
		page.Next = &BroadcastCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// MarkBroadcastRead sets my delivery read time; an already-read delivery returns
// its original read_at (idempotent, openapi).
func (s *Service) MarkBroadcastRead(ctx context.Context, actor authz.Principal, broadcastID uuid.UUID) (BroadcastReadResult, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return BroadcastReadResult{}, err
	}
	var result BroadcastReadResult
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := s.broadcasts.MarkDeliveryRead(txCtx, broadcastID, callerID); err != nil {
			return err
		}
		readAt, found, err := s.broadcasts.GetDelivery(txCtx, broadcastID, callerID)
		if err != nil {
			return err
		}
		if !found || readAt == nil {
			return domain.NotFound("群发消息不存在。")
		}
		result = BroadcastReadResult{BroadcastID: broadcastID, ReadAt: *readAt}
		return nil
	})
	if err != nil {
		return BroadcastReadResult{}, err
	}
	return result, nil
}

// UnreadCounts returns the real-time badge counters (messages + broadcasts).
func (s *Service) UnreadCounts(ctx context.Context, actor authz.Principal) (UnreadCounts, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return UnreadCounts{}, err
	}
	messages, err := s.messages.CountUnread(ctx, callerID)
	if err != nil {
		return UnreadCounts{}, err
	}
	broadcasts, err := s.broadcasts.CountUnread(ctx, callerID)
	if err != nil {
		return UnreadCounts{}, err
	}
	return UnreadCounts{
		Messages: int(messages), Broadcasts: int(broadcasts),
		Total: int(messages) + int(broadcasts),
	}, nil
}

// FanOutBroadcast writes delivery rows for every user ACTIVE when the job runs.
// It is idempotent (ON CONFLICT DO NOTHING), so River retries are safe.
func (s *Service) FanOutBroadcast(ctx context.Context, broadcastID string) error {
	id, err := uuid.Parse(broadcastID)
	if err != nil {
		return fmt.Errorf("content: invalid broadcast id %q: %w", broadcastID, err)
	}
	if s.activeUsers == nil {
		return fmt.Errorf("content: active users source is not configured")
	}
	users, err := s.activeUsers.GetActiveUserIDs(ctx)
	if err != nil {
		return fmt.Errorf("content: list active users: %w", err)
	}
	inserted := int64(0)
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		for start := 0; start < len(users); start += broadcastFanOutBatch {
			end := start + broadcastFanOutBatch
			if end > len(users) {
				end = len(users)
			}
			count, err := s.broadcasts.CreateDeliveries(txCtx, id, users[start:end])
			if err != nil {
				return fmt.Errorf("content: insert broadcast deliveries: %w", err)
			}
			inserted += count
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.logger.InfoContext(ctx, "content: broadcast fan-out finished",
		"broadcast_id", id, "recipients", len(users), "inserted", inserted)
	return nil
}

// DeleteUserData is the CNT Purger (《用户与登录》): conversations (messages cascade)
// and my broadcast deliveries, DB-only inside IAM's deletion transaction.
func (s *Service) DeleteUserData(ctx context.Context, userID string) error {
	id, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("content: purge invalid user id %q: %w", userID, err)
	}
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := s.conversations.DeleteByUser(txCtx, id); err != nil {
			return fmt.Errorf("content: purge conversations: %w", err)
		}
		if _, err := s.broadcasts.DeleteDeliveriesByUser(txCtx, id); err != nil {
			return fmt.Errorf("content: purge broadcast deliveries: %w", err)
		}
		return nil
	})
}
