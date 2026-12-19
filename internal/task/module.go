// Package task is the TASK domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package task

import (
	"context"
	"net/http"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
	taskhttp "jufe-algo/internal/task/internal/http"
	"jufe-algo/internal/task/internal/repo"
	taskrepo "jufe-algo/internal/task/internal/repo/db"

	"log/slog"
)

// OrgSource is ORG's cross-domain read surface TASK depends on.
type OrgSource interface {
	GetUserOrg(ctx context.Context, userID string) (orgapp.Org, error)
	ListClassMembers(ctx context.Context, classID, classType string) ([]string, error)
	GetClassBrief(ctx context.Context, classID string) (orgapp.ClassBrief, error)
}

// UserSource is IAM's batch user projection.
type UserSource interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]iamapp.UserSummary, error)
}

// StudentIDSource is IAM's staff-only batch student-number read port (separate
// from the public UserSource projection).
type StudentIDSource interface {
	GetStudentIDsByUserIDs(ctx context.Context, userIDs []string) (map[string]*string, error)
}

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// Database is the shared pool + transaction facade (TASK reads/writes task.*).
	Database *db.DB
	// Clock is the injectable time source.
	Clock clock.Clock
	// IDs mints UUIDv7 primary keys.
	IDs *ids.Generator
	// Audit is the ADM audit writer (nil tolerated in tests).
	Audit audit.Writer
	// Logger is the structured logger.
	Logger *slog.Logger
	// Principal resolves the session caller (cmd/server wires session + IAM).
	Principal taskhttp.PrincipalResolver
	// Classes is ORG's reader (org.Module.Reader satisfies OrgSource).
	Classes OrgSource
	// Teams is TEAM's read port. TEAM's app package is not part of this slice's
	// branch, so cmd/server passes a thin adapter over team.Module.Reader with
	// the three methods TASK needs:
	//   TeamBrief(ctx, teamID) (app.TeamBrief{ID,Name,Status,LeaderID}, bool, error)
	//   ListTeamMembers(ctx, teamID) ([]string, error)
	Teams taskapp.TeamDirectory
	// Users is IAM's reader (iam.Module.Reader satisfies UserSource).
	Users UserSource
	// StudentIDs is IAM's staff-only batch student-number port.
	StudentIDs StudentIDSource
	// JudgeSource is OJD's two-method judging read port (R-W4-2).
	JudgeSource taskapp.JudgeSource
	// SyncWatermark is OJI's global last-success watermark (nil -> null).
	SyncWatermark taskapp.SyncWatermark
}

// PrivateTaskHandler is the TASK private-contract handler.
//
// The alias exists because cmd/server cannot import internal/task/internal/http
// (Go internal rule), and the Task suffix keeps the composition root's embedded
// field names unambiguous next to PrivateOrgHandler/PrivateTeamHandler.
type PrivateTaskHandler = taskhttp.PrivateHandler

// Module exposes TASK's use cases, private handler and cross-domain Reader.
type Module struct {
	Service *taskapp.Service
	Private *PrivateTaskHandler
	Reader  *Reader
	// Purger deletes one user's TASK rows (iam.app.Purger; only task_checks).
	Purger *taskapp.Purger
	// Report is TASK's read-only period-report source port.
	Report *taskapp.ReportService
}

// New builds the module: repo -> judging engine -> use cases -> HTTP adapter.
func New(deps Deps) *Module {
	clk := deps.Clock
	if clk == nil {
		clk = clock.System{}
	}
	src := func(ctx context.Context) taskrepo.DBTX { return deps.Database.Querier(ctx) }
	tasks := repo.NewTaskRepo(src)
	items := repo.NewItemRepo(src)
	targets := repo.NewTargetRepo(src)
	checks := repo.NewCheckRepo(src)
	archives := repo.NewArchiveRepo(src)

	service := taskapp.New(taskapp.Deps{
		Tasks: tasks, Items: items, Targets: targets, Checks: checks, Archives: archives,
		Judge:      taskapp.NewJudge(checks, deps.JudgeSource),
		Classes:    classDirectory{source: deps.Classes},
		Teams:      deps.Teams,
		Users:      userDirectory{source: deps.Users},
		StudentIDs: deps.StudentIDs,
		Tx:         deps.Database, Clock: clk, IDs: idGenerator(deps.IDs),
		Sync: deps.SyncWatermark, Audit: deps.Audit, Logger: deps.Logger,
	})
	return &Module{
		Service: service,
		Private: taskhttp.NewPrivateHandler(service, deps.Principal, clk),
		Reader:  &Reader{service: service, tasks: tasks, items: items, archives: archives},
		Purger:  taskapp.NewPurger(deps.Database, checks),
		Report:  taskapp.NewReportService(repo.NewReportRepo(deps.Database), service),
	}
}

// idGenerator adapts platform/ids.Generator (uuid.UUID) to the app string seam.
func idGenerator(generator *ids.Generator) taskapp.IDGenerator {
	if generator == nil {
		return nil
	}
	return uuidGenerator{generator: generator}
}

type uuidGenerator struct{ generator *ids.Generator }

