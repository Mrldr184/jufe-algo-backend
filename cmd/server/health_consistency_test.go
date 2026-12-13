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
	"errors"
	"net/http"
	"testing"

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
