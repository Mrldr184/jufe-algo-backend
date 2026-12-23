package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojkit"
)

// CreateInput is the create/modify payload (one shape for both, 《任务》 #4).
type CreateInput struct {
	Title       string
	Description string
	StartAt     time.Time
	DueAt       time.Time
	Items       []ItemInput
	Targets     []TargetInput
}

// ItemInput is one raw requirement supplied by the caller.
type ItemInput struct {
	Type        string
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	TargetCount *int
	ManualTitle string
	ManualDesc  string
	// Sort is the caller-supplied display order; nil means "array index".
	Sort *int
}

// TargetInput is one raw assignment target.
type TargetInput struct {
	Type string
	ID   string
}

// Draft is the validated, normalized payload ready for insertion.
type Draft struct {
	Title       string
	Description string
	StartAt     time.Time
	DueAt       time.Time
	Items       []ItemDraft
	Targets     []TargetDraft
}

// ItemDraft is one normalized item; TargetCount is only meaningful for COUNT.
type ItemDraft struct {
	Type        string
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	TargetCount int
	ManualTitle string
	ManualDesc  string
	Sort        int
}

// TargetDraft is one normalized target.
type TargetDraft struct {
	Type string
	ID   string
}

// HasManualItem reports whether the draft contains a MANUAL item (staff only).
func (d Draft) HasManualItem() bool {
	for _, item := range d.Items {
		if item.Type == ItemTypeManual {
			return true
		}
	}
	return false
}

// Validate normalizes and validates a create/modify payload (《任务》 #1/#7).
func Validate(in CreateInput) (Draft, error) {
	title, err := validateTitle(in.Title)
	if err != nil {
		return Draft{}, err
	}
	description, err := validateDescription(in.Description)
	if err != nil {
		return Draft{}, err
	}
	if err := validateWindow(in.StartAt, in.DueAt); err != nil {
		return Draft{}, err
	}
	items, err := validateItems(in.Items)
	if err != nil {
		return Draft{}, err
	}
	targets, err := validateTargets(in.Targets)
	if err != nil {
		return Draft{}, err
	}
	return Draft{
		Title: title, Description: description,
		StartAt: in.StartAt, DueAt: in.DueAt,
		Items: items, Targets: targets,
	}, nil
}

func validateTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(title)
	if n == 0 {
		return "", Unprocessable("任务标题不能为空")
	}
	if n > MaxTitleRunes {
		return "", Unprocessable("任务标题不能超过 %d 字", MaxTitleRunes)
	}
	return title, nil
}

func validateDescription(raw string) (string, error) {
	description := strings.TrimSpace(raw)
	if utf8.RuneCountInString(description) > MaxDescriptionRunes {
		return "", Unprocessable("任务说明不能超过 %d 字", MaxDescriptionRunes)
	}
	return description, nil
}

// validateWindow enforces due > start and a span of at most 366 days; expired
// windows are allowed (back-fill), the page only labels them 已过期.
func validateWindow(startAt, dueAt time.Time) error {
	if startAt.IsZero() || dueAt.IsZero() {
		return Unprocessable("任务开始/截止时间不能为空")
	}
	if !dueAt.After(startAt) {
		return Unprocessable("截止时间必须晚于开始时间")
	}
	if dueAt.Sub(startAt) > MaxDuration {
		return Unprocessable("任务时间跨度不能超过 366 天")
	}
	return nil
}

func validateItems(inputs []ItemInput) ([]ItemDraft, error) {
	if len(inputs) == 0 {
		return nil, Unprocessable("任务至少需要一个任务项")
	}
	if len(inputs) > MaxItems {
		return nil, Unprocessable("任务项不能超过 %d 个", MaxItems)
	}
	items := make([]ItemDraft, 0, len(inputs))
	seenProblems := make(map[string]bool, len(inputs))
	for i := range inputs {
		item, err := validateItem(inputs[i], i)
		if err != nil {
			return nil, err
		}
		if item.Type == ItemTypeProblem {
			key := ProblemRef(item.Platform, item.ProblemKey)
			if seenProblems[key] {
				return nil, Unprocessable("同一道题不能重复添加")
			}
			seenProblems[key] = true
		}
		items = append(items, item)
	}
	return items, nil
}

func validateItem(in ItemInput, index int) (ItemDraft, error) {
	var item ItemDraft
	var err error
	switch strings.ToUpper(strings.TrimSpace(in.Type)) {
	case ItemTypeProblem:
		item, err = validateProblemItem(in, index)
	case ItemTypeCount:
		item, err = validateCountItem(in, index)
	case ItemTypeManual:
		item, err = validateManualItem(in, index)
	default:
		return ItemDraft{}, Unprocessable("任务项类型仅支持 PROBLEM/COUNT/MANUAL，收到 %q", in.Type)
	}
	if err != nil {
		return ItemDraft{}, err
	}
	if in.Sort != nil {
		if *in.Sort < 0 {
			return ItemDraft{}, Unprocessable("题项 sort 不能为负数")
		}
		item.Sort = *in.Sort
	}
	return item, nil
}

