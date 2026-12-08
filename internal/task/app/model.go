package app

import (
	"sort"
	"strings"
	"time"

	"jufe-algo/internal/task/internal/domain"
)

// CreateInput is the create/modify payload; domain.Validate normalizes it.
type CreateInput = domain.CreateInput

// TaskView is one task header as returned by the API.
type TaskView struct {
	ID          string
	Title       string
	Description string
	CreatorID   string
	CreatorName string
	CreatorRole string
	Status      string
	StartAt     time.Time
	DueAt       time.Time
	CreatedAt   time.Time
	ArchivedAt  *time.Time
	Expired     bool
	ItemCount   int
	Targets     []TargetView
}

// TargetView is one resolved assignment target.
type TargetView struct {
	Type    string
	ID      string
	Name    string
	Members int
}

// ItemView is one task requirement for the detail page.
type ItemView struct {
	ID          string
	Type        string
	Title       string
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	TargetCount int
	ManualTitle string
	ManualDesc  string
	Sort        int
}

// ItemProgress is one member×item result.
type ItemProgress struct {
	ItemID string
	Done   bool
	Source string
}

// UserProgress is one member's completion state.
type UserProgress struct {
	TaskID     string
	UserID     string
	TotalItems int
	DoneItems  int
	Completed  bool
	Items      []ItemProgress
}

// Detail is the task detail projection.
type Detail struct {
	Task             TaskView
	Items            []ItemView
	Targets          []TargetView
	MyProgress       *UserProgress
	CanManage        bool
	CanManualCheck   bool
	Archived         bool
	TotalMembers     int
	CompletedMembers int
}

// ListRow is one list row; MyProgress is set for scope=mine only.
type ListRow struct {
	Task       TaskView
	MyProgress *UserProgress
}

// ListPage is one keyset page.
type ListPage struct {
	Rows                []ListRow
	NextBeforeCreatedAt *time.Time
	NextBeforeID        string
	HasMore             bool
	// DataSyncedAt is the global OJ watermark shown as "数据同步至 xx".
	DataSyncedAt *time.Time
}

// ListQuery is the list filter (keyset by created_at,id desc).
type ListQuery struct {
	Scope           string
	Status          string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// UpdateResult is the PATCH result: new task + the id that got archived.
type UpdateResult struct {
	Task           TaskView
	ArchivedTaskID string
}

// ArchiveResult is the archive result.
type ArchiveResult struct {
	TaskID     string
	ArchivedAt time.Time
}

// ManualCheckInput confirms/overrides one item of one member.
type ManualCheckInput struct {
	TaskID string
	ItemID string
	UserID string
	Done   bool
	Note   string
}

// ManualCheckResult reports the item state after the write.
type ManualCheckResult struct {
	TaskID string
	ItemID string
	UserID string
	Done   bool
	Source string
}

// TaskStatistics is the aggregate completion view (staff only).
type TaskStatistics struct {
	TaskID           string
	TaskTitle        string
	Status           string
	TotalMembers     int
	CompletedMembers int
	CompletionRate   int
	Items            []ItemStatistics
}

// ItemStatistics is one item's cross-member completion count.
type ItemStatistics struct {
	ItemID string
	Type   string
	Title  string
	Done   int
	Total  int
}

// TargetSummary is a class/team task-completion summary (08 §10.4).
type TargetSummary struct {
	TargetType string
	TargetID   string
	TargetName string
	Rows       []TargetSummaryRow
}

// TargetSummaryRow is one task's counts on one target object.
type TargetSummaryRow struct {
	TaskID         string
	Title          string
	Status         string
	StartAt        time.Time
	DueAt          time.Time
	ItemCount      int
	TotalMembers   int
	DoneMembers    int
	CompletionRate int
}

// percent is the shared 0..100 rounding (half-up) used by totals/statistics.
func percent(done, total int) int { return domain.Percent(done, total) }

// normalizeScope accepts mine (default) / created (08 §2.11: 我收到的 / 我布置的).
func normalizeScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "mine":
		return "mine", nil
	case "created":
		return "created", nil
	default:
		return "", domain.Unprocessable("scope 仅支持 mine/created")
	}
}

// normalizeStatuses maps active/archived/all to the stored status filter.
func normalizeStatuses(raw string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "active":
		return []string{domain.StatusActive}, nil
	case "archived":
		return []string{domain.StatusArchived}, nil
	case "all":
		return []string{domain.StatusActive, domain.StatusArchived}, nil
	default:
		return nil, domain.Unprocessable("status 仅支持 active/archived/all")
	}
}

// normalizeLimit caps a page (default 10, max 50).
func normalizeLimit(limit int) int {
	switch {
	case limit <= 0:
		return 10
	case limit > 50:
		return 50
	default:
		return limit
	}
}

