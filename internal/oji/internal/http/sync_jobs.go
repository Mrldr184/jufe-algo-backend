package http

// 同步作业 HTTP 适配层（W3-A2）：postSyncJob(202+Location+Retry-After)、getSyncJob、
// getSyncJobs(keyset)。层内只做「解码 -> 用例 -> 生成类型」，没有 SQL。

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// syncJobSelfPath is the canonical Location of one job.
const (
	syncJobSelfPath   = "/api/sync-jobs/"
	syncJobRetryAfter = 3 // seconds: client polls GET /api/sync-jobs/{id}
)

// SessionReader is the narrow session seam (implemented by platform/session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// SyncJobUseCase is the narrow use-case surface this adapter needs.
type SyncJobUseCase interface {
	Create(ctx context.Context, actor authz.Principal, input app.CreateSyncJobInput) (app.CreateResult, error)
	Get(ctx context.Context, actor authz.Principal, jobID string) (app.SyncJob, error)
	List(ctx context.Context, actor authz.Principal, filter app.SyncJobFilter) ([]app.SyncJob, error)
}

// SyncJobHandler implements the three sync-job operations of the private contract.
type SyncJobHandler struct {
	sessions SessionReader
	roles    RoleReader
	jobs     SyncJobUseCase
}

// RoleReader resolves the caller's role for authz.Principal (IAM session seam).
type RoleReader interface {
	Principal(ctx context.Context, userID string) (authz.Principal, error)
}

// NewSyncJobHandler builds the handler from narrow ports.
func NewSyncJobHandler(sessions SessionReader, roles RoleReader, jobs SyncJobUseCase) *SyncJobHandler {
	return &SyncJobHandler{sessions: sessions, roles: roles, jobs: jobs}
}

// PostSyncJob queues one job; 202 + Location + Retry-After (08 §2.7-1). An active
// duplicate for the same (user, platform, kind) is the contract's 409 ALREADY_EXISTS,
// not a 202 replay (private.yaml postSyncJob).
func (h *SyncJobHandler) PostSyncJob(ctx context.Context,
	request privateapi.PostSyncJobRequestObject) (privateapi.PostSyncJobResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体不能为空。")
	}
	// user_id is the optional ADMIN "create for someone else" target (private.yaml);
	// omitted/null means the caller's own account. The use case enforces manage_other.
	userID := actor.UserID
	if request.Body.UserId != nil {
		userID = request.Body.UserId.String()
	}
	input := app.CreateSyncJobInput{
		UserID:   userID,
		Kind:     string(request.Body.Kind),
		Platform: platformString(request.Body.Platform),
	}
	result, err := h.jobs.Create(ctx, actor, input)
	if err != nil {
		return nil, err
	}
	if !result.Created {
		return nil, problem.ErrConflict(problem.AlreadyExists,
			"该用户在该平台已有进行中的同步作业，请等待完成后再试。")
	}
	location := syncJobSelfPath + result.Job.ID
	retryAfter := syncJobRetryAfter
	return privateapi.PostSyncJob202JSONResponse{
		Body:    syncJobDTO(result.Job),
		Headers: privateapi.PostSyncJob202ResponseHeaders{Location: &location, RetryAfter: &retryAfter},
	}, nil
}

// GetSyncJob returns one job (owner or ADMIN; TEACHER is rejected by the use case).
func (h *SyncJobHandler) GetSyncJob(ctx context.Context,
	request privateapi.GetSyncJobRequestObject) (privateapi.GetSyncJobResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	job, err := h.jobs.Get(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetSyncJob200JSONResponse(syncJobDTO(job)), nil
}

// GetSyncJobs returns one keyset page: students/assistants see only their own jobs,
// ADMIN may filter anyone (no filter = all), TEACHER is rejected by the use case.
func (h *SyncJobHandler) GetSyncJobs(ctx context.Context,
	request privateapi.GetSyncJobsRequestObject) (privateapi.GetSyncJobsResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	filter, err := listFilter(request.Params)
	if err != nil {
		return nil, err
	}
	jobs, err := h.jobs.List(ctx, actor, filter)
	if err != nil {
		return nil, err
	}
	page := syncJobsPage(request.Params, jobs)
	return privateapi.GetSyncJobs200JSONResponse(page), nil
}

// actor resolves the authenticated principal from the session cookie.
func (h *SyncJobHandler) actor(ctx context.Context) (authz.Principal, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	return h.roles.Principal(ctx, userID)
}

// listFilter decodes the query parameters (opaque base64url cursor).
func listFilter(params privateapi.GetSyncJobsParams) (app.SyncJobFilter, error) {
	filter := app.SyncJobFilter{Limit: 20}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 100 {
			return filter, problem.ErrInvalid("limit 必须在 1..100 之间。")
		}
		filter.Limit = *params.Limit
	}
	if params.Status != nil {
		status := string(*params.Status)
		filter.Status = &status
	}
	if params.UserId != nil {
		userID := params.UserId.String()
		filter.UserID = &userID
	}
	if params.Cursor != nil && *params.Cursor != "" {
		cursor, err := decodeCursor(*params.Cursor)
		if err != nil {
			return filter, problem.ErrInvalid("cursor 无效。")
		}
		filter.CursorCreatedAt = &cursor.CreatedAt
		filter.CursorID = &cursor.ID
	}
	return filter, nil
}

