package oji

// 数据源新鲜度对组合根暴露的读口（08 §2.7-8）。
//
// cmd/server 与后台健康接口只读「存库状态」：探测由同步管线负责，接口路径上不打上游。
// 这里把域内类型换成组合根能看的扁平结构，避免 cmd/server 依赖 internal/oji/internal/**，
// 也让 httpapi 的响应类型只出现在组合根一处。

import (
	"context"
	"time"

	"jufe-algo/internal/oji/app"
)

// SourceHealthService is the freshness use case (built by sync_wiring.go).
type SourceHealthService = app.SourceHealthService

// SourceHealthReading is one platform's stored upstream freshness.
type SourceHealthReading struct {
	Platform         string
	Status           string
	LastUpstreamAt   *time.Time
	CheckedAt        *time.Time
	ConsecutiveEmpty int
	LastError        *string
}

// SourceHealthReadings reads every wired platform's stored state (never probes).
func SourceHealthReadings(ctx context.Context, service *SourceHealthService) ([]SourceHealthReading, error) {
	if service == nil {
		return nil, nil
	}
	snapshots, err := service.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SourceHealthReading, 0, len(snapshots))
	for _, snapshot := range snapshots {
		out = append(out, SourceHealthReading{
			Platform:         snapshot.Platform,
			Status:           string(snapshot.Status),
			LastUpstreamAt:   snapshot.LastUpstreamAt,
			CheckedAt:        snapshot.CheckedAt,
			ConsecutiveEmpty: snapshot.ConsecutiveEmpty,
			LastError:        snapshot.LastError,
		})
	}
	return out, nil
}
