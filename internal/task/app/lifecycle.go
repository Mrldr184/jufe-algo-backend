package app

import (
	"context"
	"strings"
	"unicode/utf8"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"
)

// maxCheckNoteRunes caps the optional manual-confirmation note.
const maxCheckNoteRunes = 200

// Get returns the task detail; archived tasks are served from the snapshot
// only (no re-judging, no member re-resolution — R-W4-4).
func (s *Service) Get(ctx context.Context, actor Actor, taskID string) (Detail, error) {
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
	detail := Detail{
		Task:           taskView(task, s.userName(ctx, task.CreatorID), s.clock.Now()),
		Items:          itemViews(scope.Items),
		Targets:        targetViewsFromScope(scope.Targets, scope.MembersByTarget),
		CanManage:      authz.Can(actor.principal(), authz.TaskUpdateArchive, authz.Attrs{OwnerID: task.CreatorID}),
		CanManualCheck: actor.isStaff(),
		TotalMembers:   len(scope.Members),
	}
	if member, ok := memberByID(scope.Members, actor.ID); ok {
		judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
		if err != nil {
			return Detail{}, err
		}
		progress, _ := judgement.ProgressOf(actor.ID)
		detail.MyProgress = progressView(task.ID, actor.ID, scope.Items, progress, true)
	}
	return detail, nil
}

// archivedDetail serves GET /api/tasks/{id} for ARRCHIVED tasks from the snapshot.
func (s *Service) archivedDetail(ctx context.Context, actor Actor, task domain.Task) (Detail, error) {
	snapshot, err := s.archivedSnapshot(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	if !s.canViewSnapshot(actor, snapshot) {
		return Detail{}, problem.ErrForbidden("无权查看该任务")
	}
	detail := Detail{
		Task:             snapshotTaskView(snapshot),
		Items:            itemViews(snapshotItems(snapshot)),
		Targets:          snapshotTargetViews(snapshot),
		Archived:         true,
		CanManage:        false,
		CanManualCheck:   false,
		TotalMembers:     snapshot.MemberCount(),
		CompletedMembers: snapshot.CompletedCount(),
	}
	detail.Task.CreatorName = s.userName(ctx, snapshot.Task.CreatorID)
	if progress, ok := snapshot.ProgressOf(actor.ID); ok {
		detail.MyProgress = progressView(task.ID, actor.ID, snapshotItems(snapshot), progress, true)
	}
	return detail, nil
}

// Archive freezes the snapshot and flips the task to ARCHIVED (409 when the
// task is already archived or was archived concurrently).
func (s *Service) Archive(ctx context.Context, actor Actor, taskID string) (ArchiveResult, error) {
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
		return s.archiveLocked(ctx, task, actor.ID, archivedAt)
	})
	if err != nil {
		return ArchiveResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{Action: "task.archive", TargetType: "task", TargetID: taskID})
	return ArchiveResult{TaskID: taskID, ArchivedAt: archivedAt}, nil
}

// ManualCheck confirms/overrides one item for one member; revoking (Done=false)
// falls back to the automatic judgement (08 §2.11 #2).
func (s *Service) ManualCheck(ctx context.Context, actor Actor, in ManualCheckInput) (ManualCheckResult, error) {
	note, err := normalizeNote(in.Note)
	if err != nil {
		return ManualCheckResult{}, err
	}
	var result ManualCheckResult
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		state, checkErr := s.checkLocked(ctx, actor, in)
		if checkErr != nil {
			return checkErr
		}
		if err := s.writeCheck(ctx, actor, in, note); err != nil {
			return err
		}
		judgement, judgeErr := s.judge.Judge(ctx, state.task, []domain.Member{state.member})
		if judgeErr != nil {
			return judgeErr
		}
		progress, _ := judgement.ProgressOf(in.UserID)
		source := progress.Source[in.ItemID]
		if source == "" {
			source = domain.SourceNone
		}
		result = ManualCheckResult{
			TaskID: in.TaskID, ItemID: in.ItemID, UserID: in.UserID,
			Done: progress.Done[in.ItemID], Source: source,
		}
		return nil
	})
	if err != nil {
		return ManualCheckResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{
		Action: "task.manual_check", TargetType: "task", TargetID: in.TaskID,
		Detail: map[string]any{"itemId": in.ItemID, "userId": in.UserID, "done": in.Done},
	})
	return result, nil
}

// checkState is what checkLocked resolved under the task row lock.
type checkState struct {
	task   domain.Task
	member domain.Member
}

// checkLocked locks the task, validates the item/member and the staff scope.
func (s *Service) checkLocked(ctx context.Context, actor Actor, in ManualCheckInput) (checkState, error) {
	task, err := s.tasks.Lock(ctx, in.TaskID)
	if err != nil {
		return checkState{}, err
	}
	if !task.IsActive() {
		return checkState{}, domain.FailedPrecondition("已归档任务的完成记录不可修改")
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return checkState{}, err
	}
	if _, ok := findItem(scope.Items, in.ItemID); !ok {
		return checkState{}, domain.NotFound("任务项不存在")
	}
	member, ok := memberByID(scope.Members, in.UserID)
	if !ok {
		return checkState{}, domain.Unprocessable("该用户不是本任务的对象成员")
	}
	inScope, err := s.assistantCoversTarget(ctx, actor, in.UserID)
	if err != nil {
		return checkState{}, err
	}
	if err := authz.Authorize(actor.principal(), authz.TaskManualCheck, authz.Attrs{InAssistantScope: inScope}); err != nil {
		return checkState{}, err
	}
	task.Items = scope.Items
	task.Targets = scope.Targets
	return checkState{task: task, member: member}, nil
}

func (s *Service) writeCheck(ctx context.Context, actor Actor, in ManualCheckInput, note string) error {
	if !in.Done {
		_, err := s.checks.Delete(ctx, in.TaskID, in.ItemID, in.UserID)
		return err
	}
	_, err := s.checks.Insert(ctx, domain.Check{
		TaskID: in.TaskID, ItemID: in.ItemID, UserID: in.UserID,
		CheckedBy: actor.ID, Note: note, CheckedAt: s.clock.Now(),
	})
	return err
}

// assistantCoversTarget is the manual-check scope predicate: an assistant may
// only confirm students of their own elective class.
func (s *Service) assistantCoversTarget(ctx context.Context, actor Actor, targetUserID string) (bool, error) {
	if actor.Role != authz.RoleAssistant {
		return false, nil // ignored by Any constraints; keeps admin/teacher allowed
	}
	myClasses, err := s.classes.GetUserClasses(ctx, actor.ID)
	if err != nil {
		return false, err
	}
	return s.assistantCoversUser(ctx, actor, myClasses, targetUserID)
}

func normalizeNote(raw string) (string, error) {
	note := strings.TrimSpace(raw)
	if utf8.RuneCountInString(note) > maxCheckNoteRunes {
		return "", domain.Unprocessable("确认备注不能超过 %d 字", maxCheckNoteRunes)
	}
	return note, nil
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

// canView allows the creator, any staff role or a current member (08 §2.11 #6).
func (s *Service) canView(actor Actor, task domain.Task, members []domain.Member) bool {
	return actor.ID == task.CreatorID || actor.isStaff() || hasMember(members, actor.ID)
}

// canViewSnapshot is the archived counterpart (frozen member list).
func (s *Service) canViewSnapshot(actor Actor, snapshot domain.Snapshot) bool {
	if actor.ID == snapshot.Task.CreatorID || actor.isStaff() {
		return true
	}
	for _, member := range snapshot.Members {
		if member.UserID == actor.ID {
			return true
		}
	}
	return false
}
