package app

import (
	"context"
	"log/slog"

	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"
)

// Service is the TASK use-case aggregate.
type Service struct {
	tasks    TaskRepo
	items    ItemRepo
	targets  TargetRepo
	checks   CheckRepo
	archives ArchiveRepo
	judge    *Judge
	classes  ClassDirectory
	teams    TeamDirectory
	users    UserDirectory
	tx       TxRunner
	clock    Clock
	ids      IDGenerator
	sync     SyncWatermark
	audit    audit.Writer
	logger   *slog.Logger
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
		tx: deps.Tx, clock: deps.Clock, ids: deps.IDs, sync: deps.Sync,
		audit: deps.Audit, logger: logger,
	}
}

// Create inserts a task with its items and targets (08 §2.11 #1).
func (s *Service) Create(ctx context.Context, actor Actor, in CreateInput) (TaskView, error) {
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
// new id (R-W4-6). Both happen in one transaction under the old row lock.
func (s *Service) Update(ctx context.Context, actor Actor, taskID string, in CreateInput) (UpdateResult, error) {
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
		if err := s.archiveLocked(ctx, old, actor.ID, archivedAt); err != nil {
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
func (s *Service) validateDraft(actor Actor, in CreateInput) (domain.Draft, error) {
	draft, err := domain.Validate(in)
	if err != nil {
		return domain.Draft{}, err
	}
	if draft.HasManualItem() && !actor.isStaff() {
		return domain.Draft{}, problem.ErrForbidden("手动项只能由教师/助教/管理员创建")
	}
	return draft, nil
}

// insertTask writes the task header, items and targets inside the caller's tx.
func (s *Service) insertTask(ctx context.Context, draft domain.Draft, actor Actor, targets []domain.Target) (domain.Task, error) {
	taskID, err := s.ids.New()
	if err != nil {
		return domain.Task{}, err
	}
	created, err := s.tasks.Create(ctx, domain.Task{
		ID: taskID, Title: draft.Title, Description: draft.Description,
		CreatorID: actor.ID, CreatorRole: string(actor.Role),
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
		itemID, err := s.ids.New()
		if err != nil {
			return nil, err
		}
		items = append(items, domain.Item{
			ID: itemID, TaskID: taskID, Type: draft.Type, Sort: draft.Sort,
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
		targetID, err := s.ids.New()
		if err != nil {
			return nil, err
		}
		target.ID = targetID
		target.TaskID = taskID
		rows = append(rows, target)
	}
	return rows, nil
}

// authorizeManage gates every management write of one task — update, archive and
// hard delete — on the same authz action (task.update_archive, 08 §0.1): the
// creator or an admin; assistant/teacher only for tasks they created, with no
// class-scope predicate.
func (s *Service) authorizeManage(actor Actor, task domain.Task) error {
	return authz.Authorize(actor.principal(), authz.TaskUpdateArchive, authz.Attrs{OwnerID: task.CreatorID})
}

// authorizeTargets validates target existence/state and the create permission
// for every target (08 §0.1; assistant scope = own elective class).
func (s *Service) authorizeTargets(ctx context.Context, actor Actor, drafts []domain.TargetDraft) ([]domain.Target, error) {
	myClasses := UserClasses{}
	if actor.Role == authz.RoleAssistant {
		classes, err := s.classes.GetUserClasses(ctx, actor.ID)
		if err != nil {
			return nil, err
		}
		myClasses = classes
	}
	targets := make([]domain.Target, 0, len(drafts))
	for _, draft := range drafts {
		target, err := s.authorizeTarget(ctx, actor, myClasses, draft)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func (s *Service) authorizeTarget(ctx context.Context, actor Actor, myClasses UserClasses, draft domain.TargetDraft) (domain.Target, error) {
	target := domain.Target{Type: draft.Type, TargetID: draft.ID}
	switch draft.Type {
	case domain.TargetTypeClass:
		return s.authorizeClassTarget(ctx, actor, myClasses, target)
	case domain.TargetTypeTeam:
		return s.authorizeTeamTarget(ctx, actor, target)
	case domain.TargetTypeUser:
		return s.authorizeUserTarget(ctx, actor, myClasses, target)
	default:
		return domain.Target{}, domain.Unprocessable("布置对象类型仅支持 CLASS/TEAM/USER")
	}
}

func (s *Service) authorizeClassTarget(ctx context.Context, actor Actor, myClasses UserClasses, target domain.Target) (domain.Target, error) {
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
	inScope := actor.Role == authz.RoleAssistant && brief.Type == "ELECTIVE" &&
		myClasses.ElectiveClassID != "" && myClasses.ElectiveClassID == brief.ID
	if err := authz.Authorize(actor.principal(), authz.TaskCreateClass, authz.Attrs{InAssistantScope: inScope}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = brief.Name
	return target, nil
}

func (s *Service) authorizeTeamTarget(ctx context.Context, actor Actor, target domain.Target) (domain.Target, error) {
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
	if err := authz.Authorize(actor.principal(), authz.TaskCreateTeam, authz.Attrs{LeaderID: brief.LeaderID}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = brief.Name
	return target, nil
}

func (s *Service) authorizeUserTarget(ctx context.Context, actor Actor, myClasses UserClasses, target domain.Target) (domain.Target, error) {
	users, err := s.users.GetUsersByIDs(ctx, []string{target.TargetID})
	if err != nil {
		return domain.Target{}, err
	}
	if len(users) == 0 || users[0].Status != "ACTIVE" {
		return domain.Target{}, domain.NotFound("目标用户不存在或已离校")
	}
	if target.TargetID == actor.ID {
		if err := authz.Authorize(actor.principal(), authz.TaskCreatePersonal, authz.Attrs{OwnerID: actor.ID}); err != nil {
			return domain.Target{}, err
		}
		target.TargetName = users[0].Name
		return target, nil
	}
	inScope, err := s.assistantCoversUser(ctx, actor, myClasses, target.TargetID)
	if err != nil {
		return domain.Target{}, err
	}
	if err := authz.Authorize(actor.principal(), authz.TaskCreateClass, authz.Attrs{InAssistantScope: inScope}); err != nil {
		return domain.Target{}, err
	}
	target.TargetName = users[0].Name
	return target, nil
}

// assistantCoversUser reports whether the target user is in the assistant's
// own elective class (08 §0.1: 助教=本人选班班). Staff other than assistants
// bypass the scope predicate via the authz table itself.
func (s *Service) assistantCoversUser(ctx context.Context, actor Actor, myClasses UserClasses, targetUserID string) (bool, error) {
	switch actor.Role {
	case authz.RoleAdmin, authz.RoleTeacher:
		return true, nil
	case authz.RoleAssistant:
		if myClasses.ElectiveClassID == "" {
			return false, nil
		}
		classes, err := s.classes.GetUserClasses(ctx, targetUserID)
		if err != nil {
			return false, err
		}
		return classes.ElectiveClassID == myClasses.ElectiveClassID, nil
	default:
		return false, nil
	}
}
