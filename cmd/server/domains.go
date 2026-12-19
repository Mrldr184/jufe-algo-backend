package main

// W5 domain assembly (CUL/CNT/EXP) on top of the W1~W4 graph.
//
// The core graph (IAM/ORG/TEAM/OJD/OJI/TASK + ADM) is built by newDomains in
// domain_wiring.go. The three W5 domains are attached afterwards because they need
// runtime configuration (upload/export directories) and IAM's deletion hooks are
// late-bound: IAM is constructed first, its Purgers resolve the W5 modules at call
// time (late_modules.go), and attachW5Domains binds them before the HTTP server
// starts. A package-level registry would be mutable global state (arch gate forbids
// it).

import (
	"fmt"
	"log/slog"
	"os"

	"jufe-algo/internal/adm"
	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/session"
)

// newADMModule builds the OPS domain (operation logs + system configs). Its audit
// writer is the module-owned platform/ids implementation other W5 domains reuse.
func newADMModule(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, reports admapp.PeriodReportSources) *adm.Module {
	// 数据源新鲜度读口（《数据从哪里来》）：读 OJI 的 oj.source_health，只读、不在请求路径
	// 探测上游；/healthz 不挂它，所以探针 body 不变。
	sourceHealth := oji.NewSourceHealthReader(database, logger)
	return adm.New(adm.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		// Audit nil: the module falls back to its own platform/ids writer.
		Sessions: sessions, Identities: iamModule.Reader, Logger: logger,
		Reports: reports,
		// Same probe wiring as /healthz plus the source section: one health
		// implementation, two surfaces.
		Health: admHealthAdapter(adminHealthDeps(database.Pool(), sourceStatusProbe(sourceHealth))),
	})
}

// attachW5Domains builds CUL/CNT/EXP and binds the IAM account-deletion hooks. It
// must run before the router and River client are assembled (both consume the
// modules) and before serving any request.
func attachW5Domains(cfg config.Config, database *db.DB, logger *slog.Logger,
	sessions *session.Manager, modules *domainModules) error {
	cultureModule, contentModule, exportModule, err := newW5Modules(cfg, database, logger,
		sessions, modules)
	if err != nil {
		return err
	}
	modules.culture, modules.content, modules.export = cultureModule, contentModule, exportModule
	modules.adm = newADMModule(database, logger, sessions, modules.iam, periodReportSources(modules))
	// Bind now that the modules exist: an unbound hook fails the deletion transaction
	// loudly instead of silently skipping a domain's rows.
	modules.late.bind(cultureModule, contentModule, exportModule)
	return nil
}

// periodReportSources assembles each owner module's read-only Report port; ADM's
// own ops source is filled by its module constructor.
func periodReportSources(m *domainModules) admapp.PeriodReportSources {
	return admapp.PeriodReportSources{
		IAM: m.iam.Report, ORG: m.org.Report, Team: m.team.Report, Task: m.task.Report,
		OJD: m.ojdata.Report, OJI: m.oji.Report, Culture: m.culture.Report,
		Content: m.content.Report, Export: m.export.Report,
	}
}

// newW5Modules builds the three W5 domains (CUL/CNT/EXP) from the core modules and
// their app-level ports.
func newW5Modules(cfg config.Config, database *db.DB, logger *slog.Logger,
	sessions *session.Manager, modules *domainModules) (*culture.Module, *content.Module, *export.Module, error) {
	// CUL creates yyyy/mm below the upload root on the first upload; creating the
	// root here makes a read-only deployment fail at startup instead of at first
	// upload (0700, same as platform/storage). EXP creates its own export root in New.
	if err := os.MkdirAll(cfg.UploadDir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("create upload dir: %w", err)
	}
	cultureModule := culture.New(culture.Deps{
		DB: database, Sessions: sessions, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: modules.auditWriter, IAMReader: modules.iam.Reader,
		UploadDir: cfg.UploadDir, Logger: logger,
		AssetGC: culture.AssetGCPolicy{
			Interval: cfg.CultureAssetGC.Interval,
			Grace:    cfg.CultureAssetGC.Grace,
			Batch:    cfg.CultureAssetGC.Batch,
			DryRun:   cfg.CultureAssetGC.DryRun,
		},
	})
	contentModule := content.New(content.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: modules.auditWriter, Sessions: sessions,
		IdentityReader: modules.iam.Reader, ActiveUsers: modules.iam.Reader,
		BroadcastEnqueuer: modules.enqueuers.content, Logger: logger,
	})
	exportModule := export.New(export.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: modules.auditWriter, Sessions: sessions,
		Identities:  iamIdentityAdapter{reader: modules.iam.Reader},
		Org:         orgReaderAdapter{reader: modules.org.Reader},
		Team:        teamSourceAdapter{reader: modules.team.Reader},
		Task:        taskSourceAdapter{reader: modules.task.Reader},
		Submissions: submissionAdapter{service: modules.ojdata.Export},
		Enqueuer:    modules.enqueuers.export, ExportDir: cfg.ExportDir, Logger: logger,
	})
	return cultureModule, contentModule, exportModule, nil
}
