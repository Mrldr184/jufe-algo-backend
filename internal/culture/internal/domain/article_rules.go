package domain

// Pure validation, state-machine and visibility rules for culture.articles
// (08 §2.13, 08 §3). Every function is IO-free and returns a domain error.

import (
	"strings"
	"unicode/utf8"
)

// ValidateTitle enforces title 1..200 runes.
func ValidateTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	length := utf8.RuneCountInString(title)
	if length < 1 || length > MaxTitleRunes {
		return "", Validation("title 长度必须在 1..%d 个字符之间。", MaxTitleRunes)
	}
	return title, nil
}

// ValidateSummary enforces summary <= 500 runes; nil and empty mean "none".
func ValidateSummary(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(value) > MaxSummaryRunes {
		return nil, Validation("summary 不能超过 %d 个字符。", MaxSummaryRunes)
	}
	return &value, nil
}

// ValidateContentMD enforces content_md <= 200000 runes (Markdown source only).
func ValidateContentMD(raw string) (string, error) {
	if utf8.RuneCountInString(raw) > MaxContentRunes {
		return "", Validation("content_md 不能超过 %d 个字符。", MaxContentRunes)
	}
	return raw, nil
}

// ValidateTags enforces at most 10 tags of at most 32 runes each. Values are
// stored verbatim (08 §2.13 #8: no case folding).
func ValidateTags(raw []string) ([]string, error) {
	if len(raw) > MaxTags {
		return nil, Validation("tags 最多 %d 个。", MaxTags)
	}
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		if utf8.RuneCountInString(tag) > MaxTagRunes {
			return nil, Validation("每个 tag 不能超过 %d 个字符。", MaxTagRunes)
		}
		out = append(out, tag)
	}
	return out, nil
}

// ValidateContent validates and normalizes one content block.
func ValidateContent(content ArticleContent) (ArticleContent, error) {
	title, err := ValidateTitle(content.Title)
	if err != nil {
		return ArticleContent{}, err
	}
	summary, err := ValidateSummary(content.Summary)
	if err != nil {
		return ArticleContent{}, err
	}
	body, err := ValidateContentMD(content.ContentMD)
	if err != nil {
		return ArticleContent{}, err
	}
	tags, err := ValidateTags(content.Tags)
	if err != nil {
		return ArticleContent{}, err
	}
	return ArticleContent{Title: title, Summary: summary, ContentMD: body,
		CoverAssetID: content.CoverAssetID, Tags: tags}, nil
}

// CheckContentEditor enforces that only the author edits content fields.
func CheckContentEditor(actorID string, article Article) error {
	if actorID != article.AuthorID {
		return Forbidden("只有作者本人可以修改文章内容。")
	}
	return nil
}

// CheckContentEditable blocks edits to archived articles (delete is final).
func CheckContentEditable(status string) error {
	if status == StatusArchived {
		return FailedPrecondition(ErrInvalidTransition, "已归档文章不能再编辑。")
	}
	return nil
}

// CheckPatchCombination forbids status and content fields in one PATCH
// (project owner ruling: avoids "review while editing" ambiguity).
func CheckPatchCombination(hasStatus, hasContent bool) error {
	if hasStatus && hasContent {
		return Validation("status 不能与内容字段同时提交。")
	}
	return nil
}

// CheckReviewTransition applies the 08 §3 culture_article whitelist:
//
//	DRAFT     -> PENDING | PUBLISHED (staff direct publish)
//	PENDING   -> PUBLISHED | REJECTED
//	REJECTED  -> PENDING (author edit; not reachable through PATCH status)
//	PUBLISHED -> ARCHIVED (delete; not reachable through PATCH status)
func CheckReviewTransition(from, to string) error {
	allowed := false
	switch from {
	case StatusDraft:
		allowed = to == StatusPending || to == StatusPublished
	case StatusPending:
		allowed = to == StatusPublished || to == StatusRejected
	case StatusRejected:
		allowed = to == StatusPending
	case StatusPublished:
		allowed = to == StatusArchived
	}
	if !allowed {
		return FailedPrecondition(ErrInvalidTransition,
			"状态不允许从 %s 迁移到 %s。", from, to)
	}
	return nil
}

// CheckArchive implements the DELETE rule: only PUBLISHED -> ARCHIVED;
// ARCHIVED is idempotent; everything else is 409 (project owner ruling).
func CheckArchive(status string) error {
	switch status {
	case StatusArchived:
		return nil
	case StatusPublished:
		return nil
	default:
		return FailedPrecondition(ErrInvalidTransition,
			"只有已发布文章可以归档，当前状态 %s。", status)
	}
}

// ReviewReason validates the reject_reason pairing for a review action:
//
//	REJECTED requires a non-empty reason (422)
//	PUBLISHED must not carry a reason (422)
func ReviewReason(target string, reason *string) (*string, error) {
	switch target {
	case StatusRejected:
		if reason == nil || strings.TrimSpace(*reason) == "" {
			return nil, Unprocessable(ErrRejectReasonRequired,
				"驳回时必须填写 reject_reason。")
		}
		value := strings.TrimSpace(*reason)
		if utf8.RuneCountInString(value) > MaxSummaryRunes {
			return nil, Validation("reject_reason 不能超过 %d 个字符。", MaxSummaryRunes)
		}
		return &value, nil
	case StatusPublished:
		if reason != nil && strings.TrimSpace(*reason) != "" {
			return nil, Validation("审核通过时不能提交 reject_reason。")
		}
		return nil, nil
	default:
		return nil, Validation("status 只允许 PUBLISHED 或 REJECTED。")
	}
}

// CheckInteractable enforces "only PUBLISHED articles can be liked/favorited"
// (08 §2.13 #3).
func CheckInteractable(status string) error {
	if status != StatusPublished {
		return FailedPrecondition(ErrOnlyPublished, "只有已发布文章可以互动。")
	}
	return nil
}

// CheckViewable enforces the visibility rule: non-PUBLISHED articles are only
// readable by their author and staff; everyone else gets 404 (no existence leak).
func CheckViewable(article Article, actorID string, staff bool) error {
	if article.IsPublished() || article.AuthorID == actorID || staff {
		return nil
	}
	return NotFound("文章不存在。")
}

// CheckPinTarget enforces that pinning only applies to PUBLISHED articles.
func CheckPinTarget(status string) error {
	if status != StatusPublished {
		return FailedPrecondition(ErrInvalidTransition, "只有已发布文章可以置顶。")
	}
	return nil
}

// CheckPinLimit enforces the global 3-pin budget. alreadyPinned is idempotent.
func CheckPinLimit(count int, alreadyPinned bool) error {
	if alreadyPinned {
		return nil
	}
	if count >= MaxPinnedArticles {
		return FailedPrecondition(ErrPinnedLimit,
			"全局最多置顶 %d 篇文章。", MaxPinnedArticles)
	}
	return nil
}
