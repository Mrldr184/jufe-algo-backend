package main

import (
	"context"
	"fmt"
	"log/slog"

	"jufe-algo/internal/adm"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	ojiapp "jufe-algo/internal/oji/app"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
	"jufe-algo/internal/task"
	"jufe-algo/internal/team"
)

// Domain assembly (《代码怎么组织》 / 《本地跑起来》): the composition root builds every module in
// dependency order, IAM -> ORG -> TEAM -> OJD -> OJI -> TASK.
//
// Nothing here has business logic — only construction order and port adaptation.

// domainModules is the assembled domain set. One struct (instead of a growing list of
// constructor return values) keeps the router wiring readable and lets TASK receive
// every port it needs without the composition root reaching into repositories.
type domainModules struct {
	iam    *iam.Module
	org    *org.Module
	team   *team.Module
	ojdata *ojdata.Module
	oji    *oji.Module
	task   *task.Module
	// adm is the OPS slice (operation logs + system configs); the domains reuse
	// its audit writer so every admin action lands in the same table.
	adm *adm.Module
	// Domains are attached by attachW5Domains after the core graph exists: CUL
	// needs IAM's reader, CNT needs the broadcast enqueuer, EXP needs OJD's export
	// read model plus IAM/ORG readers.
	culture *culture.Module
	content *content.Module
	export  *export.Module
	// ojiRun bundles the OJI module plus the server-fetch pipeline and the contest
	// calendar the River workers drive.
	ojiRun *ojiRuntime
	// enqueuer is bound to the River client right after it exists (oji_river.go).
	enqueuer *ojiSyncEnqueuer
	// enqueuers are the CNT/EXP adapters, bound to the same River client.
	enqueuers *w5Enqueuers
	// late holds the account-deletion hooks IAM captured at construction; they
	// resolve the module pointers at call time (late_modules.go).
	late *lateModules
	// auditWriter is the shared audit writer created before ADM is built.
	auditWriter audit.Writer
}

// newDomains builds every module. OJI's sync-job use case is a River worker, so all
// domains exist before the River client is assembled.
func newDomains(database *db.DB, logger *slog.Logger, sessions *session.Manager) *domainModules {
	enqueuer := newOJISyncEnqueuer(logger)
	enqueuers := newW5Enqueuers()
	auditWriter := adm.NewAuditWriter(database.Pool(), logger)
	purgers := purgerHolders{
		org:  &deferredPurger{domain: "org"},
		team: &deferredPurger{domain: "team"},
		oji:  &deferredPurger{domain: "oji"},
		ojd:  &deferredPurger{domain: "ojd"},
		task: &deferredPurger{domain: "task"},
	}
	// Deletion hooks are deferred the same way: IAM is built before CUL/CNT/EXP,
	// so it receives adapters that resolve the module pointers at call time.
	late := &lateModules{}

	ojAccounts := &deferredOJAccounts{}
	iamModule, orgModule := newIdentityModules(database, logger, sessions, auditWriter, purgers, late, ojAccounts)
	purgers.org.bind(orgModule.Purger)
	teamModule := newTeamModule(database, logger, auditWriter, iamModule)
	// Each purger is handed to IAM as soon as its domain exists; every holder is bound
	// before the HTTP server starts, so the deletion transaction never sees a nil.
	purgers.team.bind(teamModule.Purger)

	boundPlatforms := &deferredBoundPlatforms{}
	modules := &domainModules{
		iam: iamModule, org: orgModule, team: teamModule,
		ojdata:      newOJDModule(database, iamModule, orgModule, teamModule, boundPlatforms),
		enqueuers:   enqueuers,
		late:        late,
		auditWriter: auditWriter,
	}
	purgers.ojd.bind(modules.ojdata.UserPurger)
	modules.ojiRun = newOJIRuntime(database, logger, iamModule, modules.ojdata, enqueuer,
		auditWriter)
	modules.oji = modules.ojiRun.module
	boundPlatforms.bind(modules.oji.Reader)
	ojAccounts.bind(modules.oji.Reader)
	purgers.oji.bind(modules.oji.Purger)
	modules.task = newTaskModule(database, logger, auditWriter, modules)
	purgers.task.bind(modules.task.Purger)
	modules.enqueuer = enqueuer
	return modules
}

