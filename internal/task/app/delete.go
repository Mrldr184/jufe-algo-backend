package app

import (
	"context"
	"strings"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/internal/task/internal/domain"
)

// Task hard delete (《任务》).
//
// One physical DELETE removes the task; the four child tables follow by
// ON DELETE CASCADE (task_items, task_targets, task_checks via the composite
// (task_id,item_id) FK, task_archives). Nothing blocks the delete: there is no
// cross-schema foreign key into task.*, and export_jobs only keeps the target id.
//
// A hard delete cannot be undone, so the audit row is the only trace: the digest
// is computed BEFORE the row disappears and written AFTER the transaction commits.
// Idempotency is 404 (a deleted row cannot be told apart from one that never
// existed) and there is deliberately no 409: state, manual checks and running
// exports are all allowed (《导出》 turns a racing export into FAILED later).

// DeleteDigest is the audit payload of one deletion.
//
// It is deliberately small: item/target identities plus counts, no member list,
// no student numbers, no confirmation notes (ops.operation_logs keeps no PII).
type DeleteDigest struct {
	Title         string               `json:"title"`
	Status        string               `json:"status"`
	CreatorID     string               `json:"creatorId"`
	CreatorRole   string               `json:"creatorRole"`
	StartAt       time.Time            `json:"startAt"`
	DueAt         time.Time            `json:"dueAt"`
	CreatedAt     time.Time            `json:"createdAt"`
	ArchivedAt    *time.Time           `json:"archivedAt,omitempty"`
	Counts        DeleteCounts         `json:"counts"`
	ItemTypes     map[string]int       `json:"itemTypes"`
	Items         []DeleteItem         `json:"items"`
	Targets       []DeleteTarget       `json:"targets"`
	ArchiveTotals *DeleteArchiveTotals `json:"archiveTotals,omitempty"`
}

// DeleteCounts is how many child rows disappear with the task.
type DeleteCounts struct {
	Items   int `json:"items"`
	Targets int `json:"targets"`
	Checks  int `json:"checks"`
}

// DeleteItem keeps one item's identity (no problem URL, no member data).
type DeleteItem struct {
	Type        string `json:"type"`
	Platform    string `json:"platform,omitempty"`
	ProblemKey  string `json:"problemKey,omitempty"`
	ProblemName string `json:"problemName,omitempty"`
	TargetCount int    `json:"targetCount,omitempty"`
	ManualTitle string `json:"manualTitle,omitempty"`
}

// DeleteTarget keeps one assignment target (type + id + display name only).
type DeleteTarget struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DeleteArchiveTotals is the frozen completion an ARCHIVED task loses.
type DeleteArchiveTotals struct {
	Done    int `json:"done"`
	Total   int `json:"total"`
	Percent int `json:"percent"`
}

// Delete removes one task outright and returns the audit digest.
func (s *Service) Delete(ctx context.Context, actor authz.Principal, taskID, confirmTitle string) (DeleteDigest, error) {
	var digest DeleteDigest
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		task, err := s.tasks.Lock(ctx, taskID)
		if err != nil {
			return err
		}
		// Authorize before comparing the title: an unauthorized caller must not
		// learn whether the title they sent matches (403, never 422).
		if err := s.authorizeManage(actor, task); err != nil {
			return err
		}
		if strings.TrimSpace(confirmTitle) != task.Title {
			return domain.Unprocessable("确认标题与任务标题不一致")
		}
		computed, err := s.deleteDigest(ctx, task)
		if err != nil {
			return err
		}
		digest = computed
		ok, err := s.tasks.Delete(ctx, taskID)
		if err != nil {
			return err
		}
		if !ok {
			// Concurrent delete: the row was already gone after the lock.
			return domain.NotFound("任务不存在")
		}
		return nil
	})
	if err != nil {
		return DeleteDigest{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{
		Action: "task.delete", TargetType: "task", TargetID: taskID, Detail: digest,
	})
	return digest, nil
}

