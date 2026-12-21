package domain_test

// W3 独立测试（第二段）· 插件规则从规范重推（《数据从哪里来》；public.yaml）。
//
// 这些用例不复制实现里的断言向量：digest 的期望值由本文件按 I-166 的字节布局
// 独立构造（字段 0x1f、record 0x1e、末尾不加、Unix 毫秒十进制），因此实现里
// 把分隔符改成空串/逗号、改用 Unix 秒、多写尾分隔符都会红。
//
// PR 档可跑：纯函数，无 DSN。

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

// w3cSpecDigest 按 I-166 的字面布局重建摘要，刻意不复用生产函数。
func w3cSpecDigest(records []domain.PluginSyncRecordDigest) string {
	encoded := make([]string, 0, len(records))
	for _, record := range records {
		encoded = append(encoded, strings.Join([]string{
			record.ExternalSubmitID,
			record.ProblemKey,
			record.Verdict,
			strconv.FormatInt(record.SubmittedAt.UnixMilli(), 10),
		}, string(rune(0x1f))))
	}
	sum := sha256.Sum256([]byte(strings.Join(encoded, string(rune(0x1e)))))
	return hex.EncodeToString(sum[:])
}

// TestW3CDigestMatchesSpecByteLayout（I-166；《数据从哪里来》）
// 改坏分隔符/时间单位/末尾分隔符/记录顺序不敏感都会红。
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
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := w3cSpecDigest(tc.records)
			if got := domain.PluginSyncPageDigest(tc.records); got != want {
				t.Fatalf("digest = %s，按 0x1f/0x1e 布局独立计算应为 %s", got, want)
			}
			if len(want) != 64 || strings.ToLower(want) != want {
				t.Fatalf("digest 必须是 64 位小写 hex，got %q", want)
			}
		})
	}
}

// TestW3CDigestIsOrderSensitive（I-166）
// record 顺序是摘要语义的一部分；实现若为“稳定”而排序/去重，此用例会红。
func TestW3CDigestIsOrderSensitive(t *testing.T) {
	t.Parallel()
	base := time.UnixMilli(1700000000123)
	first := domain.PluginSyncRecordDigest{ExternalSubmitID: "1", ProblemKey: "P1", Verdict: "AC", SubmittedAt: base}
	second := domain.PluginSyncRecordDigest{ExternalSubmitID: "2", ProblemKey: "P2", Verdict: "WA", SubmittedAt: base.Add(time.Second)}
	forward := domain.PluginSyncPageDigest([]domain.PluginSyncRecordDigest{first, second})
	reverse := domain.PluginSyncPageDigest([]domain.PluginSyncRecordDigest{second, first})
	if forward == reverse {
		t.Fatal("交换 record 顺序后 digest 仍相同：摘要丢失了页内顺序语义")
	}
}

// TestW3CProtocolVersionFloor（《数据从哪里来》；public.yaml PluginProtocolVersion minimum 1）
// cmd/server 的闸门用 ProtocolOK 判定“低于最低版本”；把最低版本改成 0 会红。
func TestW3CProtocolVersionFloor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		version int
		want    bool
	}{
		{-1, false}, {0, false}, {1, true}, {2, true}, {999, true},
	}
	for _, tc := range cases {
		if got := domain.ProtocolOK(tc.version); got != tc.want {
			t.Fatalf("ProtocolOK(%d) = %v，want %v（最低版本 1）", tc.version, got, tc.want)
		}
	}
}

// TestW3CValidateRecordRequiredFields（《数据从哪里来》；public.yaml PluginSyncRecord.required）
// digest 只覆盖四个必填字段；任一缺失/空白/零时间都必须整页拒绝。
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
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			record := valid
			tc.mutate(&record)
			if err := domain.ValidatePluginSyncRecord(record); !errors.Is(err, domain.ErrPluginSyncPageInvalid) {
				t.Fatalf("err = %v，want ErrPluginSyncPageInvalid（400/422 的域内来源）", err)
			}
		})
	}
}

