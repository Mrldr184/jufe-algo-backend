// Package iam is the IAM domain module: the single assembly entry point.
//
// Structure per 03 §1.1: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package iam

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/iam/app"
	iamhttp "jufe-algo/internal/iam/internal/http"
	"jufe-algo/internal/iam/internal/repo"
	"jufe-algo/internal/platform/session"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// Pool is the shared pgx pool (IAM reads iam.users only).
	Pool *pgxpool.Pool
	// Sessions is the scs-backed session manager (platform/session).
	Sessions *session.Manager
	// ErrorHandler renders use-case errors (must be platform/httpapi.ErrorEncoder).
	ErrorHandler func(http.ResponseWriter, *http.Request, error)
	// RequestErrorHandler renders body-decoding failures as problem+json 400.
	RequestErrorHandler func(http.ResponseWriter, *http.Request, error)
}

// Module exposes the IAM HTTP surface for the public contract.
type Module struct {
	Sessions *iamhttp.SessionHandler

	errorHandler        func(http.ResponseWriter, *http.Request, error)
	requestErrorHandler func(http.ResponseWriter, *http.Request, error)
}

// New builds the module: repo -> use case -> http adapter.
func New(deps Deps) *Module {
	users := repo.NewUserRepo(deps.Pool)
	service := app.NewService(users, deps.Sessions, nil)
	return &Module{
		Sessions:            iamhttp.NewSessionHandler(service),
		errorHandler:        deps.ErrorHandler,
		requestErrorHandler: deps.RequestErrorHandler,
	}
}

// PublicHandler returns the generated public handler for /api/auth/*.
//
// Response/request error handlers are injected so that a use-case error (401) and a
// body-decode error (400) leave as problem+json instead of the generator's default
// text/plain (H §4-7: 生成 handler 的 404/405/500 必须替换为 problem+json).
func (m *Module) PublicHandler() http.Handler {
	options := publicapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  m.requestErrorHandler,
		ResponseErrorHandlerFunc: m.errorHandler,
	}
	return publicapi.Handler(publicapi.NewStrictHandlerWithOptions(m.Sessions, nil, options))
}
