package app

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/internal/task/internal/domain"
)

// Service is the TASK use-case aggregate.
type Service struct {
	tasks      TaskRepo
	items      ItemRepo
	targets    TargetRepo
	checks     CheckRepo
	archives   ArchiveRepo
	judge      *Judge
	classes    ClassDirectory
	teams      TeamDirectory
	users      iamapp.UserDirectory
	studentIDs StudentIDDirectory
	tx         tx.Runner
	clock      clock.Clock
	ids        ids.Source
	sync       SyncWatermark
	audit      audit.Writer
	logger     *slog.Logger
}

// New builds the use-case aggregate from explicit collaborators.
func New(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		tasks: deps.Tasks, items: deps.Items, targets: deps.Targets,
		checks: deps.Checks, archives: deps.Archives, judge: deps.Judge,
		classes: deps.Classes, teams: deps.Teams, users: deps.Users,
		studentIDs: deps.StudentIDs,
		tx:         deps.Tx, clock: deps.Clock, ids: deps.IDs, sync: deps.Sync,
		audit: deps.Audit, logger: logger,
	}
}

// Create inserts a task with its items and targets (《任务》 #1).
func (s *Service) Create(ctx context.Context, actor authz.Principal, in CreateInput) (TaskView, error) {
	draft, err := s.validateDraft(actor, in)
	if err != nil {
		return TaskView{}, err
	}
	targets, err := s.authorizeTargets(ctx, actor, draft.Targets)
	if err != nil {
		return TaskView{}, err
	}
	var task domain.Task
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		created, insertErr := s.insertTask(ctx, draft, actor, targets)
		task = created
		return insertErr
	})
	if err != nil {
		return TaskView{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{
		Action: "task.create", TargetType: "task", TargetID: task.ID,
		Detail: map[string]any{"items": len(task.Items), "targets": len(task.Targets)},
	})
	return s.viewOf(ctx, actor, task.ID)
}

// Update archives the old task (snapshot first) and creates a new one with a
// new id. Both happen in one transaction under the old row lock.
func (s *Service) Update(ctx context.Context, actor authz.Principal, taskID string, in CreateInput) (UpdateResult, error) {
	draft, err := s.validateDraft(actor, in)
	if err != nil {
		return UpdateResult{}, err
	}
	targets, err := s.authorizeTargets(ctx, actor, draft.Targets)
	if err != nil {
		return UpdateResult{}, err
	}
	var newTask domain.Task
	archivedAt := s.clock.Now()
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		old, lockErr := s.tasks.Lock(ctx, taskID)
		if lockErr != nil {
			return lockErr
		}
		if err := s.authorizeManage(actor, old); err != nil {
			return err
		}
		if !old.IsActive() {
			return domain.FailedPrecondition("任务已归档，不能修改")
		}
		if err := s.archiveLocked(ctx, old, actor.UserID, archivedAt); err != nil {
			return err
		}
		created, insertErr := s.insertTask(ctx, draft, actor, targets)
		newTask = created
		return insertErr
	})
	if err != nil {
		return UpdateResult{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, auditEvent{
		Action: "task.update", TargetType: "task", TargetID: newTask.ID,
		Detail: map[string]string{"archivedTaskId": taskID},
	})
	view, err := s.viewOf(ctx, actor, newTask.ID)
	if err != nil {
		return UpdateResult{}, err
	}
	return UpdateResult{Task: view, ArchivedTaskID: taskID}, nil
}

// validateDraft runs the pure rules plus the manual-item role gate.
func (s *Service) validateDraft(actor authz.Principal, in CreateInput) (domain.Draft, error) {
	draft, err := domain.Validate(in)
	if err != nil {
		return domain.Draft{}, err
	}
	if draft.HasManualItem() && !isStaff(actor) {
		return domain.Draft{}, problem.ErrForbidden("手动项只能由教师/助教/管理员创建")
	}
	return draft, nil
}

// insertTask writes the task header, items and targets inside the caller's tx.
func (s *Service) insertTask(ctx context.Context, draft domain.Draft, actor authz.Principal, targets []domain.Target) (domain.Task, error) {
	taskUUID, err := s.ids.New()
	if err != nil {
		return domain.Task{}, err
	}
	taskID := taskUUID.String()
	created, err := s.tasks.Create(ctx, domain.Task{
		ID: taskID, Title: draft.Title, Description: draft.Description,
		CreatorID: actor.UserID, CreatorRole: string(actor.Role),
		StartAt: draft.StartAt, DueAt: draft.DueAt,
	})
	if err != nil {
		return domain.Task{}, err
	}
	items, err := s.newItems(taskID, draft.Items)
	if err != nil {
		return domain.Task{}, err
	}
	if err := s.items.Insert(ctx, items); err != nil {
		return domain.Task{}, err
	}
	targetRows, err := s.newTargets(taskID, targets)
	if err != nil {
		return domain.Task{}, err
	}
	if err := s.targets.Insert(ctx, targetRows); err != nil {
		return domain.Task{}, err
	}
	created.Items = items
	created.Targets = targets
	return created, nil
}

