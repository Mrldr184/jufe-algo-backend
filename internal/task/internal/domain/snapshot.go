package domain

import (
	"encoding/json"
	"fmt"
	"time"
)

// Snapshot is the frozen archive payload stored in task.task_archives.snapshot
// (《数据长什么样》). It is the ONLY source for ARCHIVED statistics/progress/summary:
// no re-judging and no member re-resolution happens after archiving (R-W4-4).
//
// Structure: the 《数据长什么样》 keys (archived_at/algorithm_version/targets/members/
// items/totals) plus task identity (task) and per-member detail
// (member_progress) — the latter is required because the archived progress
// endpoint must answer "did user X finish item Y" from the snapshot alone.
type Snapshot struct {
	ArchivedAt       time.Time                `json:"archived_at"`
	AlgorithmVersion string                   `json:"algorithm_version"`
	Task             SnapshotTask             `json:"task"`
	Targets          []SnapshotTarget         `json:"targets"`
	Members          []SnapshotMember         `json:"members"`
	Items            []SnapshotItem           `json:"items"`
	MemberProgress   []SnapshotMemberProgress `json:"member_progress"`
	Totals           Totals                   `json:"totals"`
}

// SnapshotTask freezes the task header at archive time.
type SnapshotTask struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	CreatorID   string    `json:"creator_id"`
	CreatorRole string    `json:"creator_role"`
	StartAt     time.Time `json:"start_at"`
	DueAt       time.Time `json:"due_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// SnapshotTarget freezes one assignment target (and its display name).
type SnapshotTarget struct {
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Name       string `json:"name"`
}

// SnapshotMember freezes one resolved active member.
type SnapshotMember struct {
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	ClassID  string `json:"class_id,omitempty"`
	TeamID   string `json:"team_id,omitempty"`
}

// SnapshotItem freezes one item plus its cross-member progress counts.
type SnapshotItem struct {
	ItemID      string             `json:"item_id"`
	Type        string             `json:"type"`
	Platform    string             `json:"platform,omitempty"`
	ProblemKey  string             `json:"problem_key,omitempty"`
	ProblemName string             `json:"problem_name,omitempty"`
	ProblemURL  string             `json:"problem_url,omitempty"`
	TargetCount int                `json:"target_count,omitempty"`
	ManualTitle string             `json:"manual_title,omitempty"`
	ManualDesc  string             `json:"manual_desc,omitempty"`
	Progress    SnapshotItemResult `json:"progress"`
}

// SnapshotItemResult is one item's aggregate at archive time.
type SnapshotItemResult struct {
	Done    int `json:"done"`
	Checked int `json:"checked"`
}

// SnapshotMemberProgress freezes one member's per-item result.
type SnapshotMemberProgress struct {
	UserID    string               `json:"user_id"`
	Done      int                  `json:"done"`
	Total     int                  `json:"total"`
	Completed bool                 `json:"completed"`
	Items     []SnapshotMemberItem `json:"items"`
}

// SnapshotMemberItem is one member×item result (manual overrides auto).
type SnapshotMemberItem struct {
	ItemID string `json:"item_id"`
	Done   bool   `json:"done"`
	Source string `json:"source"`
}

// BuildSnapshot freezes a judged task. task must carry Items and Targets.
func BuildSnapshot(task Task, members []Member, judgement Judgement, archivedAt time.Time) Snapshot {
	snapshot := Snapshot{
		ArchivedAt:       archivedAt.UTC(),
		AlgorithmVersion: SnapshotAlgorithmVersion,
		Task: SnapshotTask{
			ID: task.ID, Title: task.Title, Description: task.Description,
			CreatorID: task.CreatorID, CreatorRole: task.CreatorRole,
			StartAt: task.StartAt, DueAt: task.DueAt, CreatedAt: task.CreatedAt,
		},
		Targets:        snapshotTargets(task.Targets),
		Members:        snapshotMembers(members),
		Items:          make([]SnapshotItem, 0, len(task.Items)),
		MemberProgress: make([]SnapshotMemberProgress, 0, len(members)),
		Totals:         judgement.Totals,
	}
	aggregates := aggregateIndex(judgement.Items)
	for _, item := range task.Items {
		snapshot.Items = append(snapshot.Items, SnapshotItem{
			ItemID: item.ID, Type: item.Type, Platform: item.Platform,
			ProblemKey: item.ProblemKey, ProblemName: item.ProblemName,
			ProblemURL: item.ProblemURL, TargetCount: item.TargetCount,
			ManualTitle: item.ManualTitle, ManualDesc: item.ManualDesc,
			Progress: SnapshotItemResult{
				Done: aggregates[item.ID].Done, Checked: aggregates[item.ID].Checked,
			},
		})
	}
	for i := range judgement.Members {
		snapshot.MemberProgress = append(snapshot.MemberProgress, snapshotMemberProgress(judgement.Members[i]))
	}
	for _, member := range members {
		if _, ok := judgement.ProgressOf(member.UserID); !ok {
			// Members without a judgement row (empty member list edge) still
			// appear in members[]; their progress stays zero.
			snapshot.MemberProgress = append(snapshot.MemberProgress, SnapshotMemberProgress{
				UserID: member.UserID, Total: len(task.Items), Items: []SnapshotMemberItem{},
			})
		}
	}
	return snapshot
}

func snapshotTargets(targets []Target) []SnapshotTarget {
	out := make([]SnapshotTarget, 0, len(targets))
	for _, target := range targets {
		out = append(out, SnapshotTarget{TargetType: target.Type, TargetID: target.TargetID, Name: target.TargetName})
	}
	return out
}

func snapshotMembers(members []Member) []SnapshotMember {
	out := make([]SnapshotMember, 0, len(members))
	for _, member := range members {
		out = append(out, SnapshotMember{
			UserID: member.UserID, Username: member.Username, Name: member.Name,
			ClassID: member.ClassID, TeamID: member.TeamID,
		})
	}
	return out
}

func aggregateIndex(items []ItemAggregate) map[string]ItemAggregate {
	out := make(map[string]ItemAggregate, len(items))
	for _, item := range items {
		out[item.ItemID] = item
	}
	return out
}

func snapshotMemberProgress(progress Progress) SnapshotMemberProgress {
	items := make([]SnapshotMemberItem, 0, progress.TotalItems)
	for itemID, done := range progress.Done {
		source := progress.Source[itemID]
		items = append(items, SnapshotMemberItem{ItemID: itemID, Done: done, Source: source})
	}
	// Map iteration is unordered; stable order keeps the JSONB digest deterministic.
	sortSnapshotItems(items)
	return SnapshotMemberProgress{
		UserID: progress.UserID, Done: progress.DoneItems,
		Total: progress.TotalItems, Completed: progress.Completed, Items: items,
	}
}

func sortSnapshotItems(items []SnapshotMemberItem) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].ItemID < items[j-1].ItemID; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// ParseSnapshot decodes and version-checks a stored snapshot.
func ParseSnapshot(raw []byte) (Snapshot, error) {
	snapshot := Snapshot{}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("task: decode snapshot: %w", err)
	}
	if snapshot.AlgorithmVersion != SnapshotAlgorithmVersion {
		return Snapshot{}, fmt.Errorf("task: unsupported snapshot algorithm version %q", snapshot.AlgorithmVersion)
	}
	return snapshot, nil
}

// MemberCount returns the number of frozen members.
func (s Snapshot) MemberCount() int { return len(s.Members) }

// CompletedCount returns how many frozen members had finished everything.
func (s Snapshot) CompletedCount() int {
	completed := 0
	for i := range s.MemberProgress {
		if s.MemberProgress[i].Completed {
			completed++
		}
	}
	return completed
}

// ProgressOf reconstructs one member's progress from the snapshot.
func (s Snapshot) ProgressOf(userID string) (Progress, bool) {
	for i := range s.MemberProgress {
		member := s.MemberProgress[i]
		if member.UserID != userID {
			continue
		}
		progress := Progress{
			UserID: userID, TotalItems: member.Total, DoneItems: member.Done,
			Completed: member.Completed,
			Done:      make(map[string]bool, len(member.Items)),
			Source:    make(map[string]string, len(member.Items)),
		}
		for _, item := range member.Items {
			progress.Done[item.ItemID] = item.Done
			progress.Source[item.ItemID] = item.Source
		}
		return progress, true
	}
	return Progress{UserID: userID}, false
}

// ItemAggregateOf returns one frozen item's counts (zero value when missing).
func (s Snapshot) ItemAggregateOf(itemID string) ItemAggregate {
	for i := range s.Items {
		if s.Items[i].ItemID == itemID {
			return ItemAggregate{ItemID: itemID, Done: s.Items[i].Progress.Done, Checked: s.Items[i].Progress.Checked}
		}
	}
	return ItemAggregate{ItemID: itemID}
}
