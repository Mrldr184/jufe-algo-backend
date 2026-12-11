package repo

// last_success_at 口径（08 §2.11-8）：服务端 sync_states 与插件 plugin_sync_runs
// 记录的是同一事实（账号最后一次数据更新），绑定列表 / 任务页取两者较晚者；
// 两边都没成功过时保持 nil（页面隐藏，而不是显示 0 或兜底时间）。

import (
	"testing"
	"time"
)

func TestLatestInstantPicksThePluginWatermark(t *testing.T) {
	server := time.Date(2026, 12, 8, 4, 30, 0, 0, time.UTC)
	plugin := server.Add(2 * time.Hour)

	got := latestInstant(&server, &plugin)
	if got == nil || !got.Equal(plugin) {
		t.Fatalf("latestInstant(server, plugin) = %v，want 插件时间 %v（插件晚于服务端）", got, plugin)
	}
}

func TestLatestInstantTable(t *testing.T) {
	server := time.Date(2026, 12, 8, 4, 30, 0, 0, time.UTC)
	plugin := time.Date(2026, 12, 9, 4, 30, 0, 0, time.UTC)

	cases := []struct {
		name string
		a, b *time.Time
		want *time.Time
	}{
		{name: "both empty stays nil", a: nil, b: nil, want: nil},
		{name: "server only", a: &server, b: nil, want: &server},
		{name: "plugin only", a: nil, b: &plugin, want: &plugin},
		{name: "plugin later wins", a: &server, b: &plugin, want: &plugin},
		{name: "server later wins", a: &plugin, b: &server, want: &plugin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := latestInstant(tc.a, tc.b)
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("latestInstant() = %v，want nil（两边都没有成功记录）", got)
			case tc.want != nil && (got == nil || !got.Equal(*tc.want)):
				t.Fatalf("latestInstant() = %v，want %v", got, *tc.want)
			}
		})
	}
}

func TestSQLMaxInstantNormalizesAggregate(t *testing.T) {
	at := time.Date(2026, 12, 8, 4, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	got := sqlMaxInstant(at)
	if got == nil || !got.Equal(at) {
		t.Fatalf("sqlMaxInstant(time.Time) = %v，want %v", got, at)
	}
	if got.Location() != time.UTC {
		t.Fatalf("sqlMaxInstant location = %v，want time.UTC", got.Location())
	}
	if sqlMaxInstant(nil) != nil {
		t.Fatal("sqlMaxInstant(NULL) 必须是 nil（全站从未成功同步）")
	}
}
