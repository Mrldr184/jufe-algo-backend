package http

// 插件同步会话 HTTP 适配层（W3d 切片 B；《数据从哪里来》）。
//
// 公开接口：**不读 Cookie、不解析 session** —— 凭证只来自 Header（device token 或
// session token）。本层只做「生成类型 <-> 用例输入输出」，状态机（重放/忙/restart/
// digest/limits）全部在 app/domain；不做 SQL、不做哈希。

import (
	"context"

	openapi_types "github.com/oapi-codegen/runtime/types"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

// PluginSyncUseCase is the narrow sync-session surface this adapter needs.
type PluginSyncUseCase interface {
	Create(ctx context.Context, in app.CreatePluginSyncSessionInput) (app.PluginSyncSessionGrant, error)
	SubmitPage(ctx context.Context, in app.SubmitPluginSyncPageInput) (app.PluginSyncPageResult, error)
	GetStatus(ctx context.Context, sessionID, token string) (app.PluginSyncStatus, error)
}

// PluginSyncHandler implements the three public sync-session operations.
type PluginSyncHandler struct{ sync PluginSyncUseCase }

// NewPluginSyncHandler builds the handler from the sync use case.
func NewPluginSyncHandler(sync PluginSyncUseCase) *PluginSyncHandler {
	return &PluginSyncHandler{sync: sync}
}

// PostPluginSyncSession creates or resumes one session: 201 + Location on a new session,
// 200 on an idempotent replay/resume (《数据从哪里来》).
func (h *PluginSyncHandler) PostPluginSyncSession(ctx context.Context,
	request publicapi.PostPluginSyncSessionRequestObject) (publicapi.PostPluginSyncSessionResponseObject, error) {
	if request.Body == nil {
		return nil, errMissingBody
	}
	grant, err := h.sync.Create(ctx, app.CreatePluginSyncSessionInput{
		Token:       request.Params.XPluginToken,
		Platform:    string(request.Body.Platform),
		RequestID:   request.Body.RequestId,
		PerPage:     request.Body.PerPage,
		RemoteCount: int64(request.Body.RemoteCount),
		Account:     derefString(request.Body.Account),
	})
	if err != nil {
		return nil, mapPluginSyncError(err)
	}
	body := pluginSyncSessionJSON(grant)
	if !grant.Created {
		return publicapi.PostPluginSyncSession200JSONResponse(body), nil
	}
	location := "/api/plugin/sync-sessions/" + grant.Session.ID
	return publicapi.PostPluginSyncSession201JSONResponse{
		Body:    body,
		Headers: publicapi.PostPluginSyncSession201ResponseHeaders{Location: &location},
	}, nil
}

// PostPluginSyncSessionPage ingests one page; duplicate pages are idempotent receipts.
func (h *PluginSyncHandler) PostPluginSyncSessionPage(ctx context.Context,
	request publicapi.PostPluginSyncSessionPageRequestObject) (publicapi.PostPluginSyncSessionPageResponseObject, error) {
	if request.Body == nil {
		return nil, errMissingBody
	}
	result, err := h.sync.SubmitPage(ctx, app.SubmitPluginSyncPageInput{
		SessionID:  request.Id.String(),
		Token:      request.Params.XPluginSessionToken,
		Page:       request.Body.Page,
		Records:    pluginSyncRecords(request.Body.Records),
		Digest:     request.Body.Digest,
		HasNext:    request.Body.HasNext,
		Checkpoint: request.Body.Checkpoint,
	})
	if err != nil {
		return nil, mapPluginSyncError(err)
	}
	return publicapi.PostPluginSyncSessionPage200JSONResponse(pluginSyncPageReceiptJSON(result)), nil
}

// GetPluginSyncSession returns the idempotent status projection (readable after DONE).
func (h *PluginSyncHandler) GetPluginSyncSession(ctx context.Context,
	request publicapi.GetPluginSyncSessionRequestObject) (publicapi.GetPluginSyncSessionResponseObject, error) {
	status, err := h.sync.GetStatus(ctx, request.Id.String(), request.Params.XPluginSessionToken)
	if err != nil {
		return nil, mapPluginSyncError(err)
	}
	return publicapi.GetPluginSyncSession200JSONResponse(pluginSyncStatusJSON(status)), nil
}

// pluginSyncSessionJSON maps one grant onto PluginSyncSession.
func pluginSyncSessionJSON(grant app.PluginSyncSessionGrant) publicapi.PluginSyncSession {
	session := grant.Session
	token := grant.Token
	limits := grant.Limits
	return publicapi.PluginSyncSession{
		SessionId:        openapi_types.UUID(mustUUID(session.ID)),
		Status:           publicapi.PluginSyncSessionStatus(session.Status),
		SessionToken:     &token,
		ExpectedPage:     session.ExpectedPage,
		PageDelaySeconds: grant.PageDelaySeconds,
		ExpiresAt:        session.ExpiresAt,
		Limits: publicapi.PluginSyncLimits{
			MaxPages: limits.MaxPages, MaxRecords: limits.MaxRecords, PerPage: limits.PerPage,
		},
	}
}

// pluginSyncPageReceiptJSON maps one page result onto PluginSyncPageReceipt.
func pluginSyncPageReceiptJSON(result app.PluginSyncPageResult) publicapi.PluginSyncPageReceipt {
	next := result.NextExpectedPage
	return publicapi.PluginSyncPageReceipt{
		Page: result.Page, Accepted: result.Accepted, Duplicated: result.Duplicated,
		Completed: result.Completed, NextExpectedPage: &next, Checkpoint: result.Checkpoint,
	}
}

// pluginSyncStatusJSON maps the status projection onto PluginSyncSessionState.
func pluginSyncStatusJSON(status app.PluginSyncStatus) publicapi.PluginSyncSessionState {
	return publicapi.PluginSyncSessionState{
		SessionId:       openapi_types.UUID(mustUUID(status.SessionID)),
		Platform:        publicapi.PluginPlatform(status.Platform),
		Status:          publicapi.PluginSyncSessionStatus(status.Status),
		PagesReceived:   int(status.PagesReceived),
		RecordsReceived: int(status.RecordsReceived),
		ExpectedPage:    status.ExpectedPage,
		Completed:       status.Completed,
		Checkpoint:      status.Checkpoint,
		ExpiresAt:       status.ExpiresAt,
		LastError:       status.LastError,
	}
}

// pluginSyncRecords maps the contract records onto the use-case payload.
func pluginSyncRecords(records []publicapi.PluginSyncRecord) []app.PluginSyncRecord {
	out := make([]app.PluginSyncRecord, 0, len(records))
	for _, record := range records {
		out = append(out, app.PluginSyncRecord{
			ExternalSubmitID: record.ExternalSubmitId,
			ProblemKey:       record.ProblemKey,
			ProblemName:      derefString(record.ProblemName),
			Verdict:          string(record.Verdict),
			Language:         derefString(record.Language),
			ContestID:        derefString(record.ContestId),
			SubmittedAt:      record.SubmittedAt,
			Solved:           derefBool(record.Solved),
		})
	}
	return out
}

// 域内业务码（app 层通过 problem.New 产生）只用于日志与包内测试；对外
// Problem.code 的词表是契约的封闭枚举（ErrorCode），公开接口在此收敛到稳定码，
// 不把未声明的业务码暴露给生成客户端。detail 原样保留，用户仍能看懂原因。
const (
	pluginSyncCodeBusy            = "SYNC_SESSION_BUSY"
	pluginSyncCodeRestartExceeded = "SYNC_RESTART_EXCEEDED"
	pluginSyncCodeStateConflict   = "SYNC_STATE_CONFLICT"
	pluginSyncCodeLimitExceeded   = "SYNC_LIMIT_EXCEEDED"
	pluginSyncCodePageOrder       = "SYNC_PAGE_ORDER"
	pluginSyncCodePageInvalid     = "SYNC_PAGE_INVALID"
	pluginSyncCodeDigestMismatch  = "SYNC_DIGEST_MISMATCH"
)

// mapPluginSyncError converges the seven plugin-sync domain codes onto the contract
// vocabulary:
//   - busy / restart exceeded / state conflict -> 409 FAILED_PRECONDITION
//   - limit exceeded / page order / page invalid / digest mismatch -> 422 UNPROCESSABLE
//
// Any other *problem.Error (401/404/400/…) and every non-problem error pass through
// untouched, so the shared encoder keeps its 500 INTERNAL mapping for unknown failures.
func mapPluginSyncError(err error) error {
	boundary := problem.AsError(err)
	if boundary == nil {
		return err
	}
	switch boundary.Code {
	case pluginSyncCodeBusy, pluginSyncCodeRestartExceeded, pluginSyncCodeStateConflict:
		return problem.ErrConflict(problem.FailedPrecondition, boundary.Detail)
	case pluginSyncCodeLimitExceeded, pluginSyncCodePageOrder,
		pluginSyncCodePageInvalid, pluginSyncCodeDigestMismatch:
		return problem.ErrUnprocessable(boundary.Detail)
	default:
		return err
	}
}

// derefBool normalizes an optional boolean flag.
func derefBool(value *bool) bool {
	return value != nil && *value
}
