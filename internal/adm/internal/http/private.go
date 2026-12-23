// Package http adapts the ADM use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never inspect roles themselves; authorization goes
// through the single authz policy table and failures are rendered once by the
// composition root's ErrorEncoder.
package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// SessionReader is the narrow session seam (implemented by *session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// PrivateHandler implements the OPS operations of the generated private
// contract (operation logs + system configs). The composition root embeds it
// next to the other domain handlers, so it implements only its own subset.
type PrivateHandler struct {
	logs     *admapp.OperationLogService
	configs  *admapp.SystemConfigService
	users    admapp.UserReader
	sessions SessionReader
	clock    clock.Clock
	health   admapp.HealthProvider
	reports  *admapp.PeriodReportService
}

// NewPrivateHandler wires the ADM private handler.
//
// health is the shared system-health collector (cmd/server adapts
// httpapi.Snapshot onto it): the ADMIN diagnostics endpoint and /healthz then have
// exactly one implementation and cannot drift.
func NewPrivateHandler(logs *admapp.OperationLogService, configs *admapp.SystemConfigService,
	users admapp.UserReader, sessions SessionReader, clk clock.Clock,
	health admapp.HealthProvider, reports ...*admapp.PeriodReportService) *PrivateHandler {
	if clk == nil {
		clk = clock.System{}
	}
	h := &PrivateHandler{logs: logs, configs: configs, users: users, sessions: sessions,
		clock: clk, health: health}
	if len(reports) > 0 {
		h.reports = reports[0]
	}
	return h
}

// actor resolves the real operator from the session (401 when anonymous). The
// role and display-name snapshot come from IAM's reader, never from the client.
func (h *PrivateHandler) actor(ctx context.Context) (admapp.Actor, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return admapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	if h.users == nil {
		return admapp.Actor{}, problem.ErrUnavailable("用户读取端口未接线。")
	}
	summaries, err := h.users.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return admapp.Actor{}, err
	}
	if len(summaries) == 0 {
		return admapp.Actor{}, problem.ErrUnauthenticated("账号不存在或已被删除。")
	}
	summary := summaries[0]
	name := summary.Name
	if name == "" {
		name = summary.Username
	}
	return admapp.Actor{
		ID: summary.ID, Name: name, Role: summary.Role,
		RequestID: problem.TraceID(ctx),
	}, nil
}

// authorize is the single authorization point for the OPS operations: the
// operation_logs/config reads and writes use admin.operation_logs_config, the system
// health read uses admin.system_health (《权限与可见性》, both ADMIN-only). It runs before any
// key or cursor validation so non-admins never learn whether a config key exists.
func (h *PrivateHandler) authorize(ctx context.Context, action authz.Action) (admapp.Actor, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return admapp.Actor{}, err
	}
	if err := authz.Authorize(
		authz.Principal{UserID: actor.ID, Role: authz.Role(actor.Role)},
		action, authz.Attrs{}); err != nil {
		return admapp.Actor{}, err
	}
	return actor, nil
}

// GetOperationLogs implements GET /api/operation-logs.
func (h *PrivateHandler) GetOperationLogs(ctx context.Context, request privateapi.GetOperationLogsRequestObject) (privateapi.GetOperationLogsResponseObject, error) {
	if _, err := h.authorize(ctx, authz.AdminOperationLogs); err != nil {
		return nil, err
	}
	limit, err := h.limit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	query, err := operationLogFilter(request.Params, limit)
	if err != nil {
		return nil, err
	}
	current := currentCursor(request.Params.Cursor)
	if current != "" {
		createdAt, id, decodeErr := h.decodeLogCursor(current)
		if decodeErr != nil {
			return nil, decodeErr
		}
		query.BeforeCreatedAt, query.BeforeID = &createdAt, &id
	}
	page, err := h.logs.List(ctx, query)
	if err != nil {
		return nil, admapp.AsProblem(err)
	}
	next, err := h.encodeLogCursor(page.Next)
	if err != nil {
		return nil, err
	}
	links := h.links("/api/operation-logs", operationLogValues(request.Params, query), limit, current, next)
	return privateapi.GetOperationLogs200JSONResponse(privateapi.OperationLogsPage{
		Items: toAPIOperationLogs(page.Items), Self: links.Self, First: links.First,
		Last: links.Last, Next: links.Next, Prev: links.Prev,
	}), nil
}

// GetSystemConfigs implements GET /api/system-configs (key summaries only).
func (h *PrivateHandler) GetSystemConfigs(ctx context.Context, _ privateapi.GetSystemConfigsRequestObject) (privateapi.GetSystemConfigsResponseObject, error) {
	if _, err := h.authorize(ctx, authz.AdminOperationLogs); err != nil {
		return nil, err
	}
	keys, err := h.configs.List(ctx)
	if err != nil {
		return nil, admapp.AsProblem(err)
	}
	return privateapi.GetSystemConfigs200JSONResponse(toAPISystemConfigKeys(keys)), nil
}

// GetSystemConfig implements GET /api/system-configs/{key} (value included).
func (h *PrivateHandler) GetSystemConfig(ctx context.Context, request privateapi.GetSystemConfigRequestObject) (privateapi.GetSystemConfigResponseObject, error) {
	if _, err := h.authorize(ctx, authz.AdminOperationLogs); err != nil {
		return nil, err
	}
	config, err := h.configs.Get(ctx, request.Key)
	if err != nil {
		return nil, admapp.AsProblem(err)
	}
	return privateapi.GetSystemConfig200JSONResponse(toAPISystemConfig(config)), nil
}

// PatchSystemConfig implements PATCH /api/system-configs/{key} (upsert, 422 on
// a structural violation). Exactly one audit row is written by the use case.
func (h *PrivateHandler) PatchSystemConfig(ctx context.Context, request privateapi.PatchSystemConfigRequestObject) (privateapi.PatchSystemConfigResponseObject, error) {
	actor, err := h.authorize(ctx, authz.AdminOperationLogs)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	config, err := h.configs.Update(ctx, actor, request.Key, request.Body.Value)
	if err != nil {
		return nil, admapp.AsProblem(err)
	}
	return privateapi.PatchSystemConfig200JSONResponse(toAPISystemConfigWriteResult(config)), nil
}

// GetAdminSystemHealth implements GET /api/admin/system/health.
//
// It returns the SAME snapshot /healthz serves (one collector, platform/httpapi.Snapshot),
// but always with HTTP 200: the private contract renders failures as problem+json, so a
// 503 would drop the very fields the admin page needs (status/db/migration/river). The
// degradation is carried in the body instead. Read-only: no audit row (reading your own
// runtime state is not a governance action).
func (h *PrivateHandler) GetAdminSystemHealth(ctx context.Context, _ privateapi.GetAdminSystemHealthRequestObject) (privateapi.GetAdminSystemHealthResponseObject, error) {
	if _, err := h.authorize(ctx, authz.AdminSystemHealth); err != nil {
		return nil, err
	}
	if h.health == nil {
		return nil, problem.ErrUnavailable("健康检查端口未接线。")
	}
	return privateapi.GetAdminSystemHealth200JSONResponse(toAPIAdminSystemHealth(h.health(ctx))), nil
}

// limit resolves the contract page bounds (1..100, default 20).
func (h *PrivateHandler) limit(raw *privateapi.Limit) (int, error) {
	return httpkit.Limits{Default: admapp.OperationLogDefaultLimit, Max: admapp.OperationLogMaxLimit}.ResolveOptional(raw)
}