// newIdentityModules builds IAM and ORG.
//
// IAM and ORG depend on each other: IAM claims a student through ORG's roster match,
// while ORG resolves student numbers and member summaries through IAM's reader. The
// closure below defers the ORG reference until after both constructors ran; it is
// assigned before the HTTP server starts, so no request observes the nil window.
// A package-level variable would be mutable global state (arch gate forbids it).
func newIdentityModules(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	auditWriter audit.Writer, purgers purgerHolders, late *lateModules,
	ojAccounts iam.OJAccountDirectory) (*iam.Module, *org.Module) {
	pool := database.Pool()
	var orgModule *org.Module
	claim := claimRegistrarFunc(func(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error) {
		if orgModule == nil {
			return iamapp.User{}, problem.ErrUnavailable("学生认领注册尚未接线。")
		}
		return orgModule.Claim.RegisterClaim(ctx, input)
	})
	classes := newClassDirectory(func() *org.Module { return orgModule })
	iamModule := iam.New(iam.Deps{
		DB:                  database,
		Sessions:            sessions,
		ErrorHandler:        httpapi.ErrorEncoder(logger),
		RequestErrorHandler: httpapi.RequestErrorEncoder(),
		IDs:                 ids.New(clock.System{}),
		Clock:               clock.System{},
		Audit:               auditWriter,
		Config:              adm.NewConfigReader(pool),
		// TEAM/TASK/OJD are built after IAM (they read IAM's user directory) yet the
		// account deletion must purge their rows in the same transaction (《用户与登录》);
		// newDomains binds each holder right after its domain exists.
		Purgers: iamapp.Purgers{
			Org: purgers.org, Team: purgers.team, OJI: purgers.oji, OJD: purgers.ojd, Task: purgers.task,
			Culture: purgerFunc(late.deleteCulture), Content: purgerFunc(late.deleteContent),
			Export: purgerFunc(late.deleteExport),
		},
		// EXP archive files are removed after commit (《用户与登录》 #2), never inside the tx.
		ExportFiles:    late.exportFiles(),
		ClaimRegistrar: claim,
		Classes:        classes,
		OJAccounts:     ojAccounts,
		Logger:         logger,
	})
	orgModule = org.New(org.Deps{
		Database:   database,
		Clock:      clock.System{},
		Audit:      auditWriter,
		Logger:     logger,
		IAMReader:  iamModule.Reader,
		UserReader: iamModule.Reader,
		Registrar:  iamModule.Registration,
		// ADMIN roster imports sync display names inside the same transaction.
		NameSyncer: iamModule.NameSync,
	})
	return iamModule, orgModule
}

// newClassDirectory adapts ORG's Reader to IAM's class port. The getter keeps
// the ORG reference late-bound: IAM is constructed before ORG.
func newClassDirectory(module func() *org.Module) iam.ClassDirectory {
	return iam.ClassDirectoryFunc(func(ctx context.Context, userID string) (*iam.ClassRef, *iam.ClassRef, error) {
		current := module()
		if current == nil {
			return nil, nil, nil
		}
		view, err := current.Reader.GetUserOrg(ctx, userID)
		if err != nil {
			return nil, nil, err
		}
		var admin, elective *iam.ClassRef
		if view.AdminClass != nil {
			admin = &iam.ClassRef{ID: view.AdminClass.ID, Name: view.AdminClass.Name}
		}
		if view.ElectiveClass != nil {
			elective = &iam.ClassRef{ID: view.ElectiveClass.ID, Name: view.ElectiveClass.Name}
		}
		return admin, elective, nil
	})
}

// newTeamModule builds TEAM. Its only cross-domain dependency is IAM's user reader;
// the team Purger is handed to IAM separately (see newDomains).
func newTeamModule(database *db.DB, logger *slog.Logger,
	auditWriter audit.Writer, iamModule *iam.Module) *team.Module {
	return team.New(team.Deps{
		Database: database,
		Clock:    clock.System{},
		IDs:      ids.New(clock.System{}),
		Audit:    auditWriter,
		Logger:   logger,
		Users:    iamModule.Reader,
	})
}

