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
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

// exportJobsPath is the idempotency scope path (contract path, no query string).
const exportJobsPath = "/api/export-jobs"

// exportJobPath is the canonical Location prefix of one job.
const exportJobPath = "/api/export-jobs/"

// IdempotencyStore is the narrow idempotency seam (platform/httpapi store).
type IdempotencyStore interface {
	Begin(ctx context.Context, scope httpapi.IdempotencyScope) (httpapi.IdempotencyOutcome, error)
	Complete(ctx context.Context, scope httpapi.IdempotencyScope, statusCode int, resultID *uuid.UUID) error
}

// PrivateHandler implements the four generated export operations.
type PrivateHandler struct {
	service     *app.Service
	idempotency IdempotencyStore
	clock       clock.Clock
	logger      *slog.Logger
}

// NewPrivateHandler wires the EXP private handler.
func NewPrivateHandler(service *app.Service, idempotency IdempotencyStore,
	clk clock.Clock, logger *slog.Logger) *PrivateHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &PrivateHandler{service: service, idempotency: idempotency, clock: clk, logger: logger}
}

// actor returns the caller the platform router resolved for this request. The
// domain keys users by uuid, so a non-uuid id is simply not a session.
func (h *PrivateHandler) actor(ctx context.Context) (app.Actor, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return app.Actor{}, err
	}
	id, err := uuid.Parse(principal.UserID)
	if err != nil {
		return app.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	return app.Actor{ID: id, Name: principal.Name, Role: principal.Role}, nil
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
