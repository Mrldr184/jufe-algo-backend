package http_test

// OPS 系统健康读口（GET /api/admin/system/health）。
//
// 权限：仅 ADMIN（《权限与可见性》 admin.system_health）；未登录 401。响应体与 /healthz 同形，
// 由 cmd/server 的同一个 httpapi.Snapshot 采集（这里用固定假快照代替）。

import (
	"context"
	"testing"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
)

// adminHealthHandler builds the handler with the given collector and an ADMIN session.
func adminHealthHandler(health admapp.HealthProvider) *admhttp.PrivateHandler {
	if health == nil {
		health = fakeHealth
	}
	adminID := uuid.NewString()
	users := &fakeUsers{summaries: map[string]admapp.UserSummary{
		adminID: {ID: adminID, Username: "ops_admin", Name: "运维管理员", Role: "ADMIN"},
	}}
	return admhttp.NewPrivateHandler(nil, nil, users, &fakeSessions{id: adminID}, nil, health)
}

// TestGetAdminSystemHealthAdmin pins the successful shape: every field of the
// snapshot is mapped, including the nested migration/river objects.
func TestGetAdminSystemHealthAdmin(t *testing.T) {
	resp, err := adminHealthHandler(nil).GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetAdminSystemHealth = %v", err)
	}
	health := resp.(privateapi.GetAdminSystemHealth200JSONResponse)
	if health.Status != privateapi.AdminSystemHealthStatusOk || health.Db != privateapi.AdminSystemHealthDbOk {
		t.Fatalf("status/db = %s/%s, want ok/ok", health.Status, health.Db)
	}
	if health.Migration.Version != 1 || !health.Migration.Ok {
		t.Fatalf("migration = %+v, want version 1 ok", health.Migration)
	}
	if health.River.Queued != 3 {
		t.Fatalf("river.queued = %d, want 3", health.River.Queued)
	}
	if health.Version != "test" {
		t.Fatalf("version = %q, want the provider value", health.Version)
	}
	// 追加段（《数据从哪里来》）：每个接线了探测的平台一条，字段原样搬过来。
	if health.Sources == nil || len(*health.Sources) != 1 {
		t.Fatalf("sources = %v, want exactly one platform reading", health.Sources)
	}
	source := (*health.Sources)[0]
	if source.Platform != "ATCODER" || source.Status != privateapi.AdminSystemHealthSourceStatusOk {
		t.Fatalf("source = %+v, want ATCODER/ok", source)
	}
	if source.LastUpstreamAt == nil || source.CheckedAt == nil || source.LastError != nil {
		t.Fatalf("source timestamps = %+v, want both set and no error", source)
	}
	if source.ConsecutiveEmpty != 0 {
		t.Fatalf("source consecutive_empty = %d, want 0", source.ConsecutiveEmpty)
	}
}

// TestGetAdminSystemHealthOmitsUnwiredSources keeps the section honest: 没有接线读取
// 就不输出 sources（omitempty），不要伪造一个空数组。
func TestGetAdminSystemHealthOmitsUnwiredSources(t *testing.T) {
	wired := func(context.Context) admapp.HealthSnapshot {
		return admapp.HealthSnapshot{Status: "ok", DB: "ok", MigrationVersion: 1, MigrationOK: true,
			RiverQueued: 0, Version: "test"}
	}
	response, err := adminHealthHandler(wired).GetAdminSystemHealth(
		context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetAdminSystemHealth = %v", err)
	}
	health := response.(privateapi.GetAdminSystemHealth200JSONResponse)
	if health.Sources != nil {
		t.Fatalf("sources = %v, want nil (nothing was wired to report)", health.Sources)
	}
}

// TestGetAdminSystemHealthDegraded keeps degraded readings readable instead of
// erroring: the operation always answers 200 with the detail in the body.
func TestGetAdminSystemHealthDegraded(t *testing.T) {
	degraded := func(context.Context) admapp.HealthSnapshot {
		return admapp.HealthSnapshot{Status: "degraded", DB: "down", MigrationVersion: 1, MigrationOK: false, Version: "test"}
	}
	resp, err := adminHealthHandler(degraded).GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	if err != nil {
		t.Fatalf("GetAdminSystemHealth = %v", err)
	}
	health := resp.(privateapi.GetAdminSystemHealth200JSONResponse)
	if health.Status != privateapi.AdminSystemHealthStatusDegraded || health.Db != privateapi.AdminSystemHealthDbDown {
		t.Fatalf("status/db = %s/%s, want degraded/down", health.Status, health.Db)
	}
	if health.Migration.Ok {
		t.Fatal("migration.ok must stay false for a degraded snapshot")
	}
}

// TestGetAdminSystemHealthRequiresAdmin pins 403 for every non-admin role.
func TestGetAdminSystemHealthRequiresAdmin(t *testing.T) {
	for _, role := range []string{"STUDENT", "ASSISTANT", "TEACHER"} {
		t.Run(role, func(t *testing.T) {
			fx := newFixture(uuid.NewString(), role)
			_, err := fx.handler.GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
			requireProblemStatus(t, err, 403)
		})
	}
}

// TestGetAdminSystemHealthAnonymous pins 401 before any health work happens.
func TestGetAdminSystemHealthAnonymous(t *testing.T) {
	fx := newFixture("", "STUDENT")
	_, err := fx.handler.GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	requireProblemStatus(t, err, 401)
}

// TestGetAdminSystemHealthUnwiredProvider proves a missing collector degrades to 503
// instead of fabricating an "ok" snapshot.
func TestGetAdminSystemHealthUnwiredProvider(t *testing.T) {
	adminID := uuid.NewString()
	users := &fakeUsers{summaries: map[string]admapp.UserSummary{
		adminID: {ID: adminID, Username: "ops_admin", Name: "运维管理员", Role: "ADMIN"},
	}}
	unwired := admhttp.NewPrivateHandler(nil, nil, users, &fakeSessions{id: adminID}, nil, nil)
	_, err := unwired.GetAdminSystemHealth(context.Background(), privateapi.GetAdminSystemHealthRequestObject{})
	requireProblemStatus(t, err, 503)
}
