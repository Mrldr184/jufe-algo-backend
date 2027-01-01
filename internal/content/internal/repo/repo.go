// Package repo adapts content sqlc queries to the CNT app ports.
//
// It owns the content schema only (ADR-007). Every call resolves the ambient
// pgx.Tx from the context, so use cases never pass a transaction explicitly and
// IAM's account deletion can compose the Purger into its own tx (《代码怎么组织》).
package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/content/internal/domain"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
	"jufe-algo/internal/platform/db"
)

// Source resolves the sqlc query handle for the current context: the ambient
// transaction when one is open, the pool otherwise.
type Source func(context.Context) contentrepo.DBTX

// mapError translates a PostgreSQL foreign-key violation into a domain error so
// use cases can render 404 without importing pgx. Other failures stay wrapped
// infrastructure errors (500 at the boundary).
func mapError(err error, op string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return domain.NotFound("引用的数据不存在。")
	}
	return fmt.Errorf("content: %s: %w", op, err)
}

type ReportRepo struct{ database *db.DB }

func NewReportRepo(database *db.DB) *ReportRepo { return &ReportRepo{database: database} }

func (r *ReportRepo) BulletinsCreated(ctx context.Context, from, to time.Time) (int64, error) {
	n, err := contentrepo.New(r.database.Querier(ctx)).ReportBulletinsCreated(ctx, contentrepo.ReportBulletinsCreatedParams{FromAt: from, ToAt: to})
	if err != nil {
		return 0, fmt.Errorf("content report bulletins: %w", err)
	}
	return n, nil
}

// toBulletin maps a content.bulletins row to the domain value.
func toBulletin(row contentrepo.ContentBulletin) domain.Bulletin {
	return domain.Bulletin{
		ID: row.ID, Title: row.Title, ContentMD: row.ContentMd, IsPinned: row.IsPinned,
		AuthorID: row.AuthorID, AuthorName: row.AuthorName,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// toConversation maps a content.conversations row to the domain value.
func toConversation(row contentrepo.ContentConversation) domain.Conversation {
	return domain.Conversation{
		ID: row.ID, UserAID: row.UserAID, UserBID: row.UserBID,
		LastMessageAt: row.LastMessageAt, CreatedAt: row.CreatedAt,
	}
}

// toMessage maps a content.messages row to the domain value.
func toMessage(row contentrepo.ContentMessage) domain.Message {
	return domain.Message{
		ID: row.ID, ConversationID: row.ConversationID,
		SenderID: row.SenderID, ReceiverID: row.ReceiverID,
		Body: row.Body, ReadAt: row.ReadAt, CreatedAt: row.CreatedAt,
	}
}

// toBroadcast maps a content.broadcasts row to the domain value.
func toBroadcast(row contentrepo.ContentBroadcast) domain.Broadcast {
	return domain.Broadcast{
		ID: row.ID, AuthorID: row.AuthorID, AuthorName: row.AuthorName,
		Title: row.Title, Body: row.Body, CreatedAt: row.CreatedAt,
	}
}
