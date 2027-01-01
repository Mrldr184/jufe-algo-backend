package domain_test

// 插件规则从规范重推（《数据从哪里来》；public.yaml）：digest 按规范字节布局独立
// 构造（字段 0x1f、record 0x1e、末尾不加、Unix 毫秒十进制），不复用生产函数。

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

func w3cSpecDigest(records []domain.PluginSyncRecordDigest) string {
	encoded := make([]string, 0, len(records))
	for _, record := range records {
		encoded = append(encoded, strings.Join([]string{
			record.ExternalSubmitID, record.ProblemKey, record.Verdict,
			strconv.FormatInt(record.SubmittedAt.UnixMilli(), 10),
		}, string(rune(0x1f))))
	}
	sum := sha256.Sum256([]byte(strings.Join(encoded, string(rune(0x1e)))))
	return hex.EncodeToString(sum[:])
}

func TestW3CDigestMatchesSpecByteLayout(t *testing.T) {
	t.Parallel()
	base := time.UnixMilli(1700000000123)
	cases := []struct {
		name    string
		records []domain.PluginSyncRecordDigest
	}{
		{name: "empty page"},
		{name: "one ascii record", records: []domain.PluginSyncRecordDigest{{
			ExternalSubmitID: "1001", ProblemKey: "P1001", Verdict: "AC", SubmittedAt: base,
		}}},
		{name: "two records", records: []domain.PluginSyncRecordDigest{
			{ExternalSubmitID: "1002", ProblemKey: "P1002", Verdict: "WA", SubmittedAt: base.Add(250 * time.Millisecond)},
			{ExternalSubmitID: "1001", ProblemKey: "洛谷-P1001", Verdict: "AC", SubmittedAt: base},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := w3cSpecDigest(tc.records)
			if got := domain.PluginSyncPageDigest(tc.records); got != want {
				t.Fatalf("digest = %s, want %s", got, want)
			}
			if len(want) != 64 || strings.ToLower(want) != want {
				t.Fatalf("digest 必须是 64 位小写 hex，got %q", want)
			}
		})
	}
}

func TestW3CDigestIsOrderSensitive(t *testing.T) {
	t.Parallel()
	base := time.UnixMilli(1700000000123)
	first := domain.PluginSyncRecordDigest{ExternalSubmitID: "1", ProblemKey: "P1", Verdict: "AC", SubmittedAt: base}
	second := domain.PluginSyncRecordDigest{ExternalSubmitID: "2", ProblemKey: "P2", Verdict: "WA", SubmittedAt: base.Add(time.Second)}
	if domain.PluginSyncPageDigest([]domain.PluginSyncRecordDigest{first, second}) ==
		domain.PluginSyncPageDigest([]domain.PluginSyncRecordDigest{second, first}) {
		t.Fatal("交换 record 顺序后 digest 仍相同")
	}
}

