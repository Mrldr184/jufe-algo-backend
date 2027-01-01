package app

// Create use case: validated -> authorized -> target resolved -> one transaction
// (advisory lock + limits + job row + River enqueue) -> audit.
//
// Idempotency is NOT here: the HTTP adapter owns platform.idempotency_keys, so
// the job table never stores a key (《数据长什么样》).

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// createTarget is the resolved member set of one create request.
type createTarget struct {
	members   []string
	students  int
	scopeName string // class/team/task name for the ZIP file name
}

// Create validates and queues one export job. The handler renders 202 + Location.
func (s *Service) Create(ctx context.Context, actor authz.Principal, in domain.CreateInput) (View, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return View{}, err
	}
	if err := domain.ValidateCreate(in); err != nil {
		return View{}, err
	}
	if err := s.authorizeCreate(ctx, actor, in); err != nil {
		return View{}, err
	}
	if err := domain.EnsureSupportedTarget(in.TargetType); err != nil {
		return View{}, err
	}
	target, err := s.resolveCreateTarget(ctx, actor, in)
	if err != nil {
		return View{}, err
	}
	job, err := s.insertJob(ctx, actor, callerID, in, target)
	if err != nil {
		return View{}, err
	}
	s.recordCreateAudit(ctx, actor, callerID, job, false)
	return View{Job: job}, nil
}

// Replay returns the job an Idempotency-Key already produced and records the C1
// audit point with idempotentReplay=true (W5-R10g).
//
// The HTTP adapter owns platform.idempotency_keys (《数据长什么样》), so it hands the
// stored result id here instead of re-running Create: the replay creates no row,
// yet the audit must still describe the request truthfully.
func (s *Service) Replay(ctx context.Context, actor authz.Principal, jobID uuid.UUID) (View, error) {
	callerID, err := actor.UserUUID()
	if err != nil {
		return View{}, err
	}
	view, err := s.Get(ctx, actor, jobID)
	if err != nil {
		return View{}, err
	}
	s.recordCreateAudit(ctx, actor, callerID, view.Job, true)
	return view, nil
}

// authorizeCreate applies the 《权限与可见性》 matrix. The ASSISTANT CLASS scope is the
// caller's own ELECTIVE class only（助教限本人选班班）, resolved through ORG.
//
// TEAM/TASK are staff-only: neither TEAM's TeamBrief nor TASK's TaskBrief carries
// the target classes, so an assistant's「本人选班班」scope cannot be proven
// without reading another domain's internals. The conservative ruling (project owner,
// 2026-12-09) is therefore to deny every ASSISTANT TEAM/TASK creation with 403;
// ADMIN/TEACHER pass through the policy table's Any constraint.
func (s *Service) authorizeCreate(ctx context.Context, actor authz.Principal, in domain.CreateInput) error {
	switch in.TargetType {
	case domain.TargetUser:
		owner := actor.UserID
		if in.TargetID != nil {
			owner = in.TargetID.String()
		}
		return domain.AuthorizeCreate(actor, domain.TargetUser,
			authz.Attrs{OwnerID: owner})
	case domain.TargetClass:
		inScope := true
		if actor.Role == authz.RoleAssistant {
			var err error
			inScope, err = s.assistantInElectiveClass(ctx, actor.UserID, *in.TargetID)
			if err != nil {
				return err
			}
		}
		return domain.AuthorizeCreate(actor, domain.TargetClass,
			authz.Attrs{InAssistantScope: inScope})
	default:
		// TEAM/TASK: staff-only. InAssistantScope=false denies an ASSISTANT while
		// ADMIN/TEACHER remain allowed by the policy table.
		return domain.AuthorizeCreate(actor, in.TargetType,
			authz.Attrs{InAssistantScope: false})
	}
}

