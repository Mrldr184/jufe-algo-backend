package domain

// Honor wall rules (08 §2.13 #5/#7, 07 §3.8). Pure validation only; member
// display names are resolved by the IAM Reader in the use case.

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Honor limits from the contract (CultureHonorCreateRequest/PatchRequest).
const (
	MaxContestNameRunes = 200
	MaxAwardLevelRunes  = 100
	MaxHonorMembers     = 20
	MaxLinkRunes        = 512
)

// Honor is the domain projection of culture.honors.
type Honor struct {
	ID                 string
	ContestName        string
	AwardLevel         string
	MemberUserIDs      []string
	AwardedOn          *time.Time
	CertificateAssetID *string
	ArticleID          *string
	Link               *string
	CreatedBy          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// HonorMember is one display row (name nil when the user no longer exists).
type HonorMember struct {
	UserID string
	Name   *string
}

// ValidateContestName enforces 1..200 runes.
func ValidateContestName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	length := utf8.RuneCountInString(name)
	if length < 1 || length > MaxContestNameRunes {
		return "", Validation("contest_name 长度必须在 1..%d 个字符之间。", MaxContestNameRunes)
	}
	return name, nil
}

// ValidateAwardLevel enforces <= 100 runes; an empty string means "not filled".
func ValidateAwardLevel(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > MaxAwardLevelRunes {
		return "", Validation("award_level 不能超过 %d 个字符。", MaxAwardLevelRunes)
	}
	return value, nil
}

// ValidateMemberIDs enforces <= 20 member ids (empty means "no members").
func ValidateMemberIDs(ids []string) ([]string, error) {
	if len(ids) > MaxHonorMembers {
		return nil, Validation("member_user_ids 最多 %d 个。", MaxHonorMembers)
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, Validation("member_user_ids 不能包含空值。")
		}
		out = append(out, id)
	}
	return out, nil
}

// ValidateLink only allows http/https URLs (08 §2.13); empty means "none".
func ValidateLink(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(value) > MaxLinkRunes {
		return nil, Validation("link 不能超过 %d 个字符。", MaxLinkRunes)
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return nil, Validation("link 必须是合法的 http/https 地址。")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return nil, Validation("link 只允许 http 或 https。")
	}
	return &value, nil
}

// CheckHonorReferences reports whether logical references resolve. The use
// case supplies the probe results because the domain performs no IO.
func CheckHonorReferences(certificateAssetExists, articleExists bool) error {
	if !certificateAssetExists {
		return Unprocessable(ErrUnprocessable, "certificate_asset_id 引用的图片不存在。")
	}
	if !articleExists {
		return Unprocessable(ErrUnprocessable, "article_id 引用的荣誉长文不存在。")
	}
	return nil
}
