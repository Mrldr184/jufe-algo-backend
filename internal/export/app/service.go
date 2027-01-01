// Package app holds the EXP use cases and their narrow ports. Every collaborator
// is injected (repo, IAM/ORG/OJD readers, River enqueue seam, audit, clock, ids,
// file store): no package-level state and no init (《测试怎么做》).
package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

// Deps are the collaborators the module/wire injects.
type Deps struct {
	Repo        Repo
	Identities  IdentitySource
	Org         OrgSource
	Team        TeamSource
	Task        TaskSource
	Submissions SubmissionSource
	Enqueuer    Enqueuer
	Tx          tx.Runner
	Clock       clock.Clock
	IDs         ids.Source
	Audit       AuditWriter
	Files       *Files
	Logger      *slog.Logger
}

// Service implements the EXP create/list/detail/download/worker use cases.
type Service struct {
	deps   Deps
	logger *slog.Logger
}

// NewService wires the use cases. Core collaborators are required: a half-wired
// module would panic on a request path instead of failing at startup.
func NewService(deps Deps) *Service {
	if deps.Repo == nil || deps.Clock == nil || deps.IDs == nil || deps.Tx == nil || deps.Files == nil {
		panic("export: Repo/Clock/IDs/Tx/Files are required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{deps: deps, logger: logger}
}

// actorID parses the caller id carried by the shared principal. A malformed id
// is treated like an anonymous caller, matching the old HTTP-layer 401.
func actorID(actor authz.Principal) (uuid.UUID, error) {
	id, err := uuid.Parse(actor.UserID)
	if err != nil {
		return uuid.Nil, problem.ErrUnauthenticated("请先登录。")
	}
	return id, nil
}

// Identify resolves the authenticated caller through IAM (name snapshot for audit).
func (s *Service) Identify(ctx context.Context, userID string) (authz.Principal, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	if s.deps.Identities == nil {
		return authz.Principal{}, problem.ErrInternal("身份读取端口未接线。")
	}
	users, err := s.deps.Identities.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return authz.Principal{}, err
	}
	if len(users) == 0 {
		return authz.Principal{}, problem.ErrUnauthenticated("登录状态已失效，请重新登录。")
	}
	name := users[0].Name
	if name == "" {
		name = users[0].Username
	}
	return authz.Principal{UserID: id.String(), Name: name, Role: authz.Role(users[0].Role)}, nil
}

// location is the mandatory export time zone (Asia/Shanghai; no DST since 1991,
// so a fixed zone is exact and never depends on the host's time.Local).
func (s *Service) location() *time.Location {
	return time.FixedZone("Asia/Shanghai", 8*60*60)
}

// view computes the contract's live downloadable flag.
func (s *Service) view(job Job, now time.Time) View {
	downloadable := domain.Downloadable(job.Status, job.ExpiresAt, now) &&
		job.FilePath != "" && s.deps.Files.Exists(job.FilePath)
	return View{Job: job, Downloadable: downloadable}
}

// classBrief maps a missing ORG class onto the contract's 403 (no existence leak).
func (s *Service) classBrief(ctx context.Context, classID uuid.UUID) (ClassBrief, error) {
	if s.deps.Org == nil {
		return ClassBrief{}, problem.ErrInternal("组织读取端口未接线。")
	}
	brief, err := s.deps.Org.GetClassBrief(ctx, classID.String())
	if err != nil {
		if boundary := problem.AsError(err); boundary != nil && boundary.Code == problem.NotFound {
			return ClassBrief{}, domain.ErrForbiddenTarget()
		}
		return ClassBrief{}, err
	}
	return brief, nil
}

// audit writes one best-effort audit row (ADR-009: never fails business work).
func (s *Service) audit(ctx context.Context, entry audit.Entry) {
	audit.BestEffort(ctx, s.logger, s.deps.Audit, entry)
}

// queryFromOptions converts stored filters into the read-side query.
func queryFromOptions(options domain.Options) ExportQuery {
	return ExportQuery{From: options.From, To: options.To, Platforms: options.Platforms, OnlyAC: options.OnlyAC}
}
