// Package app holds CUL use cases and their narrow ports. Repositories are
// implemented in internal/culture/internal/repo (PostgreSQL via sqlc); IAM
// projections come from IAM's app.Reader; tx/clock/ids/audit come from platform.
package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/culture/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
)

// TxRunner runs fn in one PostgreSQL transaction (implemented by *platform/db.DB).
// Nested calls join the ambient transaction, so repositories resolve the tx from ctx.
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}

// IDGenerator mints UUIDv7 ids (implemented by platform/ids.Generator).
type IDGenerator interface {
	New() (uuid.UUID, error)
}

// Clock is the injectable time source (implemented by platform/clock).
type Clock interface {
	Now() time.Time
}

// IAMReader is the cross-domain read port (implemented by iam/app.Reader).
// CUL uses it for author_name snapshots and honor member display names; it must
// never read the iam schema itself (ADR-007).
type IAMReader interface {
	GetUsersByIDs(ctx context.Context, ids []string) ([]iamapp.UserSummary, error)
}

// UserSummary aliases IAM's public projection (no student id, no email).
type UserSummary = iamapp.UserSummary

// ArticleRepo persists culture.articles and its redundant counters.
type ArticleRepo interface {
	Create(ctx context.Context, article domain.Article) (domain.Article, error)
	Get(ctx context.Context, id string) (domain.Article, error)
	GetForUpdate(ctx context.Context, id string) (domain.Article, error)
	ListPublished(ctx context.Context, filter PublishedFilter) ([]domain.Article, error)
	ListForStaff(ctx context.Context, filter StaffFilter) ([]domain.Article, error)
	UpdateContent(ctx context.Context, id string, content domain.ArticleContent) (domain.Article, error)
	UpdateStatus(ctx context.Context, id string, update StatusUpdate) (domain.Article, error)
	SetPinned(ctx context.Context, id string, pinned bool) (domain.Article, error)
	LockPin(ctx context.Context) error
	CountPinnedPublished(ctx context.Context) (int, error)
	// Delete physically removes the row (hard delete, 08 §2.13-6); likes/favorites
	// follow by FK CASCADE and honors.article_id is cleared separately.
	Delete(ctx context.Context, id string) (int64, error)
	ClearHonorArticleRef(ctx context.Context, articleID string) (int64, error)
	CountByStatus(ctx context.Context, status string) (int, error)
	IncLike(ctx context.Context, id string) error
	DecLike(ctx context.Context, id string) error
	IncFavorite(ctx context.Context, id string) error
	DecFavorite(ctx context.Context, id string) error
}

// InteractionRepo persists culture.likes/favorites and the account purger.
type InteractionRepo interface {
	AddLike(ctx context.Context, articleID, userID string) (int64, error)
	RemoveLike(ctx context.Context, articleID, userID string) (int64, error)
	LikeExists(ctx context.Context, articleID, userID string) (bool, error)
	AddFavorite(ctx context.Context, articleID, userID string) (int64, error)
	RemoveFavorite(ctx context.Context, articleID, userID string) (int64, error)
	FavoriteExists(ctx context.Context, articleID, userID string) (bool, error)
	DeleteLikesByUser(ctx context.Context, userID string) (int64, error)
	DeleteFavoritesByUser(ctx context.Context, userID string) (int64, error)
}

// AssetRepo persists culture.assets metadata (files live on disk).
type AssetRepo interface {
	Create(ctx context.Context, asset domain.Asset) (domain.Asset, error)
	Get(ctx context.Context, id string) (domain.Asset, error)
	ListByUploader(ctx context.Context, filter AssetFilter) ([]domain.Asset, error)
	// CountRefs counts the rows still pointing at this asset (article covers and
	// honor certificates); an asset is only deleted when it reaches 0.
	CountRefs(ctx context.Context, id string) (int, error)
	Delete(ctx context.Context, id string) (int64, error)
	// ListOrphansForUpdate locks up to batch unreferenced assets created before the
	// cutoff (the orphan-asset GC candidate set).
	ListOrphansForUpdate(ctx context.Context, createdBefore time.Time, batch int) ([]domain.Asset, error)
	// DeleteIfUnreferenced deletes one asset row only if it is still unreferenced;
	// 0 affected rows means a reference appeared and the row must stay.
	DeleteIfUnreferenced(ctx context.Context, id string) (int64, error)
}

// HonorRepo persists culture.honors.
type HonorRepo interface {
	Create(ctx context.Context, honor domain.Honor) (domain.Honor, error)
	Get(ctx context.Context, id string) (domain.Honor, error)
	List(ctx context.Context, filter HonorFilter) ([]domain.Honor, error)
	Update(ctx context.Context, honor domain.Honor) (domain.Honor, error)
	Delete(ctx context.Context, id string) (int64, error)
}

// StatusUpdate is one review transition payload.
type StatusUpdate struct {
	Status       string
	ReviewerID   string
	RejectReason *string
	PublishedAt  *time.Time
}

// PublishedFilter is the PUBLISHED, non-HONOR keyset page (pinned, sort_at, id).
//
// ViewerID is the optional favorites filter: empty means "no filter", otherwise
// only articles the user has a culture.favorites row for are returned. It does
// not change the sort key or cursor shape (08 §2.13, 附录 J P12).
type PublishedFilter struct {
	Category     string
	Pinned       *bool
	ViewerID     string
	BeforeID     string
	BeforePinned bool
	BeforeSortAt *time.Time
	PageSize     int
}

// StaffFilter is the staff/any-status keyset page (created_at, id).
type StaffFilter struct {
	Status          string
	Category        string
	Pinned          *bool
	BeforeID        string
	BeforeCreatedAt *time.Time
	PageSize        int
}

// AssetFilter is the "my uploads" keyset page (created_at, id).
type AssetFilter struct {
	UploaderID      string
	BeforeID        string
	BeforeCreatedAt *time.Time
	PageSize        int
}

// HonorFilter is the honor wall keyset page (awarded_on, id).
type HonorFilter struct {
	BeforeID        string
	BeforeAwardedOn *time.Time
	PageSize        int
}

// ArticleDetail is an article plus the current user's interaction state.
type ArticleDetail struct {
	Article   domain.Article
	Liked     bool
	Favorited bool
}

// ArticlePage is one keyset page of articles (no total, 00 §5.1 #5).
type ArticlePage struct {
	Items   []domain.Article
	HasMore bool
}

// AssetPage is one keyset page of assets.
type AssetPage struct {
	Items   []domain.Asset
	HasMore bool
}

// HonorView is one honor plus its resolved member display rows.
type HonorView struct {
	Honor   domain.Honor
	Members []domain.HonorMember
}

// HonorPage is one keyset page of honors.
type HonorPage struct {
	Items   []HonorView
	HasMore bool
}

// AssetContent is the binary payload served by GET /api/culture/assets/{id}.
type AssetContent struct {
	Data []byte
	MIME string
	ETag string
}

// LikeState is the idempotent like toggle result.
type LikeState struct {
	Liked     bool
	LikeCount int
}

// FavoriteState is the idempotent favorite toggle result.
type FavoriteState struct {
	Favorited     bool
	FavoriteCount int
}