func TestW3CProtocolVersionFloor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		version int
		want    bool
	}{{-1, false}, {0, false}, {1, true}, {2, true}, {999, true}} {
		if got := domain.ProtocolOK(tc.version); got != tc.want {
			t.Fatalf("ProtocolOK(%d) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestW3CValidateRecordRequiredFields(t *testing.T) {
	t.Parallel()
	valid := domain.PluginSyncRecordDigest{
		ExternalSubmitID: "s1", ProblemKey: "P1", Verdict: "AC", SubmittedAt: time.UnixMilli(1700000000123),
	}
	if err := domain.ValidatePluginSyncRecord(valid); err != nil {
		t.Fatalf("完整记录被拒绝: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*domain.PluginSyncRecordDigest)
	}{
		{"empty external id", func(r *domain.PluginSyncRecordDigest) { r.ExternalSubmitID = "" }},
		{"blank external id", func(r *domain.PluginSyncRecordDigest) { r.ExternalSubmitID = "  " }},
		{"empty problem key", func(r *domain.PluginSyncRecordDigest) { r.ProblemKey = "" }},
		{"blank verdict", func(r *domain.PluginSyncRecordDigest) { r.Verdict = " " }},
		{"zero submitted time", func(r *domain.PluginSyncRecordDigest) { r.SubmittedAt = time.Time{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			record := valid
			tc.mutate(&record)
			if err := domain.ValidatePluginSyncRecord(record); !errors.Is(err, domain.ErrPluginSyncPageInvalid) {
				t.Fatalf("err = %v, want ErrPluginSyncPageInvalid", err)
			}
		})
	}
}

func TestW3CPlatformCapabilityAndLimits(t *testing.T) {
	t.Parallel()
	for platform, server := range map[string]bool{
		"CODEFORCES": true, "ATCODER": false, "NOWCODER": true, "LEETCODE": true, "LUOGU": false, "QOJ": false,
	} {
		if got := domain.ServerSyncEnabled(platform); got != server {
			t.Fatalf("ServerSyncEnabled(%s) = %v, want %v", platform, got, server)
		}
		wantMode := "PLUGIN"
		if server {
			wantMode = "SERVER"
		}
		if got := domain.SyncModeFor(platform); got != wantMode {
			t.Fatalf("SyncModeFor(%s) = %q, want %q", platform, got, wantMode)
		}
	}
	if err := domain.ValidatePlatform("HDU"); err == nil {
		t.Fatal("未知平台必须被 ValidatePlatform 拒绝")
	}
	if err := domain.ValidatePlatform("LUOGU"); err != nil {
		t.Fatalf("LUOGU 是合法平台: %v", err)
	}
	limits := map[string]domain.SyncLimits{
		"LUOGU":   {PerPage: 20, MaxPages: 500, MaxRecords: 10000},
		"qoj":     {PerPage: 100, MaxPages: 200, MaxRecords: 20000},
		"atcoder": {PerPage: 100, MaxPages: 2000, MaxRecords: 200000},
	}
	for platform, want := range limits {
		if got := domain.LimitsFor(platform); got != want {
			t.Fatalf("LimitsFor(%s) = %+v, want %+v", platform, got, want)
		}
	}
	for _, platform := range []string{"LUOGU", "QOJ", "ATCODER", "atcoder"} {
		if err := domain.ValidatePluginPlatform(platform); err != nil {
			t.Fatalf("ValidatePluginPlatform(%s) = %v", platform, err)
		}
	}
	for _, platform := range []string{"CODEFORCES", "NOWCODER", "LEETCODE"} {
		if err := domain.ValidatePluginPlatform(platform); err == nil {
			t.Fatalf("ValidatePluginPlatform(%s) = nil, want rejected", platform)
		}
	}
	for _, tc := range []struct {
		platform string
		perPage  int
		ok       bool
	}{
		{"LUOGU", 1, true}, {"LUOGU", 20, true}, {"LUOGU", 21, false}, {"LUOGU", 0, false},
		{"QOJ", 100, true}, {"QOJ", 101, false}, {"ATCODER", 100, true}, {"ATCODER", 101, false}, {"ATCODER", 0, false},
	} {
		if err := domain.ValidatePerPage(tc.platform, tc.perPage); (err == nil) != tc.ok {
			t.Fatalf("ValidatePerPage(%s,%d) err = %v, want ok=%v", tc.platform, tc.perPage, err, tc.ok)
		}
	}
}

func TestW3CUsernameBounds(t *testing.T) {
	t.Parallel()
	for _, username := range []string{"a", strings.Repeat("a", 64), "  padded  "} {
		if err := domain.ValidateUsername("ATCODER", username); err != nil {
			t.Fatalf("ValidateUsername(%q) = %v, want nil", username, err)
		}
	}
	for _, username := range []string{"", "   ", strings.Repeat("a", 65)} {
		if err := domain.ValidateUsername("CODEFORCES", username); err == nil {
			t.Fatalf("ValidateUsername(%q) 应拒绝", username)
		}
	}
}
