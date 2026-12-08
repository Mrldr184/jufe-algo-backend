package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Bulletin field limits (08 §2.14 #1, openapi BulletinCreateRequest).
const (
	MaxBulletinTitleChars   = 200
	MaxBulletinContentChars = 200000
)

// Bulletin is one content.bulletins row. ContentMD is stored source Markdown;
// the server never renders it.
type Bulletin struct {
	ID         uuid.UUID
	Title      string
	ContentMD  string
	IsPinned   bool
	AuthorID   uuid.UUID
	AuthorName string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ValidateBulletinTitle trims and bounds the title (1..200 characters).
func ValidateBulletinTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "", InvalidArgument("公告标题不能为空。")
	}
	if utf8.RuneCountInString(title) > MaxBulletinTitleChars {
		return "", InvalidArgument("公告标题不能超过 200 个字符。")
	}
	return title, nil
}

// ValidateBulletinContent trims and bounds the Markdown source (1..200000
// characters). Bulletins have no status column, so the body is always required.
func ValidateBulletinContent(raw string) (string, error) {
	content := strings.TrimSpace(raw)
	if content == "" {
		return "", InvalidArgument("公告正文不能为空。")
	}
	if utf8.RuneCountInString(content) > MaxBulletinContentChars {
		return "", InvalidArgument("公告正文不能超过 200000 个字符。")
	}
	return content, nil
}
