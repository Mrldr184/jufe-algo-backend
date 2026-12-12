// Package http is TASK's private-contract adapter: decode -> use case ->
// generated types. No SQL, no business rules (they live in app/domain).
package http

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
	taskapp "jufe-algo/internal/task/app"
)

// PrincipalResolver loads the authenticated caller (cmd/server wires session+IAM).
type PrincipalResolver func(ctx context.Context) (taskapp.Actor, error)

// PrivateHandler implements the TASK operations of the generated strict server.
// cmd/server embeds it next to the other domain handlers so the composite
// satisfies privateapi.StrictServerInterface (embeddable composite, 附录 H §4-3).
type PrivateHandler struct {
	service   *taskapp.Service
	principal PrincipalResolver
	clock     taskapp.Clock
}

// NewPrivateHandler builds the adapter from the use cases and principal seam.
func NewPrivateHandler(service *taskapp.Service, principal PrincipalResolver, clk taskapp.Clock) *PrivateHandler {
	if clk == nil {
		clk = clock.System{}
	}
	return &PrivateHandler{service: service, principal: principal, clock: clk}
}

// GetTasks lists tasks: staff see every task, others only their assignments.
func (h *PrivateHandler) GetTasks(ctx context.Context, request privateapi.GetTasksRequestObject) (privateapi.GetTasksResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().Resolve(intOrZero(request.Params.Limit))
	if err != nil {
		return nil, err
	}
	query, err := h.listQuery(request.Params, limit)
	if err != nil {
		return nil, err
	}
	page, err := h.service.List(ctx, actor, query)
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	cursors := httpkit.PageCursors{
		Current: stringOrEmpty(request.Params.Cursor),
		Next:    h.encodeCursor(page.NextBeforeCreatedAt, page.NextBeforeID),
	}
	links := httpkit.BuildLinks(tasksBaseURL(request.Params), limit, cursors)
	return privateapi.GetTasks200JSONResponse(privateapi.TasksPage{
		Items: tasksOf(page.Rows), Self: links.Self, First: links.First,
		Prev: links.Prev, Next: links.Next, Last: links.Last,
		DataSyncedAt: page.DataSyncedAt,
	}), nil
}

// PostTask creates a task (201 + Location).
func (h *PrivateHandler) PostTask(ctx context.Context, request privateapi.PostTaskRequestObject) (privateapi.PostTaskResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	task, err := h.service.Create(ctx, actor, createInput(*request.Body))
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	location := "/api/tasks/" + task.ID
	return privateapi.PostTask201JSONResponse{
		Body:    taskOf(task),
		Headers: privateapi.PostTask201ResponseHeaders{Location: &location},
	}, nil
}

// GetTask returns one task with its full targets/items projection.
func (h *PrivateHandler) GetTask(ctx context.Context, request privateapi.GetTaskRequestObject) (privateapi.GetTaskResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	detail, err := h.service.Get(ctx, actor, request.Id.String())
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.GetTask200JSONResponse(taskOf(detail.Task)), nil
}

// PatchTask archives the old task and creates the replacement (201 + Location).
func (h *PrivateHandler) PatchTask(ctx context.Context, request privateapi.PatchTaskRequestObject) (privateapi.PatchTaskResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	result, err := h.service.Update(ctx, actor, request.Id.String(), createInput(*request.Body))
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	location := "/api/tasks/" + result.Task.ID
	return privateapi.PatchTask201JSONResponse{
		Body: privateapi.TaskUpdateResponse{
			Task: taskOf(result.Task), ArchivedTaskId: mustUUID(result.ArchivedTaskID),
		},
		Headers: privateapi.PatchTask201ResponseHeaders{Location: &location},
	}, nil
}

// PostTaskArchive archives a task and returns the frozen projection.
func (h *PrivateHandler) PostTaskArchive(ctx context.Context, request privateapi.PostTaskArchiveRequestObject) (privateapi.PostTaskArchiveResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	task, err := h.service.Archive(ctx, actor, request.Id.String())
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.PostTaskArchive200JSONResponse(taskOf(task)), nil
}

// DeleteTask hard-deletes a task and everything that belongs to it (204).
//
// The title is echoed back by the caller as confirm_title; a mismatch is 422 and
// the row is left untouched. A second delete of the same id is 404 (hard delete
// cannot tell "already gone" from "never existed").
func (h *PrivateHandler) DeleteTask(ctx context.Context, request privateapi.DeleteTaskRequestObject) (privateapi.DeleteTaskResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.service.Delete(ctx, actor, request.Id.String(), request.Params.ConfirmTitle); err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.DeleteTask204Response{}, nil
}

// GetTaskStatistics returns completion counts and per-item statistics.
func (h *PrivateHandler) GetTaskStatistics(ctx context.Context, request privateapi.GetTaskStatisticsRequestObject) (privateapi.GetTaskStatisticsResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := h.service.Statistics(ctx, actor, request.Id.String())
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.GetTaskStatistics200JSONResponse(statisticsOf(stats)), nil
}

// GetTaskProgress returns the member progress matrix (teacher manual-check UI).
func (h *PrivateHandler) GetTaskProgress(ctx context.Context, request privateapi.GetTaskProgressRequestObject) (privateapi.GetTaskProgressResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	progress, err := h.service.Progress(ctx, actor, request.Id.String())
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.GetTaskProgress200JSONResponse(progressOf(progress)), nil
}

