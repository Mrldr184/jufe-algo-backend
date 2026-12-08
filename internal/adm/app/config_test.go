package app

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/adm/internal/domain"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

const validInviteHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// memConfigRepo is an in-memory SystemConfigRepo.
type memConfigRepo struct {
	rows      map[string]SystemConfig
	upserts   []SystemConfigUpsert
	getErr    error
	upsertErr error
}

func newMemConfigRepo() *memConfigRepo {
	return &memConfigRepo{rows: map[string]SystemConfig{}}
}

func (r *memConfigRepo) ListSystemConfigKeys(_ context.Context) ([]SystemConfigSummary, error) {
	keys := make([]string, 0, len(r.rows))
	for key := range r.rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]SystemConfigSummary, 0, len(keys))
	for _, key := range keys {
		rows := r.rows[key]
		items = append(items, SystemConfigSummary{Key: rows.Key, UpdatedBy: rows.UpdatedBy, UpdatedAt: rows.UpdatedAt})
	}
	return items, nil
}

func (r *memConfigRepo) GetSystemConfig(_ context.Context, key string) (SystemConfig, bool, error) {
	if r.getErr != nil {
		return SystemConfig{}, false, r.getErr
	}
	config, ok := r.rows[key]
	return config, ok, nil
}

func (r *memConfigRepo) UpsertSystemConfig(_ context.Context, in SystemConfigUpsert) (SystemConfig, error) {
	if r.upsertErr != nil {
		return SystemConfig{}, r.upsertErr
	}
	r.upserts = append(r.upserts, in)
	config := SystemConfig{Key: in.Key, Value: in.Value, UpdatedBy: in.UpdatedBy, UpdatedAt: time.Unix(100, 0).UTC()}
	r.rows[in.Key] = config
	return config, nil
}

func TestSystemConfigUpdateWritesMaskedAudit(t *testing.T) {
	repo := newMemConfigRepo()
	writer := &recordingWriter{}
	service := NewSystemConfigService(repo, writer, testLogger())
	actor := Actor{ID: uuid.NewString(), Name: "管理员甲", Role: "ADMIN", RequestID: "trace-1"}
	value := map[string]any{"salt": "aabbccdd", "hash": validInviteHash}

	if _, err := service.Update(context.Background(), actor, iamapp.TeacherInviteConfigKey, value); err != nil {
		t.Fatalf("Update = %v, want nil", err)
	}
	if len(repo.upserts) != 1 {
		t.Fatalf("upserts = %d, want 1", len(repo.upserts))
	}
	entries := writer.snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %d, want exactly 1", len(entries))
	}
	entry := entries[0]
	if entry.Action != SystemConfigAuditAction || entry.TargetType != "system_config" || entry.TargetID != iamapp.TeacherInviteConfigKey {
		t.Fatalf("audit identity = %+v, want action/target_type/target_id", entry)
	}
	if entry.ActorID == nil || entry.ActorID.String() != actor.ID {
		t.Fatalf("audit actor id = %v, want %s", entry.ActorID, actor.ID)
	}
	if entry.ActorName != actor.Name || entry.ActorRole != actor.Role || entry.RequestID != actor.RequestID {
		t.Fatalf("audit actor snapshot = %+v", entry)
	}
	detail := string(entry.Detail)
	for _, secret := range []string{"aabbccdd", validInviteHash} {
		if strings.Contains(detail, secret) {
			t.Fatalf("audit detail leaks the config value: %s", detail)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(entry.Detail, &decoded); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if decoded["key"] != iamapp.TeacherInviteConfigKey {
		t.Fatalf("detail key = %#v", decoded["key"])
	}
	fields, ok := decoded["fields"].([]any)
	if !ok || len(fields) != 2 || fields[0] != "hash" || fields[1] != "salt" {
		t.Fatalf("detail fields = %#v, want [hash salt]", decoded["fields"])
	}
}

func TestSystemConfigUpdateRejectsInvalidTeacherInvite(t *testing.T) {
	tests := []struct {
		name  string
		value map[string]any
	}{
		{name: "missing hash", value: map[string]any{"salt": "aabb"}},
		{name: "extra field", value: map[string]any{"salt": "aabb", "hash": validInviteHash, "x": 1}},
		{name: "odd salt", value: map[string]any{"salt": "abc", "hash": validInviteHash}},
		{name: "short hash", value: map[string]any{"salt": "aabb", "hash": validInviteHash[:63]}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMemConfigRepo()
			writer := &recordingWriter{}
			service := NewSystemConfigService(repo, writer, testLogger())
			_, err := service.Update(context.Background(), Actor{ID: uuid.NewString(), Role: "ADMIN"}, iamapp.TeacherInviteConfigKey, tt.value)
			assertProblem(t, err, 422)
			if len(repo.upserts) != 0 || len(writer.snapshot()) != 0 {
				t.Fatalf("invalid value wrote config/audit rows")
			}
		})
	}
}

