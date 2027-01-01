package app

import (
	"context"
	"strings"
	"unicode/utf8"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"
)

// Get returns the task detail; archived tasks are served from the snapshot only
// (no re-judging, no member re-resolution — R-W4-4).
func (s *Service) Get(ctx context.Context, actor authz.Principal, taskID string) (Detail, error) {
	task, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return Detail{}, err
	}
	if task.Status == domain.StatusArchived {
		return s.archivedDetail(ctx, actor, task)
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	task.Items = scope.Items
	task.Targets = scope.Targets
	if !s.canView(actor, task, scope.Members) {
		return Detail{}, problem.ErrForbidden("无权查看该任务")
	}
	view := taskView(task, s.userName(ctx, task.CreatorID), s.clock.Now())
	view.Targets = targetViewsFromScope(scope.Targets, scope.MembersByTarget)
	detail := Detail{
		Task:           view,
		CanManage:      authz.Can(actor, authz.TaskUpdateArchive, authz.Attrs{OwnerID: task.CreatorID}),
		CanManualCheck: isStaff(actor),
		TotalMembers:   len(scope.Members),
	}
	if member, ok := memberByID(scope.Members, actor.UserID); ok {
		judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
		if err != nil {
			return Detail{}, err
		}
		progress, _ := judgement.ProgressOf(actor.UserID)
		detail.MyProgress = progressView(task.ID, actor.UserID, scope.Items, progress, true)
		completed := judgement.Completed(actor.UserID)
		detail.Task.MyCompleted = &completed
	}
	return detail, nil
}

// archivedDetail serves GET /api/tasks/{id} for ARCHIVED tasks from the snapshot.
func (s *Service) archivedDetail(ctx context.Context, actor authz.Principal, task domain.Task) (Detail, error) {
	snapshot, err := s.archivedSnapshot(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	if !s.canViewSnapshot(actor, snapshot) {
		return Detail{}, problem.ErrForbidden("无权查看该任务")
	}
	detail := Detail{
		Task:             snapshotTaskView(snapshot),
		Archived:         true,
		CanManage:        false,
		CanManualCheck:   false,
		TotalMembers:     snapshot.MemberCount(),
		CompletedMembers: snapshot.CompletedCount(),
	}
	detail.Task.CreatorName = s.userName(ctx, snapshot.Task.CreatorID)
	detail.Task.Targets = snapshotTargetViews(snapshot)
	items := snapshotItems(snapshot)
	if progress, ok := snapshot.ProgressOf(actor.UserID); ok {
		detail.MyProgress = progressView(task.ID, actor.UserID, items, progress, true)
		completed := progress.Completed
		detail.Task.MyCompleted = &completed
	}
	return detail, nil
}

// Archive freezes the snapshot and flips the task to ARCHIVED (409 when the
// task is already archived or was archived concurrently).
func (s *Service) Archive(ctx context.Context, actor authz.Principal, taskID string) (TaskView, error) {
	archivedAt := s.clock.Now()
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		task, err := s.tasks.Lock(ctx, taskID)
		if err != nil {
			return err
		}
		if err := s.authorizeManage(actor, task); err != nil {
			return err
		}
		if !task.IsActive() {
			return domain.FailedPrecondition("任务已归档")
		}
		return s.archiveLocked(ctx, task, actor.UserID, archivedAt)
	})
	if err != nil {
		return TaskView{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{Action: "task.archive", TargetType: "task", TargetID: taskID})
	return s.viewOf(ctx, actor, taskID)
}

// viewOf reloads the full task projection after a write.
func (s *Service) viewOf(ctx context.Context, actor authz.Principal, taskID string) (TaskView, error) {
	detail, err := s.Get(ctx, actor, taskID)
	if err != nil {
		return TaskView{}, err
	}
	return detail.Task, nil
}