// PostTaskCheck confirms or revokes one MANUAL item for one member.
func (h *PrivateHandler) PostTaskCheck(ctx context.Context, request privateapi.PostTaskCheckRequestObject) (privateapi.PostTaskCheckResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	result, err := h.service.ManualCheck(ctx, actor, taskapp.ManualCheckInput{
		TaskID: request.Id.String(), ItemID: request.Body.ItemId.String(),
		UserID: request.Body.UserId.String(), Checked: request.Body.Checked,
		Note: stringOrEmpty(request.Body.Note),
	})
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.PostTaskCheck200JSONResponse(checkResultOf(result)), nil
}

// GetTaskTargetSummary returns class/team/user task-completion counts.
func (h *PrivateHandler) GetTaskTargetSummary(ctx context.Context, request privateapi.GetTaskTargetSummaryRequestObject) (privateapi.GetTaskTargetSummaryResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().Resolve(intOrZero(request.Params.Limit))
	if err != nil {
		return nil, err
	}
	cursor, err := h.decodeCursor(request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	pType := string(request.Type)
	page, err := h.service.TargetSummary(ctx, actor, pType, request.Id.String(), taskapp.TargetSummaryQuery{
		Status:          statusFilterString(request.Params.Status),
		BeforeCreatedAt: cursor.BeforeCreatedAt, BeforeID: cursor.BeforeID,
		Limit: limit,
	})
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	cursors := httpkit.PageCursors{
		Current: stringOrEmpty(request.Params.Cursor),
		Next:    h.encodeCursor(page.NextBeforeCreatedAt, page.NextBeforeID),
	}
	links := httpkit.BuildLinks(targetSummaryBaseURL(request.Type, request.Id, request.Params), limit, cursors)
	return privateapi.GetTaskTargetSummary200JSONResponse(privateapi.TaskTargetSummaryPage{
		Items: summaryRowsOf(page.Rows), Self: links.Self, First: links.First,
		Prev: links.Prev, Next: links.Next, Last: links.Last,
	}), nil
}

// GetTaskBadgeCounts returns the sidebar红点 (others' unfinished ACTIVE tasks).
func (h *PrivateHandler) GetTaskBadgeCounts(ctx context.Context, request privateapi.GetTaskBadgeCountsRequestObject) (privateapi.GetTaskBadgeCountsResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	count, err := h.service.BadgeCounts(ctx, actor)
	if err != nil {
		return nil, taskapp.AsProblem(err)
	}
	return privateapi.GetTaskBadgeCounts200JSONResponse(privateapi.TaskBadgeCounts{UnfinishedCount: count}), nil
}

// --- helpers ---------------------------------------------------------------

// actor resolves the authenticated caller (401 when anonymous).
func (h *PrivateHandler) actor(ctx context.Context) (taskapp.Actor, error) {
	if h.principal == nil {
		return taskapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	actor, err := h.principal(ctx)
	if err != nil {
		return taskapp.Actor{}, err
	}
	if actor.ID == "" {
		return taskapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	if actor.RequestID == "" {
		actor.RequestID = problem.TraceID(ctx)
	}
	return actor, nil
}

// listQuery adapts generated params to the app list query.
func (h *PrivateHandler) listQuery(params privateapi.GetTasksParams, limit int) (taskapp.ListQuery, error) {
	cursor, err := h.decodeCursor(params.Cursor)
	if err != nil {
		return taskapp.ListQuery{}, err
	}
	return taskapp.ListQuery{
		Status:     statusFilterString(params.Status),
		TargetType: targetTypeFilterString(params.TargetType), TargetID: uuidString(params.TargetId),
		CreatorID:       uuidString(params.CreatorId),
		BeforeCreatedAt: cursor.BeforeCreatedAt, BeforeID: cursor.BeforeID,
		Limit: limit,
	}, nil
}

// encodeCursor serializes the keyset continuation (empty when there is no next page).
func (h *PrivateHandler) encodeCursor(at *time.Time, id string) string {
	if at == nil || id == "" {
		return ""
	}
	key := at.UTC().Format(time.RFC3339Nano) + "|" + id
	encoded, err := httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
	if err != nil {
		return ""
	}
	return encoded
}

// decodeCursor parses "<RFC3339Nano>|<uuid>" from the opaque cursor.
func (h *PrivateHandler) decodeCursor(raw *string) (listCursor, error) {
	if raw == nil || *raw == "" {
		return listCursor{}, nil
	}
	cursor, err := httpkit.DecodeCursor(*raw, h.clock.Now())
	if err != nil {
		return listCursor{}, err
	}
	stamp, id, ok := strings.Cut(cursor.Key, "|")
	if !ok || id == "" {
		return listCursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	if _, err := uuid.Parse(id); err != nil {
		return listCursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return listCursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return listCursor{BeforeCreatedAt: &createdAt, BeforeID: id}, nil
}

// tasksBaseURL preserves the filter query so page links keep the caller's scope.
func tasksBaseURL(params privateapi.GetTasksParams) *url.URL {
	query := url.Values{}
	if params.Status != nil {
		query.Set("status", string(*params.Status))
	}
	if params.TargetType != nil {
		query.Set("target_type", string(*params.TargetType))
	}
	if params.TargetId != nil {
		query.Set("target_id", params.TargetId.String())
	}
	if params.CreatorId != nil {
		query.Set("creator_id", params.CreatorId.String())
	}
	return &url.URL{Path: "/api/tasks", RawQuery: query.Encode()}
}

// targetSummaryBaseURL preserves the object path and status filter.
func targetSummaryBaseURL(pType privateapi.TaskTargetType, id openapi_types.UUID, params privateapi.GetTaskTargetSummaryParams) *url.URL {
	query := url.Values{}
	if params.Status != nil {
		query.Set("status", string(*params.Status))
	}
	path := "/api/task-targets/" + string(pType) + "/" + id.String() + "/summary"
	return &url.URL{Path: path, RawQuery: query.Encode()}
}
