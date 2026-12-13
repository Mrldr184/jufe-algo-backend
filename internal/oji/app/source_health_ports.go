package app

// 数据源新鲜度的端口（08 §2.7-8）。
//
// 三层各自窄：探测（网络，fetcher 实现）→ 规则（internal/domain 纯函数）→ 状态落库
// （本域 repo）。app 只做编排：节流、翻译错误、比较状态、写库、日志。

import (
	"context"
	"sort"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

// SourceProbe 读一个平台「全站最新数据」的匿名窗口（AtCoder 走 kenkoooo 镜像的 v3/from）。
//
// 返回窗口内最新的上游数据时间与行数：Newest 零值 + Rows 0 = 窗口为空（上游没有新数据）。
// 实现必须是纯 HTTP 读取：不开数据库、不写状态、不被用户名/绑定影响（全局窗口）。
type SourceProbe interface {
	Platform() string
	ProbeNewestSince(ctx context.Context, since time.Time) (newest time.Time, rows int, err error)
}

// SourceProbeRegistry maps the stored platform code ("ATCODER") onto its freshness probe.
// 没有接线的平台不在表里：那不是接线错误，状态保持 unknown（08 §2.7-8）。
type SourceProbeRegistry map[string]SourceProbe

// NewSourceProbeRegistry indexes probes by upper-cased platform code.
func NewSourceProbeRegistry(probes ...SourceProbe) SourceProbeRegistry {
	registry := make(SourceProbeRegistry, len(probes))
	for _, probe := range probes {
		if probe == nil {
			continue
		}
		registry[strings.ToUpper(strings.TrimSpace(probe.Platform()))] = probe
	}
	return registry
}

// Lookup returns the probe for one stored platform code.
func (r SourceProbeRegistry) Lookup(platform string) (SourceProbe, bool) {
	probe, ok := r[strings.ToUpper(strings.TrimSpace(platform))]
	return probe, ok
}

// Platforms returns the wired platform codes in a stable order (admin health export).
func (r SourceProbeRegistry) Platforms() []string {
	out := make([]string, 0, len(r))
	for platform := range r {
		out = append(out, platform)
	}
	sort.Strings(out)
	return out
}

// SourceHealthStore is the oj.source_health persistence port (tx-aware via ctx).
type SourceHealthStore interface {
	// GetSourceHealth returns (row, true) or (zero, false) when the platform was never probed.
	GetSourceHealth(ctx context.Context, platform string) (domain.SourceHealth, bool, error)
	// UpsertSourceHealth writes the absolute state of one platform.
	UpsertSourceHealth(ctx context.Context, state domain.SourceHealth) error
	// ListSourceHealth returns every stored row (admin health read; never probes).
	ListSourceHealth(ctx context.Context) ([]domain.SourceHealth, error)
}

// SourceHealthGate is the narrow seam the sync pipeline uses：抓取前问一句「上游还在更新吗」，
// 周期扫描里再把每个接线平台推一轮（08 §2.7-8）。
//
// 两个方法都按 ProbeInterval 节流：一个平台每小时内最多一次上游请求，
// 作业数/用户数与扫描频率都不放大外部请求。
type SourceHealthGate interface {
	Check(ctx context.Context, platform string) (domain.SourceHealth, error)
	// Refresh probes every wired platform once per sweep,独立于任何作业与用户。
	Refresh(ctx context.Context) (SourceRefreshReport, error)
}