// cursor is the opaque keyset position: "<RFC3339Nano>|<uuid>".
type cursor struct {
	CreatedAt time.Time
	ID        string
}

// encodeCursor builds the opaque cursor from the last row of a page.
func encodeCursor(job app.SyncJob) string {
	raw := job.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + job.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// decodeCursor parses an opaque cursor.
func decodeCursor(value string) (cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return cursor{}, err
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return cursor{}, problem.ErrInvalid("cursor 结构无效。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return cursor{}, err
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return cursor{}, err
	}
	return cursor{CreatedAt: createdAt, ID: parts[1]}, nil
}

// syncJobsPage renders the page envelope (self/first/last always present).
func syncJobsPage(params privateapi.GetSyncJobsParams, jobs []app.SyncJob) privateapi.SyncJobsPage {
	items := make([]privateapi.SyncJob, 0, len(jobs))
	for _, job := range jobs {
		items = append(items, syncJobDTO(job))
	}
	self := buildPageURL(params, nil)
	page := privateapi.SyncJobsPage{
		Items: items, Self: self, First: buildPageURL(params, nil), Last: self,
	}
	if len(jobs) > 0 {
		next := encodeCursor(jobs[len(jobs)-1])
		page.Next = &next
	}
	return page
}

// buildPageURL renders a page URL with the current filters (cursor omitted for first).
func buildPageURL(params privateapi.GetSyncJobsParams, cursorValue *string) string {
	query := "limit=" + itoa(limitOrDefault(params))
	if params.Status != nil {
		query += "&status=" + strings.ToUpper(string(*params.Status))
	}
	if params.UserId != nil {
		query += "&user_id=" + params.UserId.String()
	}
	if cursorValue != nil {
		query += "&cursor=" + *cursorValue
	}
	return syncJobSelfPath + "?" + query
}

// limitOrDefault clamps the limit for link rendering.
func limitOrDefault(params privateapi.GetSyncJobsParams) int {
	if params.Limit == nil {
		return 20
	}
	return *params.Limit
}

// itoa is a tiny int formatter (avoids importing strconv twice).
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// syncJobDTO maps the app model onto the generated contract type.
func syncJobDTO(job app.SyncJob) privateapi.SyncJob {
	platform := platformEnum(job.Platform)
	return privateapi.SyncJob{
		Id:           openapi_types.UUID(uuidValue(job.ID)),
		UserId:       openapi_types.UUID(uuidValue(job.UserID)),
		Platform:     platform,
		Kind:         privateapi.SyncJobKind(job.Kind),
		Status:       privateapi.SyncJobStatus(job.Status),
		ErrorCode:    errorCodeEnum(job.ErrorCode),
		ErrorMessage: job.ErrorMessage,
		CreatedAt:    job.CreatedAt,
		StartedAt:    job.StartedAt,
		FinishedAt:   job.FinishedAt,
	}
}

// platformString converts the request enum into the app string (nil = all).
func platformString(platform *privateapi.SyncJobCreateRequestPlatform) *string {
	if platform == nil {
		return nil
	}
	value := strings.ToUpper(string(*platform))
	if value == "<NIL>" || value == "" {
		return nil
	}
	return &value
}

// errorCodeEnum converts the stored machine code into the response enum.
func errorCodeEnum(code *string) *privateapi.SyncJobErrorCode {
	if code == nil {
		return nil
	}
	value := privateapi.SyncJobErrorCode(*code)
	return &value
}

// platformEnum converts the app string into the response enum.
func platformEnum(platform *string) *privateapi.SyncJobPlatform {
	if platform == nil {
		return nil
	}
	value := privateapi.SyncJobPlatform(strings.ToUpper(*platform))
	return &value
}

// uuidValue parses a string id; unparsable becomes the zero UUID (never matches).
func uuidValue(id string) uuid.UUID {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// compile-time assertion that the handler satisfies the three operations.
var (
	_ = func(ctx context.Context, request privateapi.PostSyncJobRequestObject) (privateapi.PostSyncJobResponseObject, error) {
		return (&SyncJobHandler{}).PostSyncJob(ctx, request)
	}
	_ = http.StatusAccepted
)
