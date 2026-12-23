package http

// 同步作业 HTTP 适配层（W3-A2）：postSyncJob(202+Location+Retry-After)、getSyncJob、
// getSyncJobs(keyset)。层内只做「解码 -> 用例 -> 生成类型」，没有 SQL。

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// syncJobSelfPath is the canonical Location of one job.
const (
	syncJobsPath      = "/api/sync-jobs"
	syncJobSelfPath   = syncJobsPath + "/"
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
	List(ctx context.Context, actor authz.Principal, filter app.SyncJobFilter) (app.SyncJobPage, error)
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

// PostSyncJob queues one job; 202 + Location + Retry-After (《数据从哪里来》). An active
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
	page, err := h.jobs.List(ctx, actor, filter)
	if err != nil {
		return nil, err
	}
	return privateapi.GetSyncJobs200JSONResponse(syncJobsPage(request.Params, filter, page)), nil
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
	if params.User != nil {
		keyword, err := domain.NormalizeSyncJobUserQuery(*params.User)
		if err != nil {
			return filter, err
		}
		if keyword != "" {
			filter.UserKeyword = &keyword
		}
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
	if len(value) > 512 {
		return cursor{}, problem.ErrInvalid("cursor 结构无效。")
	}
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

// syncJobsPage renders the page envelope. next is a full request URL that keeps
// the effective filters and carries the cursor; it is null on the last page
// (HasMore is decided by the use case's limit+1 query, never guessed from len).
// prev stays null and last is the empty string: a forward-only keyset cannot name them.
func syncJobsPage(params privateapi.GetSyncJobsParams, filter app.SyncJobFilter,
	page app.SyncJobPage) privateapi.SyncJobsPage {
	items := make([]privateapi.SyncJob, 0, len(page.Items))
	for _, job := range page.Items {
		items = append(items, syncJobDTO(job))
	}
	current := ""
	if params.Cursor != nil {
		current = *params.Cursor
	}
	self := buildPageURL(filter, current)
	out := privateapi.SyncJobsPage{
		Items: items, Self: self, First: buildPageURL(filter, ""),
	}
	if page.HasMore && len(page.Items) > 0 {
		next := buildPageURL(filter, encodeCursor(page.Items[len(page.Items)-1]))
		out.Next = &next
	}
	return out
}

// buildPageURL renders a requestable relative page URL via the shared pagination
// helper: url.Values.Encode sorts keys and percent-encodes the keyword/cursor.
func buildPageURL(filter app.SyncJobFilter, cursorValue string) string {
	values := url.Values{}
	if filter.Status != nil {
		values.Set("status", *filter.Status)
	}
	if filter.UserID != nil {
		values.Set("user_id", *filter.UserID)
	}
	if filter.UserKeyword != nil {
		values.Set("user", *filter.UserKeyword)
	}
	base := &url.URL{Path: syncJobsPath, RawQuery: values.Encode()}
	return httpkit.LinkFor(base, filter.Limit, cursorValue)
}

// syncJobDTO maps the app model onto the generated contract type.
func syncJobDTO(job app.SyncJob) privateapi.SyncJob {
	platform := platformEnum(job.Platform)
	return privateapi.SyncJob{
		Id:           openapi_types.UUID(uuidValue(job.ID)),
		UserId:       openapi_types.UUID(uuidValue(job.UserID)),
		Username:     job.Username,
		Name:         job.Name,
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