// newOJDModule builds OJD. Team statistics resolve the team header through TEAM's
// cross-domain reader; class statistics resolve members through ORG's reader, so
// request-path reads here only go through readers and GET /api/classes/{id}/statistics
// cannot hit a nil member source. OJD read-model jobs may read ADR-019 whitelisted
// schemas directly; that is separate from this request-path wiring.
func newOJDModule(database *db.DB, iamModule *iam.Module,
	orgModule *org.Module, teamModule *team.Module, boundPlatforms boundPlatformSource) *ojdata.Module {
	return ojdata.New(ojdata.Deps{
		Pool:         database.Pool(),
		Clock:        clock.System{},
		IDs:          ids.New(clock.System{}),
		Tx:           database,
		ClassMembers: orgClassMembers{reader: orgModule.Reader},
		Teams:        ojdTeamLookup{reader: teamModule.Reader},
		UserReader:   iamModule.Reader,
		OrgReader:    orgModule.Reader,
		// OJD is built before OJI (OJI consumes OJD's ingest/purger ports), so this
		// adapter is bound to OJI's reader once the OJI module exists.
		BoundPlatforms: boundPlatforms,
	})
}

// boundPlatformSource is the narrow binding read surface OJD needs from OJI.
type boundPlatformSource interface {
	ListBoundPlatforms(ctx context.Context, userID string) ([]string, error)
}

// deferredBoundPlatforms late-binds OJI's reader into OJD. An unbound adapter
// fails loudly: reporting every platform as unbound would silently turn the
// statistics page into "not linked" instead of surfacing the wiring bug.
type deferredBoundPlatforms struct{ reader boundPlatformSource }

// bind attaches OJI's reader; newDomains calls it before the HTTP server starts.
func (d *deferredBoundPlatforms) bind(reader boundPlatformSource) { d.reader = reader }

// ListBoundPlatforms implements ojdata/app.BoundPlatformSource.
func (d *deferredBoundPlatforms) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	if d.reader == nil {
		return nil, errHookUnbound("oji bound platforms")
	}
	return d.reader.ListBoundPlatforms(ctx, userID)
}

// ojAccountSource is the narrow public binding-handle read surface IAM needs from
// OJI. OJI is built after IAM, so the adapter below resolves its Reader late.
type ojAccountSource interface {
	ListAccountHandles(ctx context.Context, userID string) ([]ojiapp.AccountHandle, error)
}

// deferredOJAccounts late-binds OJI's Reader into IAM's profile port. An unbound
// adapter fails loudly instead of pretending every profile has no OJ accounts.
type deferredOJAccounts struct{ reader ojAccountSource }

// bind attaches OJI's reader; newDomains calls it before the HTTP server starts.
func (d *deferredOJAccounts) bind(reader ojAccountSource) { d.reader = reader }

// ListUserOJAccounts implements iam.OJAccountDirectory.
func (d *deferredOJAccounts) ListUserOJAccounts(ctx context.Context, userID string) ([]iam.OJAccountRef, error) {
	if d.reader == nil {
		return nil, fmt.Errorf("cmd/server: oji account handle reader is not bound")
	}
	handles, err := d.reader.ListAccountHandles(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]iam.OJAccountRef, 0, len(handles))
	for _, handle := range handles {
		out = append(out, iam.OJAccountRef{Platform: handle.Platform, Username: handle.Username})
	}
	return out, nil
}

var _ iam.OJAccountDirectory = (*deferredOJAccounts)(nil)

// newTaskModule builds TASK wired to every port it declares: ORG classes, TEAM
// directory, IAM users, OJD judging, OJI sync watermark.
func newTaskModule(database *db.DB, logger *slog.Logger,
	auditWriter audit.Writer, modules *domainModules) *task.Module {
	return task.New(task.Deps{
		Database:      database,
		Clock:         clock.System{},
		IDs:           ids.New(clock.System{}),
		Audit:         auditWriter,
		Logger:        logger,
		Classes:       modules.org.Reader,
		Teams:         taskTeamDirectory{reader: modules.team.Reader},
		Users:         modules.iam.Reader,
		StudentIDs:    modules.iam.Reader,
		JudgeSource:   modules.ojdata.TaskJudge,
		SyncWatermark: modules.oji.Reader,
	})
}

// claimRegistrarFunc adapts a function to IAM's claim-registration port.
//
// It exists to break the IAM <-> ORG construction cycle: the composition root needs
// ORG's claim use case inside IAM's constructor, while ORG needs IAM's registration
// use case inside its own constructor. A function value lets serve.go assign the
// ORG module right after construction, before any request is served.

type claimRegistrarFunc func(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error)

// RegisterClaim implements the IAM claim port.
func (f claimRegistrarFunc) RegisterClaim(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error) {
	return f(ctx, input)
}
