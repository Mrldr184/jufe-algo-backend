package http

// POST /api/export-jobs: body validation -> Idempotency-Key -> Begin ->
// business checks/creation -> Complete -> 202 + Location + Retry-After.
//
// Idempotency lives here (《接口怎么走》: only export creation + plugin claim; only
// state + result_id, never a cached response body). The job table stores no key.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/app"
	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// PostExportJob creates one asynchronous export job.
func (h *PrivateHandler) PostExportJob(ctx context.Context, request requestPostExportJob) (responsePostExportJob, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	userID, err := actor.UserUUID()
	if err != nil {
		return nil, err
	}
	in, err := parseCreateInput(request.Body)
	if err != nil {
		return nil, err
	}
	key := request.Params.IdempotencyKey
	if err := validateIdempotencyKey(key); err != nil {
		return nil, err
	}
	scope := httpapi.IdempotencyScope{
		UserID: userID, Method: http.MethodPost, Path: exportJobsPath,
		Key: key, Fingerprint: fingerprintOf(in),
	}
	outcome, err := h.idempotency.Begin(ctx, scope)
	if err != nil {
		return nil, err
	}
	if outcome.Replay && outcome.ResultID != nil {
		// The idempotency layer owns the verdict: Replay records the C1 audit with
		// idempotentReplay=true and returns the existing job (W5-R10g).
		view, err := h.service.Replay(ctx, actor, *outcome.ResultID)
		if err != nil {
			return nil, err
		}
		return acceptedResponse(view)
	}
	view, createErr := h.service.Create(ctx, actor, in)
	if createErr != nil {
		h.recordFailure(ctx, scope, outcome, createErr)
		return rateLimitedResponse(createErr)
	}
	// Record success even when this was a retry after a recorded business failure
	// (result_id nil): the same key must replay the now-existing job.
	completeCtx := context.WithoutCancel(ctx)
	if err := h.idempotency.Complete(completeCtx, scope, http.StatusAccepted, &view.ID); err != nil {
		return nil, err
	}
	return acceptedResponse(view)
}

// parseCreateInput validates syntax (400) and normalizes options (400/422).
func parseCreateInput(body *privateapi.ExportJobCreateRequest) (domain.CreateInput, error) {
	if err := httpkit.RequireBodyDetail(body, "请求体不能为空。"); err != nil {
		return domain.CreateInput{}, err
	}
	target := domain.TargetType(body.TargetType)
	format := domain.Format(body.Format)
	if !target.Valid() {
		return domain.CreateInput{}, problem.ErrInvalid("target_type 只允许 USER、CLASS、TEAM 或 TASK。")
	}
	if !format.Valid() {
		return domain.CreateInput{}, problem.ErrInvalid("format 只允许 CSV 或 TXT。")
	}
	var targetID *uuid.UUID
	if body.TargetId != nil {
		id := uuid.UUID(*body.TargetId)
		targetID = &id
	}
	onlyAC, from, to, platforms := optionValues(body.Options)
	options, err := domain.NormalizeOptions(onlyAC, from, to, platforms)
	if err != nil {
		return domain.CreateInput{}, err
	}
	in := domain.CreateInput{TargetType: target, TargetID: targetID, Format: format, Options: options}
	if err := domain.ValidateCreate(in); err != nil {
		return domain.CreateInput{}, err
	}
	return in, nil
}

// optionValues unpacks the optional filter object (nil = no filter).
func optionValues(options *privateapi.ExportJobOptions) (bool, *time.Time, *time.Time, []string) {
	if options == nil {
		return false, nil, nil, nil
	}
	onlyAC := false
	if options.OnlyAc != nil {
		onlyAC = *options.OnlyAc
	}
	var platforms []string
	if options.Platforms != nil {
		raw := *options.Platforms
		platforms = make([]string, 0, len(raw))
		for _, platform := range raw {
			platforms = append(platforms, string(platform))
		}
	}
	return onlyAC, options.FromAt, options.ToAt, platforms
}