// ManualCheck confirms/revokes one MANUAL item for one member (idempotent).
func (s *Service) ManualCheck(ctx context.Context, actor authz.Principal, in ManualCheckInput) (ManualCheckResult, error) {
	note, err := normalizeNote(in.Note)
	if err != nil {
		return ManualCheckResult{}, err
	}
	var result ManualCheckResult
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.checkLocked(ctx, actor, in); err != nil {
			return err
		}
		if err := s.writeCheck(ctx, actor, in, note); err != nil {
			return err
		}
		stored, found, err := s.storedCheck(ctx, in)
		if err != nil {
			return err
		}
		result = ManualCheckResult{
			TaskID: in.TaskID, ItemID: in.ItemID, UserID: in.UserID,
			Checked: found, CheckedBy: actor.UserID,
		}
		if found {
			// Idempotent confirmation: an existing row keeps its original
			// checked_by/checked_at/note even when another staff member re-sends.
			result.CheckedBy = stored.CheckedBy
			result.CheckedAt = &stored.CheckedAt
			result.Note = optionalString(stored.Note)
		}
		return nil
	})
	if err != nil {
		return ManualCheckResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{
		Action: "task.manual_check", TargetType: "task", TargetID: in.TaskID,
		Detail: map[string]any{"itemId": in.ItemID, "userId": in.UserID, "checked": in.Checked},
	})
	return result, nil
}

// checkLocked locks the task and validates item/member/state/permission.
func (s *Service) checkLocked(ctx context.Context, actor authz.Principal, in ManualCheckInput) error {
	task, err := s.tasks.Lock(ctx, in.TaskID)
	if err != nil {
		return err
	}
	if !task.IsActive() {
		return domain.FailedPrecondition("已归档任务的完成记录不可修改")
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return err
	}
	item, ok := findItem(scope.Items, in.ItemID)
	if !ok {
		return domain.NotFound("任务项不存在")
	}
	if item.Type != domain.ItemTypeManual {
		return domain.Unprocessable("只有手动项可以人工确认")
	}
	if _, ok := memberByID(scope.Members, in.UserID); !ok {
		return domain.NotFound("该用户不是本任务的对象成员")
	}
	return s.authorizeManualCheck(actor)
}

// authorizeManualCheck applies task.manual_check (《权限与可见性》: 助教与管理员同权).
func (s *Service) authorizeManualCheck(actor authz.Principal) error {
	return authz.Authorize(actor, authz.TaskManualCheck, authz.Attrs{})
}

func (s *Service) writeCheck(ctx context.Context, actor authz.Principal, in ManualCheckInput, note string) error {
	if !in.Checked {
		_, err := s.checks.Delete(ctx, in.TaskID, in.ItemID, in.UserID)
		return err
	}
	_, err := s.checks.Insert(ctx, domain.Check{
		TaskID: in.TaskID, ItemID: in.ItemID, UserID: in.UserID,
		CheckedBy: actor.UserID, Note: note, CheckedAt: s.clock.Now(),
	})
	return err
}

// storedCheck reads the row back so repeated confirmations return the same result.
func (s *Service) storedCheck(ctx context.Context, in ManualCheckInput) (domain.Check, bool, error) {
	checks, err := s.checks.ListByTaskUsers(ctx, in.TaskID, []string{in.UserID})
	if err != nil {
		return domain.Check{}, false, err
	}
	for _, check := range checks {
		if check.ItemID == in.ItemID {
			return check, true, nil
		}
	}
	return domain.Check{}, false, nil
}

func normalizeNote(raw string) (string, error) {
	note := strings.TrimSpace(raw)
	if utf8.RuneCountInString(note) > domain.MaxCheckNoteRunes {
		return "", domain.Unprocessable("确认备注不能超过 %d 字", domain.MaxCheckNoteRunes)
	}
	return note, nil
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// findItem returns the item with the given id.
func findItem(items []domain.Item, itemID string) (domain.Item, bool) {
	for _, item := range items {
		if item.ID == itemID {
			return item, true
		}
	}
	return domain.Item{}, false
}

// canView allows the creator, any staff role or a current member (《任务》 #6).
func (s *Service) canView(actor authz.Principal, task domain.Task, members []domain.Member) bool {
	return actor.UserID == task.CreatorID || isStaff(actor) || hasMember(members, actor.UserID)
}

// canViewSnapshot is the archived counterpart (frozen member list).
func (s *Service) canViewSnapshot(actor authz.Principal, snapshot domain.Snapshot) bool {
	if actor.UserID == snapshot.Task.CreatorID || isStaff(actor) {
		return true
	}
	for _, member := range snapshot.Members {
		if member.UserID == actor.UserID {
			return true
		}
	}
	return false
}
