package main

// 独立验证（t29）· 「同一份快照」的生产适配器：admHealthAdapter。
//
// /healthz 与 ADMIN 诊断接口共用 httpapi.Snapshot；cmd/server 的唯一接线是
// healthDeps(pool) + admHealthAdapter(deps)。本用例用注入的 HealthDeps 走真实适配器，
// 断言：
//   - /healthz 口径不变：健康 200、降级 503；
//   - 适配器把快照的六个字段原样搬到 ADM 端口类型（status/db/migration.version/
//     migration.ok/river.queued/version），不丢字段、不改值。
// 处理器渲染（恒 200）在 internal/adm/internal/http 的用例里覆盖，两者拼起来就是
// 「同一份 body、按用途不同状态码」。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"jufe-algo/internal/platform/httpapi"
)

// TestAdminHealthAdapterMirrorsHealthzSnapshot pins the adapter identity mapping.
func TestAdminHealthAdapterMirrorsHealthzSnapshot(t *testing.T) {
	cases := []struct {
		name        string
		db          func(context.Context) error
		wantHealthz int
		wantStatus  string
		wantDB      string
	}{
		{
			name: "healthy", db: func(context.Context) error { return nil },
			wantHealthz: http.StatusOK, wantStatus: "ok", wantDB: "ok",
		},
		{
			name: "db-down", db: func(context.Context) error { return errors.New("db unavailable") },
			wantHealthz: http.StatusServiceUnavailable, wantStatus: "degraded", wantDB: "down",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			deps := httpapi.HealthDeps{
				Version: "v-t29-adapter",
				DB:      testCase.db,
				Migration: func(context.Context) (int64, bool, error) {
					return 3, true, nil
				},
				River: func(context.Context) (int64, error) { return 5, nil },
			}

			snapshot, healthzStatus := httpapi.Snapshot(context.Background(), deps)
			if healthzStatus != testCase.wantHealthz {
				t.Fatalf("/healthz status = %d, want %d; snapshot=%+v", healthzStatus, testCase.wantHealthz, snapshot)
			}
			if snapshot.Status != testCase.wantStatus || snapshot.DB != testCase.wantDB {
				t.Fatalf("/healthz body = %+v, want status/db %s/%s", snapshot, testCase.wantStatus, testCase.wantDB)
			}

			// 生产适配器就是后台端点看到的快照来源：字段必须逐项一致。
			adm := admHealthAdapter(deps)(context.Background())
			if adm.Status != snapshot.Status || adm.DB != snapshot.DB ||
				adm.MigrationVersion != snapshot.Migration.Version ||
				adm.MigrationOK != snapshot.Migration.OK ||
				adm.RiverQueued != snapshot.River.Queued ||
				adm.Version != snapshot.Version {
				t.Fatalf("adapter snapshot = %+v, want the /healthz snapshot %+v", adm, snapshot)
			}
		})
	}
}

// TestAdminHealthAdapterCarriesSourceSection covers 08 §2.7-8: 后台接口带 per-platform
// 新鲜度、停更即降级；/healthz 的 body 不因为这条新链路多出任何键。
func TestAdminHealthAdapterCarriesSourceSection(t *testing.T) {
	upstream := time.Date(2026, 12, 10, 11, 39, 0, 0, time.UTC)
	checked := time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)
	message := "上游连续 3 次返回空窗口，数据源疑似停更。"
	deps := httpapi.HealthDeps{
		Version:   "v-t29-sources",
		DB:        func(context.Context) error { return nil },
		Migration: func(context.Context) (int64, bool, error) { return 3, true, nil },
		River:     func(context.Context) (int64, error) { return 0, nil },
	}

	// 不挂 Sources：/healthz 的快照与 body 都是原来的五个字段。
	healthzSnapshot, healthzStatus := httpapi.Snapshot(context.Background(), deps)
	if healthzStatus != http.StatusOK || len(healthzSnapshot.Sources) != 0 {
		t.Fatalf("/healthz snapshot = %+v status=%d, want no sources section", healthzSnapshot, healthzStatus)
	}
	healthzBody, err := json.Marshal(healthzSnapshot)
	if err != nil {
		t.Fatalf("marshal /healthz snapshot: %v", err)
	}
	var healthzKeys map[string]any
	if err := json.Unmarshal(healthzBody, &healthzKeys); err != nil {
		t.Fatalf("decode /healthz body: %v", err)
	}
	if _, ok := healthzKeys["sources"]; ok {
		t.Fatalf("/healthz body must not grow a sources key: %s", healthzBody)
	}

	// 挂上 Sources（后台接口的接线）：stale → degraded，字段进 ADM 端口。
	deps.Sources = func(context.Context) []httpapi.SourceStatus {
		return []httpapi.SourceStatus{{
			Platform: "ATCODER", Status: "stale", LastUpstreamAt: &upstream,
			CheckedAt: &checked, ConsecutiveEmpty: 3, LastError: &message,
		}}
	}
	adm := admHealthAdapter(deps)(context.Background())
	if adm.Status != "degraded" {
		t.Fatalf("admin status = %q, want degraded (源停更 = 显式降级)", adm.Status)
	}
	if len(adm.Sources) != 1 {
		t.Fatalf("admin sources = %+v, want one platform reading", adm.Sources)
	}
	source := adm.Sources[0]
	if source.Platform != "ATCODER" || source.Status != "stale" || source.ConsecutiveEmpty != 3 {
		t.Fatalf("admin source = %+v, want ATCODER/stale/3", source)
	}
	if source.LastUpstreamAt == nil || !source.LastUpstreamAt.Equal(upstream) ||
		source.CheckedAt == nil || !source.CheckedAt.Equal(checked) {
		t.Fatalf("admin source timestamps = %+v, want %v / %v", source, upstream, checked)
	}
	if source.LastError == nil || *source.LastError != message {
		t.Fatalf("admin source last_error = %v, want %q", source.LastError, message)
	}
}
