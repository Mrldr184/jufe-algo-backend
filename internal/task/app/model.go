package app

import (
	"math"
	"sort"
	"strings"
	"time"

	"jufe-algo/internal/task/internal/domain"
)

// CreateInput is the create/modify payload; domain.Validate normalizes it.
type CreateInput = domain.CreateInput

// TaskView is the task projection shared by list and detail (contract Task).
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
	UpdatedAt   time.Time
	ArchivedAt  *time.Time
	Expired     bool
	ItemCount   int
	Items       []ItemView
	Targets     []TargetView
	// MyCompleted is nil when the caller is not a member of the task.
	MyCompleted *bool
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

// Detail is the task detail projection (Task plus management hints).
type Detail struct {
	Task             TaskView
	CanManage        bool
	CanManualCheck   bool
	Archived         bool
	TotalMembers     int
	CompletedMembers int
	MyProgress       *UserProgress
}

// ListRow is one list row.
type ListRow struct {
	Task TaskView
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

// ListQuery is the contract list filter (getTasks).
type ListQuery struct {
	Status          string
	TargetType      string
	TargetID        string
	CreatorID       string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// UpdateResult is the PATCH result: new task + the id that got archived.
type UpdateResult struct {
	Task           TaskView
	ArchivedTaskID string
}

// ManualCheckInput confirms/revokes one MANUAL item of one member.
type ManualCheckInput struct {
	TaskID  string
	ItemID  string
	UserID  string
	Checked bool
	Note    string
}

// ManualCheckResult is the idempotent confirmation outcome (contract TaskCheckResult).
type ManualCheckResult struct {
	TaskID    string
	ItemID    string
	UserID    string
	Checked   bool
	CheckedBy string
	CheckedAt *time.Time
	Note      *string
}

// ProgressTotals is the task-level completion counts.
type ProgressTotals struct {
	Done    int
	Total   int
	Percent float32
}

// MemberItemProgress is one member×item cell in the teacher matrix.
type MemberItemProgress struct {
	ItemID string
	Done   bool
	// Checked is nil for non-MANUAL items (contract TaskProgressItem.checked).
	Checked *bool
}

// MemberProgress is one member row of the progress matrix.
type MemberProgress struct {
	UserID   string
	Username string
	Name     string
	// StudentID is only filled for staff callers; nil for everyone else (and for
	// deleted accounts or accounts without a student number).
	StudentID *string
	ClassName string
	TeamName  string
	Done      int
	Total     int
	Percent   float32
	Completed bool
	Items     []MemberItemProgress
}

// TaskProgressView is the full member-progress matrix (contract TaskProgress).
type TaskProgressView struct {
	TaskID       string
	Status       string
	FromSnapshot bool
	GeneratedAt  time.Time
	Totals       ProgressTotals
	Members      []MemberProgress
}

// TaskStatistics is the aggregate completion view (contract TaskStatistics).
type TaskStatistics struct {
	TaskID           string
	TaskTitle        string
	Status           string
	StartAt          time.Time
	DueAt            time.Time
	TotalMembers     int
	CompletedMembers int
	CompletionRate   float32
	Items            []ItemStatistics
	FromSnapshot     bool
	GeneratedAt      time.Time
}

// ItemStatistics is one item's cross-member completion count.
type ItemStatistics struct {
	ItemID string
	Type   string
	Sort   int
	Label  string
	Done   int
}

// TargetSummaryRow is one task's counts on one target object.
type TargetSummaryRow struct {
	TaskID         string
	Title          string
	Status         string
	DueAt          time.Time
	CreatedAt      time.Time
	ItemCount      int
	TotalMembers   int
	DoneMembers    int
	CompletionRate float32
}

// TargetSummaryQuery is the object-summary keyset page query.
type TargetSummaryQuery struct {
	Status          string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// TargetSummaryPage is one object-summary page.
type TargetSummaryPage struct {
	TargetName          string
	Rows                []TargetSummaryRow
	NextBeforeCreatedAt *time.Time
	NextBeforeID        string
	HasMore             bool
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
		return nil, domain.Unprocessable("status 仅支持 ACTIVE/ARCHIVED/ALL")
	}
}

// normalizeLimit caps the contract limit (default 20, max 100).
func normalizeLimit(limit int) int {
	switch {
	case limit <= 0:
		return 20
	case limit > 100:
		return 100
	default:
		return limit
	}
}

// percentFloat renders done/total as a 0..100 percentage rounded to one
// decimal (contract: 保留一位小数, 0 分母为 0).
func percentFloat(done, total int) float32 {
	if total <= 0 {
		return 0
	}
	raw := float64(done) * 100 / float64(total)
	return float32(math.Round(raw*10) / 10)
}

// taskView maps a domain task plus display extras.
func taskView(task domain.Task, creatorName string, now time.Time) TaskView {
	return TaskView{
		ID: task.ID, Title: task.Title, Description: task.Description,
		CreatorID: task.CreatorID, CreatorName: creatorName, CreatorRole: task.CreatorRole,
		Status: task.Status, StartAt: task.StartAt, DueAt: task.DueAt,
		CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt, ArchivedAt: task.ArchivedAt,
		Expired:   task.Status == domain.StatusActive && task.IsExpired(now),
		ItemCount: len(task.Items),
		Items:     itemViews(task.Items),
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
		if ok {
			entry.Done = progress.Done[item.ID]
			if source, found := progress.Source[item.ID]; found {
				entry.Source = source
			}
		}
		view.Items = append(view.Items, entry)
	}
	return view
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
		CreatedAt: task.CreatedAt, UpdatedAt: snapshot.ArchivedAt, ArchivedAt: &snapshot.ArchivedAt,
		ItemCount: len(snapshot.Items),
		Items:     itemViews(snapshotItems(snapshot)),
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
func itemStatistics(items []domain.Item, judgement domain.Judgement) []ItemStatistics {
	aggregates := make(map[string]domain.ItemAggregate, len(judgement.Items))
	for _, aggregate := range judgement.Items {
		aggregates[aggregate.ItemID] = aggregate
	}
	stats := make([]ItemStatistics, 0, len(items))
	for _, item := range items {
		stats = append(stats, ItemStatistics{
			ItemID: item.ID, Type: item.Type, Sort: item.Sort,
			Label: item.DisplayTitle(), Done: aggregates[item.ID].Done,
		})
	}
	return stats
}

// sortMembers keeps member order stable (user id ascending).
func sortMembers(members []domain.Member) {
	sort.Slice(members, func(i, j int) bool { return members[i].UserID < members[j].UserID })
}