// assistantInElectiveClass reports whether targetClassID is the assistant's own
// ELECTIVE class. 《权限与可见性》 scopes export.create_class_team_task to「本人选班班」:
// the administrative class is never in scope (even when the assistant belongs to
// it), and an assistant without an elective class is denied.
func (s *Service) assistantInElectiveClass(ctx context.Context, actorID string, targetClassID uuid.UUID) (bool, error) {
	if s.deps.Org == nil {
		return false, problem.ErrInternal("组织读取端口未接线。")
	}
	org, err := s.deps.Org.GetUserOrg(ctx, actorID)
	if err != nil {
		return false, err
	}
	return org.ElectiveClassID != "" && org.ElectiveClassID == targetClassID.String(), nil
}

// resolveCreateTarget loads the member set and runs the synchronous prechecks.
func (s *Service) resolveCreateTarget(ctx context.Context, actor authz.Principal, in domain.CreateInput) (createTarget, error) {
	query := queryFromOptions(in.Options)
	switch in.TargetType {
	case domain.TargetUser:
		member := actor.UserID
		if in.TargetID != nil {
			member = in.TargetID.String()
		}
		return s.sizedTarget(ctx, []string{member}, "", query)
	case domain.TargetClass:
		brief, err := s.classBrief(ctx, *in.TargetID)
		if err != nil {
			return createTarget{}, err
		}
		if s.deps.Org == nil {
			return createTarget{}, problem.ErrInternal("组织读取端口未接线。")
		}
		members, err := s.deps.Org.ListClassMembers(ctx, brief.ID, brief.Type)
		if err != nil {
			return createTarget{}, err
		}
		return s.sizedTarget(ctx, members, brief.Name, query)
	case domain.TargetTeam:
		if s.deps.Team == nil {
			return createTarget{}, problem.ErrUnavailable("团队读取端口未接线。")
		}
		members, name, err := s.teamScope(ctx, *in.TargetID)
		if err != nil {
			return createTarget{}, err
		}
		return s.sizedTarget(ctx, members, name, query)
	case domain.TargetTask:
		if s.deps.Task == nil {
			return createTarget{}, problem.ErrUnavailable("任务读取端口未接线。")
		}
		members, name, err := s.taskScope(ctx, *in.TargetID)
		if err != nil {
			return createTarget{}, err
		}
		return s.sizedTarget(ctx, members, name, query)
	default:
		return createTarget{}, domain.ErrTargetUnavailable()
	}
}

// teamScope resolves one ACTIVE team's current members. Missing, invisible or
// dissolved targets all render as 403 (no existence leak, contract text).
func (s *Service) teamScope(ctx context.Context, teamID uuid.UUID) ([]string, string, error) {
	brief, ok, err := s.deps.Team.TeamBrief(ctx, teamID.String())
	if err != nil {
		return nil, "", err
	}
	if !ok || brief.Status != "ACTIVE" {
		return nil, "", domain.ErrForbiddenTarget()
	}
	members, err := s.deps.Team.ListTeamMembers(ctx, teamID.String())
	if err != nil {
		return nil, "", err
	}
	return members, brief.Name, nil
}

// taskScope resolves one TASK export. ACTIVE tasks use live membership; ARCHIVED
// tasks use TASK's frozen snapshot through the same reader (《任务》). The
// archived title is the task row's immutable title, so TaskBrief is still the
// single source for the ZIP name.
func (s *Service) taskScope(ctx context.Context, taskID uuid.UUID) ([]string, string, error) {
	brief, ok, err := s.deps.Task.TaskBrief(ctx, taskID.String())
	if err != nil {
		return nil, "", err
	}
	if !ok || (brief.Status != "ACTIVE" && brief.Status != "ARCHIVED") {
		return nil, "", domain.ErrForbiddenTarget()
	}
	members, err := s.deps.Task.TaskMembers(ctx, taskID.String())
	if err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids, brief.Title, nil
}

// sizedTarget enforces 1..300 members and the 200k row estimate (422).
func (s *Service) sizedTarget(ctx context.Context, members []string, scopeName string, query ExportQuery) (createTarget, error) {
	if err := domain.CheckStudents(len(members)); err != nil {
		return createTarget{}, err
	}
	if s.deps.Submissions == nil {
		return createTarget{}, problem.ErrInternal("提交读取端口未接线。")
	}
	rows, err := s.deps.Submissions.CountExportRows(ctx, members, query)
	if err != nil {
		return createTarget{}, err
	}
	if err := domain.CheckRows(rows); err != nil {
		return createTarget{}, err
	}
	return createTarget{members: members, students: len(members), scopeName: scopeName}, nil
}

