package model

// 二期文化板块模型（spec §9 / 迁移 0010；决策 R11、R12、R18、R20、R22）。
//
// 设计要点：
//   - 文章正文只存 Markdown 源（content_md），后端不渲染；前端负责 marked + DOMPurify；
//   - 审核状态机：draft -> pending -> published/rejected（archived 预留，不在本期流程使用）；
//   - 点赞/收藏是独立关系表，文章行上的 like_count/favorite_count 是事务内维护的冗余计数；
//   - 荣誉墙是结构化记录（culture_honors），成员只存 user_id 数组，展示名由 user 模块补全；
//   - 图片只存元数据，文件本体落在 UPLOAD_DIR/yyyy/mm/<uuid>.<ext>。

import (
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 文章分类（5 栏目，spec §9.1 / R12）。
const (
	CultureCategoryNews    = "news"    // 新闻活动
	CultureCategoryNote    = "note"    // 题解心得
	CultureCategoryGallery = "gallery" // 图集照片
	CultureCategoryHonor   = "honor"   // 荣誉墙关联长文（不出现在普通文章列表）
	CultureCategoryClub    = "club"    // 社团介绍
)

// CultureCategories 是允许写入的全部栏目（顺序与前端 Tab 一致）。
var CultureCategories = []string{
	CultureCategoryNews,
	CultureCategoryNote,
	CultureCategoryGallery,
	CultureCategoryHonor,
	CultureCategoryClub,
}

// IsCultureCategory 判断分类是否合法。
func IsCultureCategory(category string) bool {
	for _, allowed := range CultureCategories {
		if category == allowed {
			return true
		}
	}
	return false
}

// 文章审核状态（spec §9.1）。本期主流程只使用 draft/pending/published/rejected；
// archived 预留给后台管理（B6）后续扩展。
const (
	CultureStatusDraft     = "draft"
	CultureStatusPending   = "pending"
	CultureStatusPublished = "published"
	CultureStatusRejected  = "rejected"
	CultureStatusArchived  = "archived"
)

// CultureStatuses 是允许出现在文章行上的全部状态。
var CultureStatuses = []string{
	CultureStatusDraft,
	CultureStatusPending,
	CultureStatusPublished,
	CultureStatusRejected,
	CultureStatusArchived,
}

// IsCultureStatus 判断状态是否合法。
func IsCultureStatus(status string) bool {
	for _, allowed := range CultureStatuses {
		if status == allowed {
			return true
		}
	}
	return false
}

// CultureArticle 对应 migrations/0010 的 culture_articles 表。
type CultureArticle struct {
	ID            uint        `gorm:"primaryKey"`
	Category      string      `gorm:"column:category;type:varchar(16);not null"`
	Title         string      `gorm:"column:title;type:varchar(200);not null"`
	Summary       string      `gorm:"column:summary;type:varchar(500);not null;default:''"`
	ContentMD     string      `gorm:"column:content_md;type:text;not null;default:''"`
	CoverAssetID  int64       `gorm:"column:cover_asset_id;not null;default:0"`
	Tags          StringArray `gorm:"column:tags;type:text[];not null;default:'{}'"`
	Status        string      `gorm:"column:status;type:varchar(16);not null;default:'pending'"`
	Pinned        bool        `gorm:"column:pinned;not null;default:false"`
	AuthorID      int64       `gorm:"column:author_id;not null"`
	PublishedAt   *time.Time  `gorm:"column:published_at"`
	ReviewerID    int64       `gorm:"column:reviewer_id;not null;default:0"`
	RejectReason  string      `gorm:"column:reject_reason;type:text;not null;default:''"`
	ViewCount     int64       `gorm:"column:view_count;not null;default:0"`
	LikeCount     int         `gorm:"column:like_count;not null;default:0"`
	FavoriteCount int         `gorm:"column:favorite_count;not null;default:0"`
	CreatedAt     time.Time   `gorm:"column:created_at"`
	UpdatedAt     time.Time   `gorm:"column:updated_at"`
}

// TableName 表名固定为 culture_articles。
func (CultureArticle) TableName() string { return "culture_articles" }

// IsPublished 文章是否已发布（未发布文章对外不可见，仅作者/审核角色可见）。
func (a *CultureArticle) IsPublished() bool {
	return a != nil && a.Status == CultureStatusPublished
}

// CultureLike 对应 migrations/0010 的 culture_likes 表。
type CultureLike struct {
	ArticleID int64     `gorm:"column:article_id;primaryKey"`
	UserID    int64     `gorm:"column:user_id;primaryKey"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

// TableName 表名固定为 culture_likes。
func (CultureLike) TableName() string { return "culture_likes" }

// CultureFavorite 对应 migrations/0010 的 culture_favorites 表。
type CultureFavorite struct {
	ArticleID int64     `gorm:"column:article_id;primaryKey"`
	UserID    int64     `gorm:"column:user_id;primaryKey"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

// TableName 表名固定为 culture_favorites。
func (CultureFavorite) TableName() string { return "culture_favorites" }

// CultureHonor 对应 migrations/0010 的 culture_honors 表。
type CultureHonor struct {
	ID                 uint       `gorm:"primaryKey"`
	ContestName        string     `gorm:"column:contest_name;type:varchar(200);not null"`
	AwardLevel         string     `gorm:"column:award_level;type:varchar(32);not null"`
	MemberUserIDs      Int64Array `gorm:"column:member_user_ids;type:bigint[];not null;default:'{}'"`
	AwardDate          *time.Time `gorm:"column:award_date;type:date"`
	CertificateAssetID int64      `gorm:"column:certificate_asset_id;not null;default:0"`
	ArticleID          int64      `gorm:"column:article_id;not null;default:0"`
	Link               string     `gorm:"column:link;type:text;not null;default:''"`
	CreatedBy          int64      `gorm:"column:created_by;not null"`
	CreatedAt          time.Time  `gorm:"column:created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
}

// TableName 表名固定为 culture_honors。
func (CultureHonor) TableName() string { return "culture_honors" }

// CultureAsset 对应 migrations/0010 的 culture_assets 表。
type CultureAsset struct {
	ID           uint      `gorm:"primaryKey"`
	UploaderID   int64     `gorm:"column:uploader_id;not null"`
	StoredName   string    `gorm:"column:stored_name;type:varchar(128);not null"`
	OriginalName string    `gorm:"column:original_name;type:varchar(255);not null;default:''"`
	Mime         string    `gorm:"column:mime;type:varchar(64);not null"`
	SizeBytes    int       `gorm:"column:size_bytes;not null"`
	CreatedAt    time.Time `gorm:"column:created_at"`
}

// TableName 表名固定为 culture_assets。
func (CultureAsset) TableName() string { return "culture_assets" }

// StringArray 是 PostgreSQL TEXT[] 的读写适配（不引入新依赖）。
// 写入时始终使用双引号包裹元素并转义反斜杠/双引号；读取时兼容带引号与不带引号的数组字面量。
type StringArray []string

// Value 实现 driver.Valuer：返回 PostgreSQL 数组字面量。
func (a StringArray) Value() (driver.Value, error) {
	if len(a) == 0 {
		return "{}", nil
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, item := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		escaped := strings.ReplaceAll(item, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
		b.WriteString(escaped)
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String(), nil
}

// Scan 实现 sql.Scanner：解析 PostgreSQL 数组字面量（{a,b,"c,d"}）。
func (a *StringArray) Scan(src any) error {
	if src == nil {
		*a = nil
		return nil
	}
	var raw string
	switch value := src.(type) {
	case string:
		raw = value
	case []byte:
		raw = string(value)
	default:
		return fmt.Errorf("culture: 无法把 %T 扫描为 TEXT[]", src)
	}
	items, err := parsePGTextArray(raw)
	if err != nil {
		return err
	}
	*a = StringArray(items)
	return nil
}

// Int64Array 是 PostgreSQL BIGINT[] 的读写适配（荣誉墙成员 ID 数组）。
type Int64Array []int64

// Value 实现 driver.Valuer：返回 {1,2,3} 形式。
func (a Int64Array) Value() (driver.Value, error) {
	if len(a) == 0 {
		return "{}", nil
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, item := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(item, 10))
	}
	b.WriteByte('}')
	return b.String(), nil
}

// Scan 实现 sql.Scanner：解析 PostgreSQL bigint[] 字面量。
func (a *Int64Array) Scan(src any) error {
	if src == nil {
		*a = nil
		return nil
	}
	var raw string
	switch value := src.(type) {
	case string:
		raw = value
	case []byte:
		raw = string(value)
	default:
		return fmt.Errorf("culture: 无法把 %T 扫描为 BIGINT[]", src)
	}
	texts, err := parsePGTextArray(raw)
	if err != nil {
		return err
	}
	items := make([]int64, 0, len(texts))
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		parsed, parseErr := strconv.ParseInt(text, 10, 64)
		if parseErr != nil {
			return fmt.Errorf("culture: BIGINT[] 元素 %q 不是整数", text)
		}
		items = append(items, parsed)
	}
	*a = Int64Array(items)
	return nil
}

// parsePGTextArray 解析 PostgreSQL 文本数组字面量。
// 兼容：{}、{a,b}、{"a","b"}、带反斜杠转义的引号元素；NULL 元素按空串处理（业务不写入 NULL）。
func parsePGTextArray(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '{' || raw[len(raw)-1] != '}' {
		return nil, fmt.Errorf("culture: 非法 PostgreSQL 数组字面量")
	}
	inner := raw[1 : len(raw)-1]
	if strings.TrimSpace(inner) == "" {
		return []string{}, nil
	}
	items := make([]string, 0)
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r') {
			i++
		}
		if i >= len(inner) {
			break
		}
		if inner[i] == '"' {
			i++
			var b strings.Builder
			for i < len(inner) {
				ch := inner[i]
				if ch == '\\' && i+1 < len(inner) {
					b.WriteByte(inner[i+1])
					i += 2
					continue
				}
				if ch == '"' {
					i++
					break
				}
				b.WriteByte(ch)
				i++
			}
			items = append(items, b.String())
		} else {
			start := i
			for i < len(inner) && inner[i] != ',' {
				i++
			}
			token := strings.TrimSpace(inner[start:i])
			if token == "NULL" {
				items = append(items, "")
			} else {
				items = append(items, token)
			}
		}
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r') {
			i++
		}
		if i < len(inner) && inner[i] == ',' {
			i++
		}
	}
	return items, nil
}