// deleteDigest snapshots what the cascade is about to remove.
func (s *Service) deleteDigest(ctx context.Context, task domain.Task) (DeleteDigest, error) {
	items, err := s.items.ListByTask(ctx, task.ID)
	if err != nil {
		return DeleteDigest{}, err
	}
	targets, err := s.targets.ListByTask(ctx, task.ID)
	if err != nil {
		return DeleteDigest{}, err
	}
	checks, err := s.checks.CountByTask(ctx, task.ID)
	if err != nil {
		return DeleteDigest{}, err
	}
	named, err := s.targetDigest(ctx, targets)
	if err != nil {
		return DeleteDigest{}, err
	}
	digest := DeleteDigest{
		Title: task.Title, Status: task.Status,
		CreatorID: task.CreatorID, CreatorRole: task.CreatorRole,
		StartAt: task.StartAt, DueAt: task.DueAt, CreatedAt: task.CreatedAt,
		ArchivedAt: task.ArchivedAt,
		Counts:     DeleteCounts{Items: len(items), Targets: len(targets), Checks: int(checks)},
		ItemTypes:  itemTypeCounts(items),
		Items:      deleteItems(items),
		Targets:    named,
	}
	totals, archivedAt, err := s.archivedTotals(ctx, task.ID)
	if err != nil {
		return DeleteDigest{}, err
	}
	if archivedAt != nil {
		digest.ArchivedAt = archivedAt
	}
	digest.ArchiveTotals = totals
	return digest, nil
}

// archivedTotals copies an ARCHIVED task's frozen completion (nil when the task
// never had a snapshot, i.e. it is still ACTIVE).
func (s *Service) archivedTotals(ctx context.Context, taskID string) (*DeleteArchiveTotals, *time.Time, error) {
	snapshot, ok, err := s.archives.Get(ctx, taskID)
	if err != nil || !ok {
		return nil, nil, err
	}
	archivedAt := snapshot.ArchivedAt
	return &DeleteArchiveTotals{
		Done: snapshot.Totals.Done, Total: snapshot.Totals.Total, Percent: snapshot.Totals.Percent,
	}, &archivedAt, nil
}

// targetDigest names every assignment target (type + id + name only).
func (s *Service) targetDigest(ctx context.Context, targets []domain.Target) ([]DeleteTarget, error) {
	out := make([]DeleteTarget, 0, len(targets))
	for _, target := range targets {
		name, err := s.targetName(ctx, target)
		if err != nil {
			return nil, err
		}
		out = append(out, DeleteTarget{Type: target.Type, ID: target.TargetID, Name: name})
	}
	return out, nil
}

// targetName resolves one target's display name; a vanished target keeps "".
func (s *Service) targetName(ctx context.Context, target domain.Target) (string, error) {
	switch target.Type {
	case domain.TargetTypeClass:
		brief, ok, err := s.classes.GetClassBrief(ctx, target.TargetID)
		if err != nil || !ok {
			return "", err
		}
		return brief.Name, nil
	case domain.TargetTypeTeam:
		brief, ok, err := s.teams.TeamBrief(ctx, target.TargetID)
		if err != nil || !ok {
			return "", err
		}
		return brief.Name, nil
	case domain.TargetTypeUser:
		users, err := s.users.GetUsersByIDs(ctx, []string{target.TargetID})
		if err != nil || len(users) == 0 {
			return "", err
		}
		return users[0].Name, nil
	default:
		return "", nil
	}
}

// itemTypeCounts counts the item types that disappear (PROBLEM/COUNT/MANUAL).
func itemTypeCounts(items []domain.Item) map[string]int {
	counts := map[string]int{
		domain.ItemTypeProblem: 0, domain.ItemTypeCount: 0, domain.ItemTypeManual: 0,
	}
	for _, item := range items {
		counts[item.Type]++
	}
	return counts
}

// deleteItems keeps each item's identity (no member data, no problem URLs).
func deleteItems(items []domain.Item) []DeleteItem {
	out := make([]DeleteItem, 0, len(items))
	for _, item := range items {
		out = append(out, DeleteItem{
			Type: item.Type, Platform: item.Platform,
			ProblemKey: item.ProblemKey, ProblemName: item.ProblemName,
			TargetCount: item.TargetCount, ManualTitle: item.ManualTitle,
		})
	}
	return out
}

// Purger deletes one user's TASK rows for account deletion (《用户与登录》).
//
// Ownership (《数据长什么样》): only task.task_checks rows are user-owned. Tasks, items and
// targets belong to the task creator and members are resolved live, so deleting
// an account must NOT delete tasks or change their targets.
//
// It runs inside IAM's deletion transaction; tx.Runner.WithTx is re-entrant, so
// the same implementation also works standalone.
type Purger struct {
	tx     tx.Runner
	checks UserCheckRepo
}

// NewPurger wires the account-deletion purger.
func NewPurger(tx tx.Runner, checks UserCheckRepo) *Purger {
	return &Purger{tx: tx, checks: checks}
}

// DeleteUserData removes the user's manual confirmations (idempotent).
func (p *Purger) DeleteUserData(ctx context.Context, userID string) error {
	return p.tx.WithTx(ctx, func(ctx context.Context) error {
		_, err := p.checks.DeleteByUser(ctx, userID)
		return err
	})
}

// iam.app.Purger compile-time assertion (signature source of truth).
var _ iamapp.Purger = (*Purger)(nil)