// insertJob writes the QUEUED row and enqueues the River job in one transaction.
func (s *Service) insertJob(ctx context.Context, actor authz.Principal, callerID uuid.UUID, in domain.CreateInput, target createTarget) (Job, error) {
	jobID, err := s.deps.IDs.New()
	if err != nil {
		return Job{}, problem.ErrInternal("生成导出任务 ID 失败。")
	}
	var created Job
	err = s.deps.Tx.WithTx(ctx, func(txCtx context.Context) error {
		if err := s.deps.Repo.LockRequester(txCtx, callerID); err != nil {
			return err
		}
		inFlight, err := s.deps.Repo.CountInFlight(txCtx, callerID)
		if err != nil {
			return err
		}
		if inFlight > 0 {
			return domain.ErrInFlight()
		}
		if limited, err := s.rateLimited(txCtx, callerID); err != nil {
			return err
		} else if limited != nil {
			return limited
		}
		created, err = s.deps.Repo.Create(txCtx, Job{
			ID: jobID, RequesterID: callerID, TargetType: in.TargetType, TargetID: storedTargetID(in),
			Format: in.Format, PackageFormat: domain.PackageFormatFor(in.TargetType), Options: in.Options,
		})
		if err != nil {
			return err
		}
		if s.deps.Enqueuer == nil {
			return problem.ErrInternal("导出作业入队端口未接线。")
		}
		riverJobID, err := s.deps.Enqueuer.InsertTx(txCtx, created.ID)
		if err != nil {
			return err
		}
		if err := s.deps.Repo.SetRiverJobID(txCtx, created.ID, riverJobID); err != nil {
			return err
		}
		created.RiverJobID = riverJobID
		return nil
	})
	if err != nil {
		return Job{}, err
	}
	return created, nil
}

// storedTargetID keeps the contract's "USER 目标为本人时为 null" invariant: a
// successful USER export is always self, whatever optional id the client sent.
func storedTargetID(in domain.CreateInput) *uuid.UUID {
	if in.TargetType == domain.TargetUser {
		return nil
	}
	return in.TargetID
}

// rateLimited applies 10 creations per rolling hour (《导出》 #4).
func (s *Service) rateLimited(ctx context.Context, requester uuid.UUID) (error, error) {
	now := s.deps.Clock.Now()
	count, err := s.deps.Repo.CountCreatedSince(ctx, requester, now.Add(-domain.RateWindow))
	if err != nil {
		return nil, err
	}
	if count < domain.RateLimit {
		return nil, nil
	}
	recent, err := s.deps.Repo.ListByRequester(ctx, requester, nil, domain.RateLimit)
	if err != nil {
		return nil, err
	}
	retry := domain.RateWindow
	if len(recent) > 0 {
		retry = recent[len(recent)-1].CreatedAt.Add(domain.RateWindow).Sub(now)
	}
	return domain.ErrRateLimit(retry), nil
}

// recordCreateAudit is the C1 audit point from the W5 audit matrix. replayed is
// the idempotency layer's verdict, not a constant: a completed key returns the
// existing job, so the detail must say so instead of always claiming a new row
// (W5-R10g). A retry after a recorded business failure creates a real job and is
// therefore reported as false.
func (s *Service) recordCreateAudit(ctx context.Context, actor authz.Principal, callerID uuid.UUID, job Job, replayed bool) {
	detail, err := json.Marshal(map[string]any{
		"jobId": job.ID.String(), "targetType": string(job.TargetType),
		"format": string(job.Format), "idempotentReplay": replayed,
	})
	if err != nil {
		return
	}
	s.audit(ctx, audit.Entry{
		ActorID: &callerID, ActorName: actor.Name, ActorRole: string(actor.Role),
		Action: "export.job.create", TargetType: "export_job", TargetID: job.ID.String(),
		Detail: detail, RequestID: problem.TraceID(ctx),
	})
}
