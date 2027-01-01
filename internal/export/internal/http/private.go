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

// GetExportJob returns one owned job (non-owner/missing are both 404).
func (h *PrivateHandler) GetExportJob(ctx context.Context, request requestGetExportJob) (responseGetExportJob, error) {
	actor, err := authz.FromContext(ctx)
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