// taskView maps a domain task plus display extras.
func taskView(task domain.Task, creatorName string, now time.Time) TaskView {
	return TaskView{
		ID: task.ID, Title: task.Title, Description: task.Description,
		CreatorID: task.CreatorID, CreatorName: creatorName, CreatorRole: task.CreatorRole,
		Status: task.Status, StartAt: task.StartAt, DueAt: task.DueAt,
		CreatedAt: task.CreatedAt, ArchivedAt: task.ArchivedAt,
		Expired:   task.Status == domain.StatusActive && task.IsExpired(now),
		ItemCount: len(task.Items),
	}
}

// itemViews maps items to the detail projection (stable sort order).
func itemViews(items []domain.Item) []ItemView {
	views := make([]ItemView, 0, len(items))
	for _, item := range items {
		views = append(views, ItemView{
			ID: item.ID, Type: item.Type, Title: item.DisplayTitle(),
			Platform: item.Platform, ProblemKey: item.ProblemKey, ProblemName: item.ProblemName,
			ProblemURL: item.ProblemURL, TargetCount: item.TargetCount,
			ManualTitle: item.ManualTitle, ManualDesc: item.ManualDesc, Sort: item.Sort,
		})
	}
	return views
}

// progressView maps one member's progress; ok=false yields a zero progress.
func progressView(taskID, userID string, items []domain.Item, progress domain.Progress, ok bool) *UserProgress {
	view := &UserProgress{TaskID: taskID, UserID: userID, TotalItems: len(items)}
	if ok {
		view.DoneItems = progress.DoneItems
		view.Completed = progress.Completed
	}
	for _, item := range items {
		entry := ItemProgress{ItemID: item.ID, Source: domain.SourceNone}
		if !ok {
			view.Items = append(view.Items, entry)
			continue
		}
		entry.Done = progress.Done[item.ID]
		if source, found := progress.Source[item.ID]; found {
			entry.Source = source
		}
		view.Items = append(view.Items, entry)
	}
	return view
}

// targetViews maps resolved targets without member counts (create/update reply).
func targetViews(targets []domain.Target) []TargetView {
	return targetViewsFromScope(targets, nil)
}

// targetViewsFromScope maps targets plus their current active member counts.
func targetViewsFromScope(targets []domain.Target, membersByTarget map[string][]string) []TargetView {
	views := make([]TargetView, 0, len(targets))
	for _, target := range targets {
		view := TargetView{Type: target.Type, ID: target.TargetID, Name: target.TargetName}
		if membersByTarget != nil {
			view.Members = len(membersByTarget[targetKey(target.Type, target.TargetID)])
		}
		views = append(views, view)
	}
	return views
}

// snapshotTaskView renders the frozen task header of an archived task.
func snapshotTaskView(snapshot domain.Snapshot) TaskView {
	task := snapshot.Task
	return TaskView{
		ID: task.ID, Title: task.Title, Description: task.Description,
		CreatorID: task.CreatorID, CreatorRole: task.CreatorRole,
		Status: domain.StatusArchived, StartAt: task.StartAt, DueAt: task.DueAt,
		CreatedAt: task.CreatedAt, ArchivedAt: &snapshot.ArchivedAt,
		ItemCount: len(snapshot.Items),
	}
}

// snapshotTargetViews renders the frozen targets of an archived task.
func snapshotTargetViews(snapshot domain.Snapshot) []TargetView {
	views := make([]TargetView, 0, len(snapshot.Targets))
	for _, target := range snapshot.Targets {
		views = append(views, TargetView{Type: target.TargetType, ID: target.TargetID, Name: target.Name})
	}
	return views
}

// completedCount counts members that finished every item.
func completedCount(judgement domain.Judgement) int {
	completed := 0
	for i := range judgement.Members {
		if judgement.Members[i].Completed {
			completed++
		}
	}
	return completed
}

// itemStatistics maps judgement item aggregates to the statistics projection.
func itemStatistics(items []domain.Item, judgement domain.Judgement, total int) []ItemStatistics {
	aggregates := make(map[string]domain.ItemAggregate, len(judgement.Items))
	for _, aggregate := range judgement.Items {
		aggregates[aggregate.ItemID] = aggregate
	}
	stats := make([]ItemStatistics, 0, len(items))
	for _, item := range items {
		stats = append(stats, ItemStatistics{
			ItemID: item.ID, Type: item.Type, Title: item.DisplayTitle(),
			Done: aggregates[item.ID].Done, Total: total,
		})
	}
	return stats
}

// sortMembers keeps member order stable (user id ascending).
func sortMembers(members []domain.Member) {
	sort.Slice(members, func(i, j int) bool { return members[i].UserID < members[j].UserID })
}