// New returns the next UUIDv7 as a string.
func (g uuidGenerator) New() (string, error) {
	id, err := g.generator.New()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// classDirectory adapts ORG's reader to TASK's port (missing -> ok=false).
type classDirectory struct{ source OrgSource }

// GetClassBrief maps ORG's not-found into ok=false so callers return 404.
func (d classDirectory) GetClassBrief(ctx context.Context, classID string) (taskapp.ClassBrief, bool, error) {
	brief, err := d.source.GetClassBrief(ctx, classID)
	if err != nil {
		if isNotFound(err) {
			return taskapp.ClassBrief{}, false, nil
		}
		return taskapp.ClassBrief{}, false, err
	}
	return taskapp.ClassBrief{ID: brief.ID, Type: brief.Type, Name: brief.Name, Status: brief.Status}, true, nil
}

// ListClassMembers returns the class member ids (class type selects the column).
func (d classDirectory) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return d.source.ListClassMembers(ctx, classID, classType)
}

// GetUserClasses exposes the caller's current class ids (assistant scope).
func (d classDirectory) GetUserClasses(ctx context.Context, userID string) (taskapp.UserClasses, error) {
	org, err := d.source.GetUserOrg(ctx, userID)
	if err != nil {
		return taskapp.UserClasses{}, err
	}
	classes := taskapp.UserClasses{}
	if org.AdminClass != nil {
		classes.AdminClassID = org.AdminClass.ID
	}
	if org.ElectiveClass != nil {
		classes.ElectiveClassID = org.ElectiveClass.ID
	}
	return classes, nil
}

// userDirectory adapts IAM's reader to TASK's batch port.
type userDirectory struct{ source UserSource }

// GetUsersByIDs returns IAM's public member projections.
func (d userDirectory) GetUsersByIDs(ctx context.Context, userIDs []string) ([]taskapp.User, error) {
	users, err := d.source.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make([]taskapp.User, 0, len(users))
	for _, user := range users {
		out = append(out, taskapp.User{
			ID: user.ID, Username: user.Username, Name: user.Name,
			Role: user.Role, Status: user.Status,
		})
	}
	return out, nil
}

// isNotFound classifies ORG's domain error via its problem projection.
func isNotFound(err error) bool {
	boundary := problem.AsError(orgapp.AsProblem(err))
	return boundary != nil && boundary.Status == http.StatusNotFound
}

// --- cross-domain Reader (<=3 methods, for EXP/TEAM reuse) ------------------

// TaskBrief is the narrow task projection EXP needs.
type TaskBrief struct {
	ID        string
	Title     string
	Status    string
	CreatorID string
	StartAt   time.Time
	DueAt     time.Time
	ItemCount int
}

// MemberBrief is one resolved (or frozen) task member.
type MemberBrief struct {
	UserID   string
	Username string
	Name     string
}

// TaskSnapshot is EXP's frozen archive projection (ARCHIVED exports only).
type TaskSnapshot struct {
	TaskID     string
	Title      string
	ArchivedAt time.Time
	Members    []MemberBrief
	ItemCount  int
}

// Reader is TASK's cross-domain read surface.
type Reader struct {
	service  *taskapp.Service
	tasks    taskapp.TaskRepo
	items    taskapp.ItemRepo
	archives taskapp.ArchiveRepo
}

// TaskBrief returns one task header (404 when missing).
func (r *Reader) TaskBrief(ctx context.Context, taskID string) (TaskBrief, error) {
	task, err := r.tasks.Get(ctx, taskID)
	if err != nil {
		return TaskBrief{}, err
	}
	items, err := r.items.ListByTask(ctx, taskID)
	if err != nil {
		return TaskBrief{}, err
	}
	return TaskBrief{
		ID: task.ID, Title: task.Title, Status: task.Status, CreatorID: task.CreatorID,
		StartAt: task.StartAt, DueAt: task.DueAt, ItemCount: len(items),
	}, nil
}

// TaskMembers returns current ACTIVE members, or the frozen snapshot when archived.
func (r *Reader) TaskMembers(ctx context.Context, taskID string) ([]MemberBrief, error) {
	snapshot, archived, err := r.archives.Get(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if archived {
		members := make([]MemberBrief, 0, len(snapshot.Members))
		for _, member := range snapshot.Members {
			members = append(members, MemberBrief{UserID: member.UserID, Name: member.Name})
		}
		return members, nil
	}
	members, err := r.service.Members(ctx, taskID)
	if err != nil {
		return nil, err
	}
	out := make([]MemberBrief, 0, len(members))
	for _, member := range members {
		out = append(out, MemberBrief{UserID: member.UserID, Username: member.Username, Name: member.Name})
	}
	return out, nil
}

// TaskSnapshot returns the frozen archive projection for ARCHIVED exports.
func (r *Reader) TaskSnapshot(ctx context.Context, taskID string) (TaskSnapshot, bool, error) {
	snapshot, ok, err := r.archives.Get(ctx, taskID)
	if err != nil || !ok {
		return TaskSnapshot{}, false, err
	}
	members := make([]MemberBrief, 0, len(snapshot.Members))
	for _, member := range snapshot.Members {
		members = append(members, MemberBrief{UserID: member.UserID, Name: member.Name})
	}
	return TaskSnapshot{
		TaskID: snapshot.Task.ID, Title: snapshot.Task.Title,
		ArchivedAt: snapshot.ArchivedAt, Members: members, ItemCount: len(snapshot.Items),
	}, true, nil
}