func validateProblemItem(in ItemInput, index int) (ItemDraft, error) {
	platform, ok := ojkit.PlatformOf(in.Platform)
	if !ok {
		return ItemDraft{}, Unprocessable("指定题必须选择平台")
	}
	if !ojcatalog.SupportsTaskProblem(platform) {
		return ItemDraft{}, Unprocessable("力扣没有完整提交记录，只能用于刷题量或手动项")
	}
	key, ok := ojkit.CanonicalKey(platform, in.ProblemKey)
	if !ok {
		return ItemDraft{}, Unprocessable("指定题必须填写题号")
	}
	if len(key) > MaxProblemKeyLen {
		return ItemDraft{}, Unprocessable("题号过长")
	}
	if in.TargetCount != nil && *in.TargetCount != 0 {
		return ItemDraft{}, Unprocessable("指定题不能设置刷题量")
	}
	name := strings.TrimSpace(in.ProblemName)
	if utf8.RuneCountInString(name) > MaxProblemNameRunes {
		return ItemDraft{}, Unprocessable("题名不能超过 %d 字", MaxProblemNameRunes)
	}
	url := strings.TrimSpace(in.ProblemURL)
	if utf8.RuneCountInString(url) > MaxProblemURLRunes {
		return ItemDraft{}, Unprocessable("题目链接过长")
	}
	return ItemDraft{
		Type:        ItemTypeProblem,
		Platform:    strings.ToUpper(string(platform)),
		ProblemKey:  key,
		ProblemName: name,
		ProblemURL:  url,
		Sort:        index,
	}, nil
}

func validateCountItem(in ItemInput, index int) (ItemDraft, error) {
	if in.TargetCount == nil || *in.TargetCount <= 0 {
		return ItemDraft{}, Unprocessable("刷题量目标必须大于 0")
	}
	if *in.TargetCount > MaxCountTarget {
		return ItemDraft{}, Unprocessable("刷题量目标不能超过 %d", MaxCountTarget)
	}
	if strings.TrimSpace(in.Platform) != "" || strings.TrimSpace(in.ProblemKey) != "" {
		return ItemDraft{}, Unprocessable("刷题量项不限定平台和题号")
	}
	return ItemDraft{Type: ItemTypeCount, TargetCount: *in.TargetCount, Sort: index}, nil
}

func validateManualItem(in ItemInput, index int) (ItemDraft, error) {
	title := strings.TrimSpace(in.ManualTitle)
	n := utf8.RuneCountInString(title)
	if n == 0 {
		return ItemDraft{}, Unprocessable("手动项必须填写标题")
	}
	if n > MaxManualTitleRunes {
		return ItemDraft{}, Unprocessable("手动项标题不能超过 %d 字", MaxManualTitleRunes)
	}
	desc := strings.TrimSpace(in.ManualDesc)
	if utf8.RuneCountInString(desc) > MaxManualDescRunes {
		return ItemDraft{}, Unprocessable("手动项说明不能超过 %d 字", MaxManualDescRunes)
	}
	if in.TargetCount != nil && *in.TargetCount != 0 {
		return ItemDraft{}, Unprocessable("手动项不能设置刷题量")
	}
	return ItemDraft{Type: ItemTypeManual, ManualTitle: title, ManualDesc: desc, Sort: index}, nil
}

func validateTargets(inputs []TargetInput) ([]TargetDraft, error) {
	if len(inputs) == 0 {
		return nil, Unprocessable("任务至少需要一个布置对象")
	}
	if len(inputs) > MaxTargets {
		return nil, Unprocessable("布置对象不能超过 %d 个", MaxTargets)
	}
	targets := make([]TargetDraft, 0, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for _, in := range inputs {
		targetType := strings.ToUpper(strings.TrimSpace(in.Type))
		switch targetType {
		case TargetTypeClass, TargetTypeTeam, TargetTypeUser:
		default:
			return nil, Unprocessable("布置对象类型仅支持 CLASS/TEAM/USER，收到 %q", in.Type)
		}
		id := strings.TrimSpace(in.ID)
		if _, err := uuid.Parse(id); err != nil {
			return nil, Unprocessable("布置对象 ID 非法")
		}
		key := targetType + "|" + id
		if seen[key] {
			continue // 重复目标按 (type,id) 静默去重，避免撞唯一约束（legacy 口径）
		}
		seen[key] = true
		targets = append(targets, TargetDraft{Type: targetType, ID: id})
	}
	return targets, nil
}
