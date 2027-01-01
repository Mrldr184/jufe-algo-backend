package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
)

const inviteHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestGetSystemConfigsOmitsValue(t *testing.T) {
	fx, ctx := newAdminFixture()
	fx.configs.rows["b.key"] = admapp.SystemConfig{Key: "b.key", Value: json.RawMessage(`{"x":1}`), UpdatedAt: fixedNow}
	fx.configs.rows["a.key"] = admapp.SystemConfig{Key: "a.key", Value: json.RawMessage(`{"y":2}`), UpdatedAt: fixedNow}

	resp, err := fx.handler.GetSystemConfigs(ctx, privateapi.GetSystemConfigsRequestObject{})
	if err != nil {
		t.Fatalf("GetSystemConfigs = %v", err)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(encoded), "\"value\"") {
		t.Fatalf("list response echoes value: %s", encoded)
	}
	keys := resp.(privateapi.GetSystemConfigs200JSONResponse)
	if len(keys) != 2 || keys[0].Key != "a.key" || keys[1].Key != "b.key" {
		t.Fatalf("keys = %+v, want a.key, b.key", keys)
	}
}

func TestGetSystemConfigAdmin(t *testing.T) {
	fx, ctx := newAdminFixture()
	updatedBy := uuid.New()
	fx.configs.rows["register.invite_code.teacher"] = admapp.SystemConfig{
		Key: "register.invite_code.teacher", Value: json.RawMessage(`{"salt":"aabb","hash":"` + inviteHash + `"}`),
		UpdatedBy: &updatedBy, UpdatedAt: fixedNow,
	}
	resp, err := fx.handler.GetSystemConfig(ctx, privateapi.GetSystemConfigRequestObject{Key: "register.invite_code.teacher"})
	if err != nil {
		t.Fatalf("GetSystemConfig = %v", err)
	}
	config := resp.(privateapi.GetSystemConfig200JSONResponse)
	if config.Key != "register.invite_code.teacher" {
		t.Fatalf("key = %q", config.Key)
	}
	if config.Value["salt"] != "aabb" {
		t.Fatalf("value = %#v, want salt", config.Value)
	}
	if config.UpdatedBy == nil || *config.UpdatedBy != updatedBy {
		t.Fatalf("updated_by = %v, want %s", config.UpdatedBy, updatedBy)
	}
}

func TestSystemConfigBadRequests(t *testing.T) {
	body := privateapi.SystemConfigPatchRequest{Value: map[string]any{"a": 1}}
	tests := []struct {
		name string
		call func(fx *fixture, ctx context.Context) error
		want int
	}{
		{"get missing key", func(fx *fixture, ctx context.Context) error {
			_, err := fx.handler.GetSystemConfig(ctx, privateapi.GetSystemConfigRequestObject{Key: "missing.key"})
			return err
		}, 404},
		{"get invalid key", func(fx *fixture, ctx context.Context) error {
			_, err := fx.handler.GetSystemConfig(ctx, privateapi.GetSystemConfigRequestObject{Key: "Bad Key"})
			return err
		}, 400},
		{"patch missing body", func(fx *fixture, ctx context.Context) error {
			_, err := fx.handler.PatchSystemConfig(ctx, privateapi.PatchSystemConfigRequestObject{Key: "register.invite_code.teacher"})
			return err
		}, 400},
		{"patch invalid key", func(fx *fixture, ctx context.Context) error {
			_, err := fx.handler.PatchSystemConfig(ctx, privateapi.PatchSystemConfigRequestObject{Key: "Bad Key", Body: &body})
			return err
		}, 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fx, ctx := newAdminFixture()
			requireProblemStatus(t, tc.call(fx, ctx), tc.want)
		})
	}
}

func TestSystemConfigPermissions(t *testing.T) {
	t.Run("teacher cannot read existing or missing key", func(t *testing.T) {
		for _, key := range []string{"register.invite_code.teacher", "missing.key"} {
			fx := newFixture(uuid.NewString(), "TEACHER")
			fx.configs.rows["register.invite_code.teacher"] = admapp.SystemConfig{Key: key}
			_, err := fx.handler.GetSystemConfig(fx.ctx, privateapi.GetSystemConfigRequestObject{Key: key})
			requireProblemStatus(t, err, 403)
		}
	})
	t.Run("assistant cannot list", func(t *testing.T) {
		fx := newFixture(uuid.NewString(), "ASSISTANT")
		_, err := fx.handler.GetSystemConfigs(fx.ctx, privateapi.GetSystemConfigsRequestObject{})
		requireProblemStatus(t, err, 403)
	})
	t.Run("anonymous list is 401", func(t *testing.T) {
		fx := newFixture("", "")
		_, err := fx.handler.GetSystemConfigs(context.Background(), privateapi.GetSystemConfigsRequestObject{})
		requireProblemStatus(t, err, 401)
	})
	t.Run("student cannot patch", func(t *testing.T) {
		fx := newFixture(uuid.NewString(), "STUDENT")
		body := privateapi.SystemConfigPatchRequest{Value: map[string]any{"a": 1}}
		_, err := fx.handler.PatchSystemConfig(fx.ctx, privateapi.PatchSystemConfigRequestObject{
			Key: "register.invite_code.teacher", Body: &body,
		})
		requireProblemStatus(t, err, 403)
		if len(fx.configs.upserts) != 0 || len(fx.audit.Entries()) != 0 {
			t.Fatal("forbidden write touched the repo or audit")
		}
	})
}

