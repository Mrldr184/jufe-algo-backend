package domain

// Article is the CUL projection of culture.articles (《数据长什么样》, 《文化与公告》).
// It carries no SQL and no HTTP: repo converts rows into this shape and the
// HTTP adapter converts it into generated contract types.

import "time"

// Article statuses mirror the culture.articles.status CHECK (《接口怎么走》).
const (
	StatusDraft     = "DRAFT"
	StatusPending   = "PENDING"
	StatusPublished = "PUBLISHED"
	StatusRejected  = "REJECTED"
	StatusArchived  = "ARCHIVED"
)

// Categories mirror the culture.articles.category CHECK (《文化与公告》 #7).
const (
	CategoryNews    = "NEWS"
	CategoryNote    = "NOTE"
	CategoryGallery = "GALLERY"
	CategoryHonor   = "HONOR"
	CategoryClub    = "CLUB"
)

// Content limits (《文化与公告》 #8, contract CultureArticleCreateRequest).
const (
	MaxTitleRunes   = 200
	MaxSummaryRunes = 500
	MaxContentRunes = 200000
	MaxTags         = 10
	MaxTagRunes     = 32
	// MaxPinnedArticles is the global pin budget (《文化与公告》 #2).
	MaxPinnedArticles = 3
)

// FavoriteMe is the only accepted value of the list's favorited filter
// (private.yaml getCultureArticles, 《页面与路由》 P12): "my favorites", nothing else.
const FavoriteMe = "me"

// Article is the domain projection handed between repo, use cases and HTTP.
type Article struct {
	ID            string
	Category      string
	Status        string
	Title         string
	Summary       *string
	ContentMD     string
	CoverAssetID  *string
	AuthorID      string
	AuthorName    string
	Pinned        bool
	PublishedAt   *time.Time
	ReviewerID    *string
	RejectReason  *string
	ViewCount     int
	LikeCount     int
	FavoriteCount int
	Tags          []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// SortAt is the published-list sort key (COALESCE(published_at, created_at));
	// it is only populated by ListPublished and never leaves the server.
	SortAt *time.Time
}

// IsPublished reports whether the article is publicly visible.
func (a Article) IsPublished() bool { return a.Status == StatusPublished }

// IsArchived reports whether the article was deleted (archived).
func (a Article) IsArchived() bool { return a.Status == StatusArchived }

// ArticleContent is the editable content block (title/summary/body/cover/tags).
type ArticleContent struct {
	Title        string
	Summary      *string
	ContentMD    string
	CoverAssetID *string
	Tags         []string
}

// ValidateCategory validates a create/patch category (HONOR is allowed here).
func ValidateCategory(raw string) (string, error) {
	switch raw {
	case CategoryNews, CategoryNote, CategoryGallery, CategoryHonor, CategoryClub:
		return raw, nil
	default:
		return "", Validation("category 必须是 NEWS/NOTE/GALLERY/HONOR/CLUB 之一。")
	}
}

// ValidateListCategory validates a list filter; HONOR is rejected with 400
// because it only exists as a long-form container for honor entries.
func ValidateListCategory(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw == CategoryHonor {
		return "", InvalidArgument("HONOR 只作为荣誉墙条目的关联长文，不能作为文章列表筛选。")
	}
	if _, err := ValidateCategory(raw); err != nil {
		return "", InvalidArgument("category 参数不合法。")
	}
	return raw, nil
}

// ValidateListStatus validates a list status filter (DRAFT is never listable).
func ValidateListStatus(raw string) (string, error) {
	switch raw {
	case "", StatusPublished, StatusPending, StatusRejected, StatusArchived:
		return raw, nil
	default:
		return "", InvalidArgument("status 参数不合法。")
	}
}

// ValidateListFavorited validates the favorited list filter ("" = no filter).
// The generated enum type does not validate itself, so this is the only gate:
// any value other than "me" is 400 INVALID_ARGUMENT (contract description).
func ValidateListFavorited(raw string) (string, error) {
	switch raw {
	case "", FavoriteMe:
		return raw, nil
	default:
		return "", InvalidArgument("favorited 只接受 me。")
	}
}

// ValidateReviewTarget validates the PATCH status target enum.
func ValidateReviewTarget(raw string) (string, error) {
	switch raw {
	case StatusPublished, StatusRejected:
		return raw, nil
	default:
		return "", Validation("status 只允许 PUBLISHED 或 REJECTED。")
	}
}
