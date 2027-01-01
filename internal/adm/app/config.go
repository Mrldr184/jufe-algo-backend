package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"

	"github.com/google/uuid"

	"jufe-algo/internal/adm/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// System-config use cases (《部署与运维》 #1, private.yaml#getSystemConfigs /#patchSystemConfig).
//
// The write is an upsert (《数据长什么样》: system_configs is keyed by key): an unknown
// key is stored as a generic JSON object, while the teacher invite key is
// shape-validated because IAM registration depends on it. Every successful
// write emits exactly one admin.system_config.update audit row whose detail
// carries the key and field names only — never the value (contract text).

// SystemConfigAuditAction is the stable dotted verb for one config write.
const SystemConfigAuditAction = "admin.system_config.update"

// systemConfigTargetType is the contract target_type for config rows.
const systemConfigTargetType = "system_config"

// SystemConfigService owns the admin configuration surface.
type SystemConfigService struct {
	repo   SystemConfigRepo
	users  UserReader
	audit  audit.Writer
	logger *slog.Logger
}

// NewSystemConfigService wires the use case.
// users resolves updated_by ids to display names; nil degrades to null names.
func NewSystemConfigService(repo SystemConfigRepo, users UserReader, writer audit.Writer,
	logger *slog.Logger) *SystemConfigService {
	if repo == nil {
		panic("adm: SystemConfigRepo is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &SystemConfigService{repo: repo, users: users, audit: writer, logger: logger}
}

// List returns the key summaries (never the values) in key order.
func (s *SystemConfigService) List(ctx context.Context) ([]SystemConfigSummary, error) {
	keys, err := s.repo.ListSystemConfigKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list system config keys: %w", err)
	}
	if keys == nil {
		keys = []SystemConfigSummary{}
	}
	if err := s.enrichSummaries(ctx, keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// Get returns one config by key; an unknown key is a 404.
func (s *SystemConfigService) Get(ctx context.Context, key string) (SystemConfig, error) {
	if err := domain.ValidateConfigKey(key); err != nil {
		return SystemConfig{}, AsProblem(err)
	}
	config, found, err := s.repo.GetSystemConfig(ctx, key)
	if err != nil {
		return SystemConfig{}, fmt.Errorf("get system config %q: %w", key, err)
	}
	if !found {
		return SystemConfig{}, problem.ErrNotFound("系统配置不存在。")
	}
	return s.enrichConfig(ctx, config)
}

// Update stores the whole value (upsert) and writes exactly one audit row.
func (s *SystemConfigService) Update(ctx context.Context, actor authz.Principal, key string, value map[string]any) (SystemConfig, error) {
	if err := domain.ValidateConfigKey(key); err != nil {
		return SystemConfig{}, AsProblem(err)
	}
	encoded, err := encodeConfigValue(value)
	if err != nil {
		return SystemConfig{}, err
	}
	if err := domain.ValidateConfigValue(configValueClass(key), value, len(encoded)); err != nil {
		return SystemConfig{}, AsProblem(err)
	}
	updatedBy, err := operatorID(actor)
	if err != nil {
		return SystemConfig{}, err
	}
	config, err := s.repo.UpsertSystemConfig(ctx, SystemConfigUpsert{
		Key: key, Value: encoded, UpdatedBy: updatedBy,
	})
	if err != nil {
		return SystemConfig{}, fmt.Errorf("upsert system config %q: %w", key, err)
	}
	s.recordUpdate(ctx, actor, key, value)
	// Enrichment is best effort after the write: an IAM hiccup must not turn a
	// committed config update into a failed response.
	if enriched, enrichErr := s.enrichConfig(ctx, config); enrichErr != nil {
		s.logger.WarnContext(ctx, "adm: resolve system config updater failed",
			"key", key, "err", enrichErr)
		return config, nil
	} else {
		return enriched, nil
	}
}

// enrichSummaries fills updated_by_name/username for the whole list with one
// batched IAM read (never one lookup per config row).
func (s *SystemConfigService) enrichSummaries(ctx context.Context, keys []SystemConfigSummary) error {
	ids := make([]string, 0, len(keys))
	seen := map[string]struct{}{}
	for _, key := range keys {
		if key.UpdatedBy == nil {
			continue
		}
		id := key.UpdatedBy.String()
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	byID, err := s.lookupUsers(ctx, ids)
	if err != nil {
		return err
	}
	for i := range keys {
		keys[i].UpdatedByName, keys[i].UpdatedByUsername = identityOf(keys[i].UpdatedBy, byID)
	}
	return nil
}

// enrichConfig fills the updater identity for one config row.
func (s *SystemConfigService) enrichConfig(ctx context.Context, config SystemConfig) (SystemConfig, error) {
	ids := []string{}
	if config.UpdatedBy != nil {
		ids = append(ids, config.UpdatedBy.String())
	}
	byID, err := s.lookupUsers(ctx, ids)
	if err != nil {
		return SystemConfig{}, err
	}
	config.UpdatedByName, config.UpdatedByUsername = identityOf(config.UpdatedBy, byID)
	return config, nil
}

// lookupUsers resolves existing users in one batched IAM read. Unknown ids are
// absent from the map; nil users (partial test wiring) degrades to no names.
func (s *SystemConfigService) lookupUsers(ctx context.Context, ids []string) (map[string]UserSummary, error) {
	byID := map[string]UserSummary{}
	if s.users == nil || len(ids) == 0 {
		return byID, nil
	}
	summaries, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("resolve system config updaters: %w", err)
	}
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	return byID, nil
}

// identityOf returns the nullable name/username projection for updated_by.
// nil updated_by (system write) or an unknown/deleted user yields (nil, nil).
func identityOf(updatedBy *uuid.UUID, byID map[string]UserSummary) (*string, *string) {
	if updatedBy == nil {
		return nil, nil
	}
	summary, ok := byID[updatedBy.String()]
	if !ok {
		return nil, nil
	}
	var name, username *string
	if summary.Name != "" {
		name = &summary.Name
	}
	if summary.Username != "" {
		username = &summary.Username
	}
	return name, username
}

// encodeConfigValue rejects non-object JSON (null arrives as a nil map).
func encodeConfigValue(value map[string]any) (json.RawMessage, error) {
	if value == nil {
		return nil, problem.ErrInvalid("value 必须是 JSON 对象。")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, problem.ErrInvalid("value 必须是合法的 JSON 对象。")
	}
	return encoded, nil
}

// configValueClass maps the contract key to its structural contract. The key
// constant comes from IAM so registration and ops validation cannot drift.
func configValueClass(key string) domain.ConfigValueClass {
	if key == iamapp.TeacherInviteConfigKey {
		return domain.ConfigValueTeacherInvite
	}
	return domain.ConfigValueGeneric
}

// operatorID parses the actor id for updated_by (nil is tolerated: system write).
func operatorID(actor authz.Principal) (*uuid.UUID, error) {
	if actor.UserID == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(actor.UserID)
	if err != nil {
		return nil, problem.ErrInternal("操作者 ID 非法。")
	}
	return &parsed, nil
}

// recordUpdate emits the single audit row for a config write. Detail is
// deliberately limited to the key and field names (the value is never echoed).
func (s *SystemConfigService) recordUpdate(ctx context.Context, actor authz.Principal, key string, value map[string]any) {
	fields := make([]string, 0, len(value))
	for name := range value {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	writeAudit(ctx, s.logger, s.audit, actor, SystemConfigAuditAction, systemConfigTargetType,
		key, map[string]any{"key": key, "fields": fields})
}

// writeAudit emits one best-effort audit row (ADR-009: never joins the business
// transaction, never turns success into failure). detail holds ids/field names
// only; the ADM writer masks a last time before the insert.
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal,
	action, targetType, targetID string, detail map[string]any) {
	entry := audit.Entry{
		ActorName:  actor.Name,
		ActorRole:  string(actor.Role),
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		RequestID:  problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if len(detail) > 0 {
		if encoded, err := json.Marshal(detail); err == nil {
			entry.Detail = encoded
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// Boundary error mapping for ADM use cases. Rule failures come from
// internal/domain; infrastructure errors stay opaque 500s.

// AsProblem translates a domain error to the single boundary error type; other
// errors pass through untouched (rendered as 500 by the composition root).
func AsProblem(err error) error {
	var ruleErr *domain.Error
	if !errors.As(err, &ruleErr) {
		return err
	}
	switch ruleErr.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(ruleErr.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(ruleErr.Message)
	case domain.CodeNotFound:
		return problem.ErrNotFound(ruleErr.Message)
	default:
		return problem.ErrInternal("ADM 规则错误码未映射。")
	}
}
