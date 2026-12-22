package http

// Contract projections and opaque keyset cursor helpers for the OPS surface.

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// toAPIOperationLog maps one stored audit row (detail is already masked when
// written; the contract returns it verbatim, no second transformation).
func toAPIOperationLog(row admapp.OperationLog) privateapi.OperationLog {
	return privateapi.OperationLog{
		Id: row.ID, ActorId: row.ActorID, ActorName: row.ActorName, ActorRole: row.ActorRole,
		Action: row.Action, TargetType: row.TargetType, TargetId: row.TargetID, TargetName: row.TargetName,
		Detail: decodeDetail(row.Detail), RequestId: row.RequestID, CreatedAt: row.CreatedAt,
	}
}

// toAPIOperationLogs maps one page of audit rows (never nil for JSON []).
func toAPIOperationLogs(rows []admapp.OperationLog) []privateapi.OperationLog {
	items := make([]privateapi.OperationLog, 0, len(rows))
	for _, row := range rows {
		items = append(items, toAPIOperationLog(row))
	}
	return items
}

// toAPISystemConfig maps one config row including its value (single-key read).
func toAPISystemConfig(config admapp.SystemConfig) privateapi.SystemConfig {
	return privateapi.SystemConfig{
		Key: config.Key, Value: decodeDetail(config.Value),
		UpdatedBy: config.UpdatedBy, UpdatedByName: config.UpdatedByName,
		UpdatedByUsername: config.UpdatedByUsername, UpdatedAt: config.UpdatedAt,
	}
}

// toAPISystemConfigWriteResult maps the PATCH result (no updated_by in contract).
func toAPISystemConfigWriteResult(config admapp.SystemConfig) privateapi.SystemConfigWriteResult {
	return privateapi.SystemConfigWriteResult{
		Key: config.Key, Value: decodeDetail(config.Value), UpdatedAt: config.UpdatedAt,
	}
}

// toAPIAdminSystemHealth maps one health snapshot onto the contract schema. The five
// base fields are intentionally identical to /healthz; sources is the admin-only
// additive section (private.yaml#/AdminSystemHealthSource, 《数据从哪里来》).
func toAPIAdminSystemHealth(snapshot admapp.HealthSnapshot) privateapi.AdminSystemHealth {
	status := privateapi.AdminSystemHealthStatusOk
	if snapshot.Status != "ok" {
		status = privateapi.AdminSystemHealthStatusDegraded
	}
	db := privateapi.AdminSystemHealthDbOk
	if snapshot.DB != "ok" {
		db = privateapi.AdminSystemHealthDbDown
	}
	out := privateapi.AdminSystemHealth{
		Status: status, Db: db, Version: snapshot.Version,
	}
	out.Migration.Version = snapshot.MigrationVersion
	out.Migration.Ok = snapshot.MigrationOK
	out.River.Queued = snapshot.RiverQueued
	out.Sources = toAPIAdminSystemHealthSources(snapshot.Sources)
	return out
}

// toAPIAdminSystemHealthSources maps the per-platform freshness rows. An empty section
// stays nil so an unwired snapshot omits it instead of claiming "no sources exist".
func toAPIAdminSystemHealthSources(sources []admapp.SourceHealth) *[]privateapi.AdminSystemHealthSource {
	if len(sources) == 0 {
		return nil
	}
	items := make([]privateapi.AdminSystemHealthSource, 0, len(sources))
	for _, source := range sources {
		items = append(items, privateapi.AdminSystemHealthSource{
			Platform:         source.Platform,
			Status:           privateapi.AdminSystemHealthSourceStatus(source.Status),
			LastUpstreamAt:   source.LastUpstreamAt,
			CheckedAt:        source.CheckedAt,
			ConsecutiveEmpty: source.ConsecutiveEmpty,
			LastError:        source.LastError,
		})
	}
	return &items
}

