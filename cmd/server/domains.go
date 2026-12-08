package main

// Domain graph assembly (03 §1.7 single composition root).
//
// Construction order follows the dependency direction: IAM has no domain
// dependency, ORG needs IAM's reader + registrar, OJD resolves the session
// principal through IAM, ADM (OPS) reads identities, and the four W5 domains
// (CUL/CNT/EXP/OPS) consume IAM/ORG/OJD through their app-level ports only.
//
// IAM is constructed FIRST even though its account-deletion set names the CUL/CNT/
// EXP purgers: those are late-bound adapters (lateModules) bound before the HTTP
// server starts, exactly like the ORG claim closure. A package-level registry would
// be mutable global state (arch gate forbids it).

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"jufe-algo/internal/adm"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// domainSet is every domain module the composition root assembles. OJI is filled
// right after construction because its River enqueuer must exist before the client.
type domainSet struct {
	IAM     *iam.Module
	Org     *org.Module
	OJD     *ojdata.Module
	OJI     *oji.Module
	Culture *culture.Module
	Content *content.Module
	Export  *export.Module
	ADM     *adm.Module
}

// newDomains builds the complete domain graph.
func newDomains(cfg config.Config, database *db.DB, logger *slog.Logger,
	sessions *session.Manager, enqueuers *w5Enqueuers) (*domainSet, error) {
	late := &lateModules{}
	iamModule, orgModule, ojdataModule := newCoreModules(database, logger, sessions, late)
	admModule := newADMModule(database, logger, sessions, iamModule)
	cultureModule, contentModule, exportModule, err := newW5Modules(cfg, database, logger,
		sessions, iamModule, orgModule, ojdataModule, admModule, enqueuers)
	if err != nil {
		return nil, err
	}
	late.bind(cultureModule, contentModule, exportModule)
	return &domainSet{
		IAM: iamModule, Org: orgModule, OJD: ojdataModule, ADM: admModule,
		Culture: cultureModule, Content: contentModule, Export: exportModule,
	}, nil
}

// newCoreModules builds IAM, ORG and OJD (the W1~W4 domains).
//
// IAM and ORG depend on each other: IAM claims a student through ORG's roster
// match, while ORG resolves student numbers through IAM's reader. The closure
// defers the ORG reference until after both constructors ran; it is assigned
// before the HTTP server starts, so no request observes the nil window.
func newCoreModules(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	late *lateModules) (*iam.Module, *org.Module, *ojdata.Module) {
	pool := database.Pool()
	var orgModule *org.Module
	claim := claimRegistrarFunc(func(ctx context.Context, input iamapp.StudentRegistration) (iamapp.User, error) {
		if orgModule == nil {
			return iamapp.User{}, problem.ErrUnavailable("学生认领注册尚未接线。")
		}
		return orgModule.Claim.RegisterClaim(ctx, input)
	})
	iamModule := iam.New(iam.Deps{
		DB:                  database,
		Sessions:            sessions,
		ErrorHandler:        httpapi.ErrorEncoder(logger),
		RequestErrorHandler: httpapi.RequestErrorEncoder(),
		IDs:                 ids.New(clock.System{}),
		Clock:               clock.System{},
		Audit:               adm.NewAuditWriter(pool, logger),
		Config:              adm.NewConfigReader(pool),
		// Per-domain DB-only deleters: W3/W4 own theirs, W5 lands here.
		Purgers:        late.purgers(),
		ExportFiles:    late.exportFiles(),
		ClaimRegistrar: claim,
		Logger:         logger,
	})
	orgModule = org.New(org.Deps{
		Database: database, Clock: clock.System{}, Audit: adm.NewAuditWriter(pool, logger),
		Logger: logger, IAMReader: iamModule.Reader, UserReader: iamModule.Reader,
		Registrar: iamModule.Registration, Sessions: sessions,
	})
	ojdataModule := ojdata.New(ojdata.Deps{
		Pool: pool, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		TxRunner: database, Principal: ojdataPrincipalResolver(sessions, iamModule.Reader),
	})
	return iamModule, orgModule, ojdataModule
}

// newADMModule builds the OPS domain (operation logs + system configs). Its audit
// writer is the module-owned platform/ids implementation other W5 domains reuse.
func newADMModule(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module) *adm.Module {
	return adm.New(adm.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		// Audit nil: the module falls back to its own platform/ids writer.
		Sessions: sessions, Identities: iamModule.Reader, Logger: logger,
	})
}

// newW5Modules builds the four W5 domains (CUL/CNT/EXP/OPS helpers).
func newW5Modules(cfg config.Config, database *db.DB, logger *slog.Logger,
	sessions *session.Manager, iamModule *iam.Module, orgModule *org.Module,
	ojdataModule *ojdata.Module, admModule *adm.Module,
	enqueuers *w5Enqueuers) (*culture.Module, *content.Module, *export.Module, error) {
	// CUL creates yyyy/mm below the upload root on the first upload; creating the
	// root here makes a read-only deployment fail at startup instead of at first
	// upload (0700, same as platform/storage). EXP creates its own export root in New.
	if err := os.MkdirAll(cfg.UploadDir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("create upload dir: %w", err)
	}
	cultureModule := culture.New(culture.Deps{
		DB: database, Sessions: sessions, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: admModule.Writer, IAMReader: iamModule.Reader,
		UploadDir: cfg.UploadDir, Logger: logger,
	})
	contentModule := content.New(content.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: admModule.Writer, Sessions: sessions,
		IdentityReader: iamModule.Reader, ActiveUsers: iamModule.Reader,
		BroadcastEnqueuer: enqueuers.content, Logger: logger,
	})
	exportModule := export.New(export.Deps{
		Database: database, Clock: clock.System{}, IDs: ids.New(clock.System{}),
		Audit: admModule.Writer, Sessions: sessions,
		Identities:  iamIdentityAdapter{reader: iamModule.Reader},
		Org:         orgReaderAdapter{reader: orgModule.Reader},
		Submissions: submissionAdapter{service: ojdataModule.Export},
		Enqueuer:    enqueuers.export, ExportDir: cfg.ExportDir, Logger: logger,
	})
	return cultureModule, contentModule, exportModule, nil
}
