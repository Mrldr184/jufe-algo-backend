package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Broadcast field limits (08 §2.14 #3, openapi BroadcastCreateRequest).
const (
	MaxBroadcastTitleChars = 200
	MaxBroadcastBodyChars  = 20000
)

// Broadcast is one content.broadcasts row. Body is stored Markdown source.
type Broadcast struct {
	ID         uuid.UUID
	AuthorID   uuid.UUID
	AuthorName string
	Title      string
	Body       string
	CreatedAt  time.Time
}

// ValidateBroadcastTitle trims and bounds the title (1..200 characters).
func ValidateBroadcastTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "", InvalidArgument("群发标题不能为空。")
	}
	if utf8.RuneCountInString(title) > MaxBroadcastTitleChars {
		return "", InvalidArgument("群发标题不能超过 200 个字符。")
	}
	return title, nil
}

// ValidateBroadcastBody trims and bounds the Markdown body (1..20000 characters).
func ValidateBroadcastBody(raw string) (string, error) {
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", InvalidArgument("群发正文不能为空。")
	}
	if utf8.RuneCountInString(body) > MaxBroadcastBodyChars {
		return "", InvalidArgument("群发正文不能超过 20000 个字符。")
	}
	return body, nil
}