// toAPISystemConfigKeys maps key summaries; the list type has no value field.
func toAPISystemConfigKeys(keys []admapp.SystemConfigSummary) privateapi.SystemConfigKeysResponse {
	items := make(privateapi.SystemConfigKeysResponse, 0, len(keys))
	for _, key := range keys {
		items = append(items, privateapi.SystemConfigKey{
			Key: key.Key, UpdatedBy: key.UpdatedBy, UpdatedByName: key.UpdatedByName,
			UpdatedByUsername: key.UpdatedByUsername, UpdatedAt: key.UpdatedAt,
		})
	}
	return items
}

// decodeDetail parses the stored JSON object; malformed/empty details render as {}.
func decodeDetail(raw json.RawMessage) map[string]any {
	detail := map[string]any{}
	if len(raw) == 0 {
		return detail
	}
	if err := json.Unmarshal(raw, &detail); err != nil || detail == nil {
		return map[string]any{}
	}
	return detail
}

// operationLogFilter maps the generated query params to the use-case query.
// actor keyword validation/normalization is shared with sync jobs via IAM.
func operationLogFilter(params privateapi.GetOperationLogsParams, limit int) (admapp.OperationLogQuery, error) {
	query := admapp.OperationLogQuery{Limit: limit, From: params.From, To: params.To}
	if params.ActorId != nil {
		query.ActorID = params.ActorId
	}
	if params.Actor != nil {
		keyword, err := iamapp.NormalizeUserQuery(*params.Actor)
		if err != nil {
			return admapp.OperationLogQuery{}, err
		}
		query.ActorKeyword = keyword
	}
	if params.Action != nil {
		query.Action = *params.Action
	}
	if params.TargetType != nil {
		query.TargetType = *params.TargetType
	}
	if params.TargetId != nil {
		query.TargetID = *params.TargetId
	}
	return query, nil
}

// operationLogValues preserves the filters in the page links (never limit/cursor,
// which httpkit.BuildLinks owns).
func operationLogValues(params privateapi.GetOperationLogsParams, query admapp.OperationLogQuery) url.Values {
	values := url.Values{}
	if params.ActorId != nil {
		values.Set("actor_id", params.ActorId.String())
	}
	if query.ActorKeyword != "" {
		values.Set("actor", query.ActorKeyword)
	}
	if params.Action != nil && *params.Action != "" {
		values.Set("action", *params.Action)
	}
	if params.TargetType != nil && *params.TargetType != "" {
		values.Set("target_type", *params.TargetType)
	}
	if params.TargetId != nil && *params.TargetId != "" {
		values.Set("target_id", *params.TargetId)
	}
	if params.From != nil {
		values.Set("from", params.From.UTC().Format(time.RFC3339Nano))
	}
	if params.To != nil {
		values.Set("to", params.To.UTC().Format(time.RFC3339Nano))
	}
	return values
}

// links renders the six page members for a base path plus preserved filters.
func (h *PrivateHandler) links(path string, query url.Values, limit int, current, next string) httpkit.Links {
	base := &url.URL{Path: path, RawQuery: query.Encode()}
	return httpkit.BuildLinks(base, limit, httpkit.PageCursors{Current: current, Next: next})
}

// encodeLogCursor encodes the exclusive (created_at DESC, id DESC) cursor.
func (h *PrivateHandler) encodeLogCursor(cursor *admapp.OperationLogCursor) (string, error) {
	if cursor == nil {
		return "", nil
	}
	key := cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeLogCursor rejects malformed/expired cursors with 400 INVALID_ARGUMENT.
func (h *PrivateHandler) decodeLogCursor(raw string) (time.Time, uuid.UUID, error) {
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	stamp, rawID, ok := strings.Cut(cursor.Key, "|")
	if !ok {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(rawID)
	if err != nil {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return createdAt, id, nil
}

// currentCursor dereferences an optional opaque cursor.
func currentCursor(raw *string) string {
	if raw == nil {
		return ""
	}
	return *raw
}
