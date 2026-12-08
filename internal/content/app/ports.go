// Package app holds the CNT use cases (bulletins, private conversations,
// broadcasts) and their narrow ports. Every collaborator is injected: repos,
// IAM's cross-domain Reader, the audit writer, the transaction runner and the
// River enqueue seam. No package-level state, no init (附录 I §1).
package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/content/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
)

// UserSummary is IAM's cross-domain user projection. It is an alias (never a
// local copy) so the two sides cannot drift.
type UserSummary = iamapp.UserSummary

// IdentityReader loads user summaries by id (implemented by *iamapp.Reader).
type IdentityReader interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
}

// ActiveUsersSource lists ACTIVE, non-deleted user ids. The broadcast fan-out
// calls it when the River job runs, not when the broadcast is created.
type ActiveUsersSource interface {
	GetActiveUserIDs(ctx context.Context) ([]uuid.UUID, error)
}

// BroadcastEnqueuer inserts the fan-out River job inside the caller's ambient
// transaction (08 §2.14 #3: broadcasts row + enqueue in one tx). Implementations
// must fail when no ambient tx is present instead of opening a second one.
type BroadcastEnqueuer interface {
	EnqueueBroadcast(ctx context.Context, broadcastID uuid.UUID) error
}

// TxRunner runs fn in one PostgreSQL transaction (implemented by *platform/db.DB).
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}

// Clock is the injectable time source.
type Clock interface {
	Now() time.Time
}

// IDs mints UUIDv7 primary keys (implemented by *platform/ids.Generator).
type IDs interface {
	New() (uuid.UUID, error)
}

// AuditWriter is the ADM audit port (ADR-009); it must not join the caller's tx.
type AuditWriter interface {
	Write(ctx context.Context, entry audit.Entry) error
}

// Purger deletes one user's CNT rows (08 §2.18). It is DB-only, idempotent and
// runs inside IAM's account-deletion transaction.
type Purger interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// BulletinCursor is the keyset position of (is_pinned, created_at, id).
type BulletinCursor struct {
	IsPinned  bool
	CreatedAt time.Time
	ID        uuid.UUID
}

// ConversationCursor is the keyset position of
// (last_message_at NULLS LAST, created_at, id).
type ConversationCursor struct {
	LastMessageAt *time.Time
	CreatedAt     time.Time
	ID            uuid.UUID
}

// MessageCursor is the keyset position of (created_at, id).
type MessageCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// BroadcastCursor is the keyset position of (unread, created_at, id) for the
// received inbox; sent pages use CreatedAt/ID only (Unread nil).
type BroadcastCursor struct {
	Unread    *bool
	CreatedAt time.Time
	ID        uuid.UUID
}

// BulletinRepo persists content.bulletins.
type BulletinRepo interface {
	Create(ctx context.Context, bulletin domain.Bulletin) (domain.Bulletin, error)
	Get(ctx context.Context, id uuid.UUID) (domain.Bulletin, error)
	List(ctx context.Context, before *BulletinCursor, limit int) ([]domain.Bulletin, error)
	Update(ctx context.Context, bulletin domain.Bulletin) (domain.Bulletin, error)
	Delete(ctx context.Context, id uuid.UUID) (bool, error)
}

// ConversationRow is one conversation-list row (peer projection + unread count).
type ConversationRow struct {
	ID            uuid.UUID
	PeerID        uuid.UUID
	LastMessageAt *time.Time
	CreatedAt     time.Time
	UnreadCount   int
}

// ConversationRepo persists content.conversations.
type ConversationRepo interface {
	Get(ctx context.Context, id uuid.UUID) (domain.Conversation, error)
	GetForUpdate(ctx context.Context, id uuid.UUID) (domain.Conversation, error)
	GetByPair(ctx context.Context, userA, userB uuid.UUID) (domain.Conversation, bool, error)
	GetOrCreatePair(ctx context.Context, id, userA, userB uuid.UUID) (domain.Conversation, error)
	ListByUser(ctx context.Context, userID uuid.UUID, before *ConversationCursor, limit int) ([]ConversationRow, error)
	Touch(ctx context.Context, id uuid.UUID) error
	DeleteByUser(ctx context.Context, userID uuid.UUID) (int64, error)
}

// MessageRepo persists content.messages.
type MessageRepo interface {
	Create(ctx context.Context, message domain.Message) (domain.Message, error)
	List(ctx context.Context, conversationID uuid.UUID, before *MessageCursor, limit int) ([]domain.Message, error)
	LastBodies(ctx context.Context, conversationIDs []uuid.UUID) (map[uuid.UUID]string, error)
	MarkConversationRead(ctx context.Context, conversationID, receiverID uuid.UUID) (int64, error)
	CountUnreadInConversation(ctx context.Context, conversationID, receiverID uuid.UUID) (int64, error)
	CountUnread(ctx context.Context, receiverID uuid.UUID) (int64, error)
}

// BroadcastInboxRow is one message-center row (broadcast + my delivery state).
type BroadcastInboxRow struct {
	Broadcast domain.Broadcast
	ReadAt    *time.Time
}

// BroadcastRepo persists content.broadcasts and content.broadcast_deliveries.
type BroadcastRepo interface {
	Create(ctx context.Context, broadcast domain.Broadcast) (domain.Broadcast, error)
	CreateDeliveries(ctx context.Context, broadcastID uuid.UUID, userIDs []uuid.UUID) (int64, error)
	ListReceived(ctx context.Context, userID uuid.UUID, before *BroadcastCursor, limit int) ([]BroadcastInboxRow, error)
	ListSent(ctx context.Context, authorID uuid.UUID, before *BroadcastCursor, limit int) ([]domain.Broadcast, error)
	MarkDeliveryRead(ctx context.Context, broadcastID, userID uuid.UUID) (int64, error)
	GetDelivery(ctx context.Context, broadcastID, userID uuid.UUID) (*time.Time, bool, error)
	CountUnread(ctx context.Context, userID uuid.UUID) (int64, error)
	DeleteDeliveriesByUser(ctx context.Context, userID uuid.UUID) (int64, error)
}
