// Package http adapts the EXP use cases to the generated private contract.
//
// Handlers are thin (《代码怎么组织》): decode -> use case -> generated response. They
// never touch SQL and never inspect roles; failures travel as boundary errors and
// are rendered once by the composition root's ErrorEncoder.
package http

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

// exportJobsPath is the idempotency scope path (contract path, no query string).
const exportJobsPath = "/api/export-jobs"

// exportJobPath is the canonical Location prefix of one job.
const exportJobPath = "/api/export-jobs/"

// SessionReader is the narrow session seam (implemented by *session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// IdempotencyStore is the narrow idempotency seam (platform/httpapi store).
type IdempotencyStore interface {
	Begin(ctx context.Context, scope httpapi.IdempotencyScope) (httpapi.IdempotencyOutcome, error)
	Complete(ctx context.Context, scope httpapi.IdempotencyScope, statusCode int, resultID *uuid.UUID) error
}

// PrivateHandler implements the four generated export operations.
type PrivateHandler struct {
	sessions    SessionReader
	service     *app.Service
	idempotency IdempotencyStore
	clock       clock.Clock
	logger      *slog.Logger
}

// NewPrivateHandler wires the EXP private handler.
func NewPrivateHandler(sessions SessionReader, service *app.Service, idempotency IdempotencyStore,
	clk clock.Clock, logger *slog.Logger) *PrivateHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &PrivateHandler{sessions: sessions, service: service, idempotency: idempotency, clock: clk, logger: logger}
}

// actor resolves the authenticated caller through the session + IAM.
func (h *PrivateHandler) actor(ctx context.Context) (app.Actor, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return app.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	return h.service.Identify(ctx, userID)
}

// GetExportJob returns one owned job (non-owner/missing are both 404).
func (h *PrivateHandler) GetExportJob(ctx context.Context, request requestGetExportJob) (responseGetExportJob, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.Get(ctx, actor, uuid.UUID(request.Id))
	if err != nil {
		return nil, err
	}
	return privateapi.GetExportJob200JSONResponse(toExportJob(view)), nil
}

// compile-time assertion that the handler satisfies the file operation too.
var _ = func(ctx context.Context, request requestGetExportFile) (responseGetExportFile, error) {
	return (&PrivateHandler{}).GetExportJobFile(ctx, request)
}

var _ = http.StatusAccepted