func (s *Service) newItems(taskID string, drafts []domain.ItemDraft) ([]domain.Item, error) {
	items := make([]domain.Item, 0, len(drafts))
	for _, draft := range drafts {
		itemUUID, err := s.ids.New()
		if err != nil {
			return nil, err
		}
		items = append(items, domain.Item{
			ID: itemUUID.String(), TaskID: taskID, Type: draft.Type, Sort: draft.Sort,
			Platform: draft.Platform, ProblemKey: draft.ProblemKey,
			ProblemName: draft.ProblemName, ProblemURL: draft.ProblemURL,
			TargetCount: draft.TargetCount, ManualTitle: draft.ManualTitle,
			ManualDesc: draft.ManualDesc,
		})
	}
	return items, nil
}

func (s *Service) newTargets(taskID string, targets []domain.Target) ([]domain.Target, error) {
	rows := make([]domain.Target, 0, len(targets))
	for _, target := range targets {
		targetUUID, err := s.ids.New()
		if err != nil {
			return nil, err
		}
		target.ID = targetUUID.String()
		target.TaskID = taskID
		rows = append(rows, target)
	}
	return rows, nil
}

// authorizeManage gates every management write of one task — update, archive and
// hard delete — on the same authz action (task.update_archive, 《权限与可见性》): the
// creator or an admin; assistant/teacher only for tasks they created, with no
// class-scope predicate.
func (s *Service) authorizeManage(actor authz.Principal, task domain.Task) error {
	return authz.Authorize(actor, authz.TaskUpdateArchive, authz.Attrs{OwnerID: task.CreatorID})
}

// authorizeTargets validates target existence/state and the create permission
// for every target (《权限与可见性》: 助教与管理员同权，无班级范围谓词).
func (s *Service) authorizeTargets(ctx context.Context, actor authz.Principal, drafts []domain.TargetDraft) ([]domain.Target, error) {
	targets := make([]domain.Target, 0, len(drafts))
	for _, draft := range drafts {
		target, err := s.authorizeTarget(ctx, actor, draft)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func (s *Service) authorizeTarget(ctx context.Context, actor authz.Principal, draft domain.TargetDraft) (domain.Target, error) {
	target := domain.Target{Type: draft.Type, TargetID: draft.ID}
	switch draft.Type {
	case domain.TargetTypeClass:
		return s.authorizeClassTarget(ctx, actor, target)
	case domain.TargetTypeTeam:
		return s.authorizeTeamTarget(ctx, actor, target)
	case domain.TargetTypeUser:
		return s.authorizeUserTarget(ctx, actor, target)
	default:
		return domain.Target{}, domain.Unprocessable("布置对象类型仅支持 CLASS/TEAM/USER")
	}
}

func (s *Service) authorizeClassTarget(ctx context.Context, actor authz.Principal, target domain.Target) (domain.Target, error) {
	brief, ok, err := s.classes.GetClassBrief(ctx, target.TargetID)
	if err != nil {
		return domain.Target{}, err
	}
	if !ok {
		return domain.Target{}, domain.NotFound("班级不存在")
	}
	if brief.Status != domain.StatusActive {
		return domain.Target{}, domain.FailedPrecondition("班级已归档，不能布置任务")
	}
	if err := authz.Authorize(actor, authz.TaskCreateClass, authz.Attrs{}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = brief.Name
	return target, nil
}

func (s *Service) authorizeTeamTarget(ctx context.Context, actor authz.Principal, target domain.Target) (domain.Target, error) {
	brief, ok, err := s.teams.TeamBrief(ctx, target.TargetID)
	if err != nil {
		return domain.Target{}, err
	}
	if !ok {
		return domain.Target{}, domain.NotFound("团队不存在")
	}
	if brief.Status != domain.StatusActive {
		return domain.Target{}, domain.FailedPrecondition("团队已解散，不能布置任务")
	}
	if err := authz.Authorize(actor, authz.TaskCreateTeam, authz.Attrs{LeaderID: brief.LeaderID}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = brief.Name
	return target, nil
}

func (s *Service) authorizeUserTarget(ctx context.Context, actor authz.Principal, target domain.Target) (domain.Target, error) {
	users, err := s.users.GetUsersByIDs(ctx, []string{target.TargetID})
	if err != nil {
		return domain.Target{}, err
	}
	if len(users) == 0 || users[0].Status != "ACTIVE" {
		return domain.Target{}, domain.NotFound("目标用户不存在或已离校")
	}
	if target.TargetID == actor.UserID {
		if err := authz.Authorize(actor, authz.TaskCreatePersonal, authz.Attrs{OwnerID: actor.UserID}); err != nil {
			return domain.Target{}, err
		}
		target.TargetName = users[0].Name
		return target, nil
	}
	if err := authz.Authorize(actor, authz.TaskCreateClass, authz.Attrs{}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = users[0].Name
	return target, nil
}

// isStaff reports teacher/assistant/admin (《权限与可见性》: 任务统计/手动确认/详情可见).
func isStaff(actor authz.Principal) bool {
	switch actor.Role {
	case authz.RoleAssistant, authz.RoleAdmin, authz.RoleTeacher:
		return true
	default:
		return false
	}
}

// auditEvent is one audit row's payload.
type auditEvent struct {
	Action     string
	TargetType string
	TargetID   string
	Detail     any
}

// writeAudit emits one best-effort audit row (ADR-009: never joins the tx).
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal, event auditEvent) {
	if logger == nil {
		logger = slog.Default()
	}
	entry := audit.Entry{
		ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: event.Action, TargetType: event.TargetType, TargetID: event.TargetID,
		RequestID: problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if event.Detail != nil {
		if raw, err := json.Marshal(event.Detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}