// TestW3CPlatformCapabilityAndLimits（《用户与登录》；《数据从哪里来》；《数据长什么样》 CHECK）
// 平台事实：CF/NC/LC 服务端抓；洛谷/QOJ/AtCoder 仅插件；上限按平台硬编码。
func TestW3CPlatformCapabilityAndLimits(t *testing.T) {
	t.Parallel()
	serverSync := map[string]bool{
		"CODEFORCES": true, "ATCODER": false, "NOWCODER": true, "LEETCODE": true,
		"LUOGU": false, "QOJ": false,
	}
	for platform, want := range serverSync {
		if got := domain.ServerSyncEnabled(platform); got != want {
			t.Fatalf("ServerSyncEnabled(%s) = %v，want %v（《用户与登录》）", platform, got, want)
		}
		wantMode := "PLUGIN"
		if want {
			wantMode = "SERVER"
		}
		if got := domain.SyncModeFor(platform); got != wantMode {
			t.Fatalf("SyncModeFor(%s) = %q，want %q", platform, got, wantMode)
		}
	}
	if err := domain.ValidatePlatform("HDU"); err == nil {
		t.Fatal("未知平台必须被 ValidatePlatform 拒绝（不能等到 DB CHECK 才 500）")
	}
	if err := domain.ValidatePlatform("LUOGU"); err != nil {
		t.Fatalf("LUOGU 是合法平台: %v", err)
	}

	luogu := domain.LimitsFor("LUOGU")
	if luogu != (domain.SyncLimits{PerPage: 20, MaxPages: 500, MaxRecords: 10000}) {
		t.Fatalf("LUOGU limits = %+v，want 20/500/10000（《数据从哪里来》）", luogu)
	}
	qoj := domain.LimitsFor("qoj")
	if qoj != (domain.SyncLimits{PerPage: 100, MaxPages: 200, MaxRecords: 20000}) {
		t.Fatalf("QOJ limits = %+v，want 100/200/20000（大小写不敏感）", qoj)
	}
	atcoder := domain.LimitsFor("atcoder")
	if atcoder != (domain.SyncLimits{PerPage: 100, MaxPages: 2000, MaxRecords: 200000}) {
		t.Fatalf("ATCODER limits = %+v，want 100/2000/200000（大小写不敏感）", atcoder)
	}
	for _, platform := range []string{"LUOGU", "QOJ", "ATCODER", "atcoder"} {
		if err := domain.ValidatePluginPlatform(platform); err != nil {
			t.Fatalf("ValidatePluginPlatform(%s) = %v，want nil", platform, err)
		}
	}
	for _, platform := range []string{"CODEFORCES", "NOWCODER", "LEETCODE"} {
		if err := domain.ValidatePluginPlatform(platform); err == nil {
			t.Fatalf("ValidatePluginPlatform(%s) = nil，want rejected（非插件平台）", platform)
		}
	}
	cases := []struct {
		platform string
		perPage  int
		ok       bool
	}{
		{"LUOGU", 1, true}, {"LUOGU", 20, true}, {"LUOGU", 21, false}, {"LUOGU", 0, false},
		{"QOJ", 100, true}, {"QOJ", 101, false},
		{"ATCODER", 100, true}, {"ATCODER", 101, false}, {"ATCODER", 0, false},
	}
	for _, tc := range cases {
		err := domain.ValidatePerPage(tc.platform, tc.perPage)
		if (err == nil) != tc.ok {
			t.Fatalf("ValidatePerPage(%s,%d) err = %v，want ok=%v", tc.platform, tc.perPage, err, tc.ok)
		}
	}
}

// TestW3CUsernameBounds（《用户与登录》；public.yaml OJAccountCreateRequest maxLength 64）
func TestW3CUsernameBounds(t *testing.T) {
	t.Parallel()
	// NOWCODER 走数字 ID 规则（TestNowCoderUsernameRules），这里锁其它平台的 1..64。
	for _, username := range []string{"a", strings.Repeat("a", 64), "  padded  "} {
		if err := domain.ValidateUsername("ATCODER", username); err != nil {
			t.Fatalf("ValidateUsername(%q) = %v，want nil", username, err)
		}
	}
	for _, username := range []string{"", "   ", strings.Repeat("a", 65)} {
		if err := domain.ValidateUsername("CODEFORCES", username); err == nil {
			t.Fatalf("ValidateUsername(%q) 应拒绝（1..64）", username)
		}
	}
}
