package http_test

// 独立验证（t29）· ADMIN 系统健康接口的降级语义（L2，无数据库）。
//
// 口径来源（private.yaml#getAdminSystemHealth + 08 §2.3）：
//   - 降级是「body 里的信息」而不是 HTTP 失败：本接口恒 200，返回
//     status=degraded / db=down / migration.ok=false，页面才有字段可展示；
//   - 503 只属于 /healthz（探针语义），本接口的契约里不声明 503。
// 这里用可控的 HealthProvider 注入「DB 不可用」的快照，只观察 HTTP 状态与 JSON 字段。
// 与 /healthz 的「同体不同码」对照在 cmd/server 的适配器用例里做（需要同一份 Snapshot）。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
	"jufe-algo/internal/platform/httpapi"
)

// degradedSnapshot is what the shared collector reports when the DB probe fails.
func degradedSnapshot(context.Context) admapp.HealthSnapshot {
	return admapp.HealthSnapshot{
		Status: "degraded", DB: "down",
		MigrationVersion: 7, MigrationOK: false,
		RiverQueued: 11, Version: "v-test-t29",
	}
}

// degradedAdminHandler wires the real ADM handler around the degraded snapshot.
func degradedAdminHandler() *admhttp.PrivateHandler {
	adminID := uuid.NewString()
	users := &fakeUsers{summaries: map[string]admapp.UserSummary{
		adminID: {ID: adminID, Username: "t29_ops_admin", Name: "运维管理员", Role: "ADMIN"},
	}}
	return admhttp.NewPrivateHandler(nil, nil, users, &fakeSessions{id: adminID}, nil, degradedSnapshot)
}

// TestAdminSystemHealthDegradedStays200 pins the deliberate status-code difference
// from /healthz: the private API renders failures as problem+json, so a 503 would
// throw away the body the admin page needs.
func TestAdminSystemHealthDegradedStays200(t *testing.T) {
	response, err := degradedAdminHandler().GetAdminSystemHealth(
		context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetAdminSystemHealth = %v, want a response (degraded is not an HTTP error)", err)
	}
	recorder := httptest.NewRecorder()
	if err := response.VisitGetAdminSystemHealthResponse(recorder); err != nil {
		t.Fatalf("render response: %v", err)
	}
	result := recorder.Result()
	defer func() { _ = result.Body.Close() }()

	if result.StatusCode != http.StatusOK {
		t.Fatalf("degraded admin health = %d, want 200 (degradation lives in the body)", result.StatusCode)
	}
	if contentType := result.Header.Get("Content-Type"); contentType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentType)
	}

	var body struct {
		Status    string `json:"status"`
		DB        string `json:"db"`
		Migration struct {
			Version int64 `json:"version"`
			OK      bool  `json:"ok"`
		} `json:"migration"`
		River struct {
			Queued int64 `json:"queued"`
		} `json:"river"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(result.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "degraded" || body.DB != "down" {
		t.Fatalf("status/db = %q/%q, want degraded/down", body.Status, body.DB)
	}
	if body.Migration.OK {
		t.Fatal("migration.ok = true, want false on a degraded snapshot")
	}
	if body.Migration.Version != 7 || body.River.Queued != 11 || body.Version != "v-test-t29" {
		t.Fatalf("body = %+v, want every snapshot field mirrored", body)
	}
}

// TestAdminSystemHealthDegradedBodyMatchesHealthzSnapshot closes the loop with the
// platform collector: build the ADMIN body from a real degraded httpapi.Snapshot
// (the /healthz source), then require the two JSON documents to be identical while
// the status codes follow their documented difference (200 vs 503).
func TestAdminSystemHealthDegradedBodyMatchesHealthzSnapshot(t *testing.T) {
	deps := httpapi.HealthDeps{
		Version: "v-t29-equal",
		DB:      func(context.Context) error { return errors.New("db unavailable") },
		Migration: func(context.Context) (int64, bool, error) {
			return 7, true, nil
		},
		River: func(context.Context) (int64, error) { return 11, nil },
	}
	snapshot, healthzStatus := httpapi.Snapshot(context.Background(), deps)
	if healthzStatus != http.StatusServiceUnavailable {
		t.Fatalf("/healthz degraded status = %d, want 503", healthzStatus)
	}

	// cmd/server 的适配器把同一份快照映射到 ADM 端口（适配器本身在 cmd/server 用例验证）。
	provider := func(context.Context) admapp.HealthSnapshot {
		return admapp.HealthSnapshot{
			Status: snapshot.Status, DB: snapshot.DB,
			MigrationVersion: snapshot.Migration.Version, MigrationOK: snapshot.Migration.OK,
			RiverQueued: snapshot.River.Queued, Version: snapshot.Version,
		}
	}
	adminID := uuid.NewString()
	handler := admhttp.NewPrivateHandler(nil, nil,
		&fakeUsers{summaries: map[string]admapp.UserSummary{
			adminID: {ID: adminID, Username: "t29_equal_admin", Name: "运维", Role: "ADMIN"},
		}},
		&fakeSessions{id: adminID}, nil, provider)
	response, err := handler.GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetAdminSystemHealth = %v", err)
	}
	recorder := httptest.NewRecorder()
	if err := response.VisitGetAdminSystemHealthResponse(recorder); err != nil {
		t.Fatalf("render admin health: %v", err)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("degraded admin health = %d, want 200", recorder.Code)
	}

	healthzBody, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal /healthz snapshot: %v", err)
	}
	decode := func(raw []byte) map[string]any {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var object map[string]any
		if err := decoder.Decode(&object); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return object
	}
	if fromAdmin, fromHealthz := decode(recorder.Body.Bytes()), decode(healthzBody); !reflect.DeepEqual(fromAdmin, fromHealthz) {
		t.Fatalf("admin body = %v, want identical to /healthz body %v", fromAdmin, fromHealthz)
	}
}
