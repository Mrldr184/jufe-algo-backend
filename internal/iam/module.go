// Package iam is the IAM domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package iam

import (
	"context"
	"log/slog"
	"net/http"

	"jufe-algo/internal/iam/app"
	iamhttp "jufe-algo/internal/iam/internal/http"
	"jufe-algo/internal/iam/internal/repo"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/session"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// DB is the tx-aware facade (repositories resolve the ambient tx from ctx).
	DB *db.DB
	// Sessions is the scs-backed session manager (platform/session).
	Sessions *session.Manager
	// ErrorHandler renders use-case errors (must be platform/httpapi.ErrorEncoder).
	ErrorHandler func(http.ResponseWriter, *http.Request, error)
	// RequestErrorHandler renders body-decoding failures as problem+json 400.
	RequestErrorHandler func(http.ResponseWriter, *http.Request, error)

	// Use-case collaborators (all injected, never package-level).
	IDs         app.IDGenerator
	Clock       app.Clock
	Audit       audit.Writer
	Config      app.ConfigReader // teacher invite code lives in ops.system_configs
	Purgers     app.Purgers      // per-domain DB-only deleters (production wires all eight)
	ExportFiles app.FilePurger   // after-commit export archive cleanup (W3)
	// ClaimRegistrar is the ORG-owned claim orchestration (nil only in partial test wiring).
	ClaimRegistrar iamhttp.ClaimRegistrar
	// Classes resolves a user's current classes for GET /api/users/{id}; the
	// composition root adapts ORG's Reader (IAM must not import ORG).
	Classes ClassDirectory
	// OJAccounts resolves the public platform+username list for the user-profile
	// contract; the composition root adapts OJI's Reader (IAM must not import OJI).
	OJAccounts OJAccountDirectory
	Logger     *slog.Logger
}

// Handler type aliases so cmd/server can compose them without importing the
// internal/http package (Go internal rule: only internal/iam/... may import it).
type (
	PublicHandler      = iamhttp.PublicHandler
	SessionHandler     = iamhttp.SessionHandler
	PrivateHandler     = iamhttp.PrivateHandler
	ClassRef           = iamhttp.ClassRef
	ClassDirectory     = iamhttp.ClassDirectory
	OJAccountRef       = iamhttp.OJAccountRef
	OJAccountDirectory = iamhttp.OJAccountDirectory
)

// ClassDirectoryFunc adapts a plain function to ClassDirectory (cmd/server uses
// it to resolve ORG lazily, because ORG is constructed after IAM).
type ClassDirectoryFunc func(ctx context.Context, userID string) (admin, elective *ClassRef, err error)

// GetUserClasses implements ClassDirectory.
func (f ClassDirectoryFunc) GetUserClasses(ctx context.Context, userID string) (admin, elective *ClassRef, err error) {
	return f(ctx, userID)
}

// OJAccountDirectoryFunc adapts a plain function to OJAccountDirectory (cmd/server
// uses it to resolve OJI lazily, because OJI is constructed after IAM).
type OJAccountDirectoryFunc func(ctx context.Context, userID string) ([]OJAccountRef, error)

// ListUserOJAccounts implements OJAccountDirectory.
func (f OJAccountDirectoryFunc) ListUserOJAccounts(ctx context.Context, userID string) ([]OJAccountRef, error) {
	return f(ctx, userID)
}

// Module exposes the IAM HTTP surface and the cross-domain app ports.
type Module struct {
	Sessions *iamhttp.SessionHandler
	Public   *iamhttp.PublicHandler
	Private  *iamhttp.PrivateHandler

	// App ports other domains may call (ORG calls Registrar inside its tx).
	Login        *app.Service
	Registration *app.RegistrationService
	// Reader is the cross-domain read surface ORG uses for roster commits.
	Reader     *app.Reader
	Profile    *app.ProfileService
	AdminUsers *app.AdminUserService
	Deletion   *app.DeleteService
	// NameSync is the ADMIN-roster name projection ORG calls inside its import tx.
	NameSync *app.NameSyncer
	// Report is IAM's read-only period-report source port.
	Report *app.ReportService

	errorHandler        func(http.ResponseWriter, *http.Request, error)
	requestErrorHandler func(http.ResponseWriter, *http.Request, error)
}

// New builds the module: repo -> use cases -> http adapter.
func New(deps Deps) *Module {
	users := repo.NewUserRepo(deps.DB.Pool())
	login := app.NewService(users, deps.Sessions, nil)
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	hasher := app.Argon2idHasher{}
	registration := app.NewRegistrationService(users, users, deps.DB, deps.IDs, hasher,
		deps.Config, deps.Clock, deps.Audit, logger)
	profile := app.NewProfileService(users, users, nil, hasher, deps.DB, deps.Clock, deps.Audit,
		deps.Sessions, logger)
	adminUsers := app.NewAdminUserService(users, users, users, deps.DB, hasher, deps.Clock, deps.Audit, logger)
	deletion := app.NewDeleteService(users, users, users, deps.DB, deps.Purgers,
		deps.ExportFiles, deps.Clock, deps.Audit, logger)
	sessionHandler := iamhttp.NewSessionHandler(login)
	privateHandler := iamhttp.NewPrivateHandler(deps.Sessions, users, profile, adminUsers, deletion,
		deps.Classes, deps.OJAccounts, deps.Clock)
	return &Module{
		Sessions:     sessionHandler,
		Public:       iamhttp.NewPublicHandler(sessionHandler, registration, profile, deps.ClaimRegistrar),
		Private:      privateHandler,
		Login:        login,
		Registration: registration,
		Reader:       app.NewReader(users),
		Profile:      profile,
		AdminUsers:   adminUsers,
		Deletion:     deletion,
		NameSync:     app.NewNameSyncer(users),
		Report:       app.NewReportService(repo.NewReportRepo(deps.DB)),
		errorHandler: deps.ErrorHandler, requestErrorHandler: deps.RequestErrorHandler,
	}
}

// PrincipalOf builds an authz principal for the app ports (cmd/server owns the
// actual session lookup; this helper keeps the mapping in one place).
func PrincipalOf(userID, role string) authz.Principal {
	return authz.Principal{UserID: userID, Role: authz.Role(role)}
}