// fingerprintPayload is the canonical semantic request shape used by the
// idempotency fingerprint (whitespace/key order independent, platforms sorted).
type fingerprintPayload struct {
	TargetType string   `json:"target_type"`
	TargetID   string   `json:"target_id"`
	Format     string   `json:"format"`
	OnlyAC     bool     `json:"only_ac"`
	From       string   `json:"from_at"`
	To         string   `json:"to_at"`
	Platforms  []string `json:"platforms"`
}

// fingerprintOf hashes the normalized request semantics; a USER target always
// normalizes to self (target_id empty), matching the contract's request meaning.
func fingerprintOf(in domain.CreateInput) string {
	payload := fingerprintPayload{
		TargetType: string(in.TargetType), Format: string(in.Format),
		OnlyAC: in.Options.OnlyAC, Platforms: in.Options.Platforms,
	}
	if in.TargetType != domain.TargetUser && in.TargetID != nil {
		payload.TargetID = in.TargetID.String()
	}
	if in.Options.From != nil {
		payload.From = in.Options.From.UTC().Format(time.RFC3339Nano)
	}
	if in.Options.To != nil {
		payload.To = in.Options.To.UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// validateIdempotencyKey enforces 8..128 [A-Za-z0-9._:-] characters.
func validateIdempotencyKey(key string) error {
	if len(key) < 8 || len(key) > 128 {
		return problem.ErrInvalid("Idempotency-Key 必须是 8..128 个 A-Z a-z 0-9 . _ : - 字符。")
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == ':', c == '-':
		default:
			return problem.ErrInvalid("Idempotency-Key 必须是 8..128 个 A-Z a-z 0-9 . _ : - 字符。")
		}
	}
	return nil
}

// recordFailure frees a claimed key so the same key may retry a business failure
// (contract: 400/403/409/422/429 do not bind the idempotency result).
func (h *PrivateHandler) recordFailure(ctx context.Context, scope httpapi.IdempotencyScope,
	outcome httpapi.IdempotencyOutcome, cause error) {
	if outcome.Replay {
		return // a retry after a recorded failure: keep the recorded nil result
	}
	status := problem.FromError(cause).Status
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	if err := h.idempotency.Complete(context.WithoutCancel(ctx), scope, status, nil); err != nil {
		h.logger.WarnContext(ctx, "export: record idempotency failure failed", "error", err)
	}
}

// acceptedResponse renders the 202 + Location + Retry-After contract shape.
func acceptedResponse(view app.View) (responsePostExportJob, error) {
	location := exportJobPath + view.ID.String()
	retryAfter := domain.RetryAfterSeconds
	return privateapi.PostExportJob202JSONResponse{
		Body:    toExportJob(view),
		Headers: privateapi.PostExportJob202ResponseHeaders{Location: &location, RetryAfter: &retryAfter},
	}, nil
}

// rateLimitedResponse restores Retry-After on the 429 (the error encoder writes
// problem+json without it). Every other error keeps the generic boundary path.
func rateLimitedResponse(err error) (responsePostExportJob, error) {
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Code != problem.RateLimited {
		return nil, err
	}
	payload := problem.FromError(err)
	instance := exportJobsPath
	metadata := payload.Metadata
	detail := payload.Detail
	body := privateapi.Problem{
		Type: "about:blank", Title: http.StatusText(http.StatusTooManyRequests),
		Status: http.StatusTooManyRequests, Code: privateapi.ErrorCode(payload.Code),
		Detail: &detail, Instance: &instance, Metadata: &metadata, TraceId: payload.TraceID,
	}
	retryAfter := retryAfterSeconds(metadata)
	return privateapi.PostExportJob429ApplicationProblemPlusJSONResponse{
		RateLimitedApplicationProblemPlusJSONResponse: privateapi.RateLimitedApplicationProblemPlusJSONResponse{
			Body:    body,
			Headers: privateapi.RateLimitedResponseHeaders{RetryAfter: &retryAfter},
		},
	}, nil
}

// retryAfterSeconds reads the domain's retry hint from problem metadata.
func retryAfterSeconds(metadata map[string]any) int {
	if metadata == nil {
		return 1
	}
	switch value := metadata["retry_after_seconds"].(type) {
	case int:
		if value > 0 {
			return value
		}
	case int64:
		if value > 0 {
			return int(value)
		}
	case float64:
		if value > 0 {
			return int(value)
		}
	}
	return 1
}