func TestPatchSystemConfigWritesAuditWithoutValue(t *testing.T) {
	fx, ctx := newAdminFixture()
	value := map[string]any{"salt": "aabbccdd", "hash": inviteHash}
	body := privateapi.SystemConfigPatchRequest{Value: value}

	resp, err := fx.handler.PatchSystemConfig(ctx, privateapi.PatchSystemConfigRequestObject{
		Key: "register.invite_code.teacher", Body: &body,
	})
	if err != nil {
		t.Fatalf("PatchSystemConfig = %v, want nil", err)
	}
	result := resp.(privateapi.PatchSystemConfig200JSONResponse)
	if result.Key != "register.invite_code.teacher" || result.Value["salt"] != "aabbccdd" {
		t.Fatalf("write result = %+v", result)
	}
	if len(fx.configs.upserts) != 1 {
		t.Fatalf("upserts = %d, want 1", len(fx.configs.upserts))
	}
	entries := fx.audit.Entries()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != admapp.SystemConfigAuditAction || entry.TargetType != "system_config" {
		t.Fatalf("audit = %+v", entry)
	}
	if entry.TargetID != "register.invite_code.teacher" || entry.RequestID != "trace-admin" {
		t.Fatalf("audit target/request = %q/%q", entry.TargetID, entry.RequestID)
	}
	if entry.ActorName != "运维甲" || entry.ActorRole != "ADMIN" || entry.ActorID == nil {
		t.Fatalf("audit actor = %+v", entry)
	}
	detail := string(entry.Detail)
	for _, secret := range []string{"aabbccdd", inviteHash} {
		if strings.Contains(detail, secret) {
			t.Fatalf("audit detail leaks the value: %s", detail)
		}
	}
	for _, field := range []string{"\"key\"", "\"fields\"", "\"hash\"", "\"salt\""} {
		if !strings.Contains(detail, field) {
			t.Fatalf("audit detail %s lost %s", detail, field)
		}
	}
}

func TestPatchSystemConfigRejectsInvalidStructure(t *testing.T) {
	fx, ctx := newAdminFixture()
	body := privateapi.SystemConfigPatchRequest{Value: map[string]any{"salt": "abc", "hash": "nope"}}
	_, err := fx.handler.PatchSystemConfig(ctx, privateapi.PatchSystemConfigRequestObject{
		Key: "register.invite_code.teacher", Body: &body,
	})
	requireProblemStatus(t, err, 422)
	if len(fx.configs.upserts) != 0 || len(fx.audit.Entries()) != 0 {
		t.Fatal("rejected write touched the repo or audit")
	}
}

func TestSystemConfigIdentityFieldsInResponses(t *testing.T) {
	fx, ctx := newAdminFixture()
	updaterID := uuid.NewString()
	updaterUUID := uuid.MustParse(updaterID)
	fx.users.summaries[updaterID] = admapp.UserSummary{ID: updaterID, Username: "updater_u", Name: "修改者甲", Role: "ADMIN"}
	fx.configs.rows["a.key"] = admapp.SystemConfig{Key: "a.key", Value: json.RawMessage(`{"x":1}`), UpdatedBy: &updaterUUID, UpdatedAt: fixedNow}
	fx.configs.rows["b.key"] = admapp.SystemConfig{Key: "b.key", Value: json.RawMessage(`{"y":2}`), UpdatedAt: fixedNow}

	resp, err := fx.handler.GetSystemConfigs(ctx, privateapi.GetSystemConfigsRequestObject{})
	if err != nil {
		t.Fatalf("GetSystemConfigs = %v", err)
	}
	keys := resp.(privateapi.GetSystemConfigs200JSONResponse)
	if len(keys) != 2 {
		t.Fatalf("keys = %d, want 2", len(keys))
	}
	if keys[0].UpdatedByName == nil || *keys[0].UpdatedByName != "修改者甲" ||
		keys[0].UpdatedByUsername == nil || *keys[0].UpdatedByUsername != "updater_u" {
		t.Fatalf("a.key identity = %v/%v, want 修改者甲/updater_u", keys[0].UpdatedByName, keys[0].UpdatedByUsername)
	}
	if keys[1].UpdatedByName != nil || keys[1].UpdatedByUsername != nil {
		t.Fatalf("system row identity = %v/%v, want nil/nil", keys[1].UpdatedByName, keys[1].UpdatedByUsername)
	}

	detailResp, err := fx.handler.GetSystemConfig(ctx, privateapi.GetSystemConfigRequestObject{Key: "a.key"})
	if err != nil {
		t.Fatalf("GetSystemConfig = %v", err)
	}
	config := detailResp.(privateapi.GetSystemConfig200JSONResponse)
	if config.UpdatedByName == nil || *config.UpdatedByName != "修改者甲" ||
		config.UpdatedByUsername == nil || *config.UpdatedByUsername != "updater_u" {
		t.Fatalf("detail identity = %v/%v, want 修改者甲/updater_u", config.UpdatedByName, config.UpdatedByUsername)
	}
}

func TestGetSystemConfigsAndDetailPropagateRepoErrors(t *testing.T) {
	fx, ctx := newAdminFixture()
	fx.configs.listErr = errors.New("boom")
	if _, err := fx.handler.GetSystemConfigs(ctx, privateapi.GetSystemConfigsRequestObject{}); err == nil {
		t.Fatal("GetSystemConfigs swallowed the repository error")
	}
	fx.configs.getErr = errors.New("boom")
	if _, err := fx.handler.GetSystemConfig(ctx, privateapi.GetSystemConfigRequestObject{Key: "a.key"}); err == nil {
		t.Fatal("GetSystemConfig swallowed the repository error")
	}
}