func TestSystemConfigUpdateRejectsBadInput(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value map[string]any
		want  int
	}{
		{name: "null value", key: "cache.ttl", value: nil, want: 400},
		{name: "invalid key", key: "Bad.Key", value: map[string]any{"a": 1}, want: 400},
		{name: "oversized value", key: "cache.ttl", value: map[string]any{"blob": strings.Repeat("x", domain.MaxConfigValueBytes)}, want: 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMemConfigRepo()
			writer := &recordingWriter{}
			service := NewSystemConfigService(repo, writer, testLogger())
			_, err := service.Update(context.Background(), Actor{ID: uuid.NewString(), Role: "ADMIN"}, tt.key, tt.value)
			assertProblem(t, err, tt.want)
			if len(repo.upserts) != 0 || len(writer.snapshot()) != 0 {
				t.Fatalf("rejected update wrote config/audit rows")
			}
		})
	}
}

func TestSystemConfigUpdateGenericKey(t *testing.T) {
	repo := newMemConfigRepo()
	writer := &recordingWriter{}
	service := NewSystemConfigService(repo, writer, testLogger())
	config, err := service.Update(context.Background(), Actor{ID: uuid.NewString(), Role: "ADMIN"},
		"cache.snapshot.ttl", map[string]any{"seconds": 60})
	if err != nil {
		t.Fatalf("Update = %v, want nil", err)
	}
	if config.Key != "cache.snapshot.ttl" {
		t.Fatalf("config key = %q", config.Key)
	}
	if len(writer.snapshot()) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(writer.snapshot()))
	}
}

func TestSystemConfigGet(t *testing.T) {
	repo := newMemConfigRepo()
	repo.rows["register.invite_code.teacher"] = SystemConfig{
		Key: "register.invite_code.teacher", Value: json.RawMessage(`{"salt":"aabb","hash":"x"}`), UpdatedAt: time.Unix(1, 0).UTC(),
	}
	service := NewSystemConfigService(repo, nil, testLogger())
	config, err := service.Get(context.Background(), "register.invite_code.teacher")
	if err != nil || config.Key == "" {
		t.Fatalf("Get = %+v, %v", config, err)
	}
	if _, err := service.Get(context.Background(), "missing.key"); err == nil {
		t.Fatal("Get(missing) = nil, want 404")
	} else {
		assertProblem(t, err, 404)
	}
	if _, err := service.Get(context.Background(), "Bad.Key"); err == nil {
		t.Fatal("Get(invalid key) = nil, want 400")
	} else {
		assertProblem(t, err, 400)
	}
}

func TestSystemConfigList(t *testing.T) {
	repo := newMemConfigRepo()
	repo.rows["b.key"] = SystemConfig{Key: "b.key", Value: json.RawMessage(`{"x":1}`)}
	repo.rows["a.key"] = SystemConfig{Key: "a.key", Value: json.RawMessage(`{"y":2}`)}
	service := NewSystemConfigService(repo, nil, testLogger())
	keys, err := service.List(context.Background())
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	if len(keys) != 2 || keys[0].Key != "a.key" || keys[1].Key != "b.key" {
		t.Fatalf("List = %+v, want key order a.key, b.key", keys)
	}
}

func TestSystemConfigUpsertError(t *testing.T) {
	repo := newMemConfigRepo()
	repo.upsertErr = errors.New("boom")
	service := NewSystemConfigService(repo, nil, testLogger())
	_, err := service.Update(context.Background(), Actor{ID: uuid.NewString(), Role: "ADMIN"}, "cache.ttl", map[string]any{"a": 1})
	if err == nil || problem.AsError(err) != nil {
		t.Fatalf("Update repo failure = %v, want opaque infra error", err)
	}
}

// assertProblem asserts the boundary status of a problem error.
func assertProblem(t *testing.T, err error, status int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem status %d, got nil", status)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a problem error", err)
	}
	if boundary.Status != status {
		t.Fatalf("problem status = %d, want %d", boundary.Status, status)
	}
}
