package studentid_test

// S 组 — 学号规则（Lead 权威口径 + internal/studentid 共享纯包）。
//
// 规范来源：Lead 2026-12-08 裁决（旧 v1 app/user/internal/service/student_no.go 与
// 负责人测试向量核实）：
//   7 位  = 0 + 入学年份后两位 + 学号后 4 位       ^0[0-9]{6}$            例 0256853
//   10 位 = 22 + 入学年份后两位 + 0 + 学号后 4 位  ^220[0-9]{2}0[0-9]{4}$ 例 2202506853
//   to10(s7) = "22" + s7[0:3] + "0" + s7[3:7]
//   to7(s10) = s10[2:5] + s10[6:10]
//   清洗：首尾空白（含全角空格 U+3000）、Excel 前缀单引号、全角数字→半角
//
// 该包是「共享纯包」（零 IO、不 import 任何域），IAM 与 ORG 共用，因此这组测试是
// 两条入口一致性的地基；入口级一致性见 test/studentid/entry_consistency_test.go（L3）。

import (
	"testing"

	"jufe-algo/internal/studentid"
)

func mustNormalize(t *testing.T, raw string) string {
	t.Helper()
	got, err := studentid.Normalize(raw)
	if err != nil {
		t.Fatalf("Normalize(%q) returned error: %v", raw, err)
	}
	return got
}

// TestS01To10Formula 覆盖 to10 公式（S-01）。
func TestS01To10Formula(t *testing.T) {
	cases := map[string]string{
		"0256853": "2202506853", // Lead 给的样例
		"0987654": "2209807654", // 换一组，确保不是硬编码特例（7 位仍以 0 开头）
		"0000000": "2200000000", // 全零边界
		"0999999": "2209909999", // 上限：22 + 0 + 99 + 0 + 9999
	}
	for in, want := range cases {
		if got := mustNormalize(t, in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	// 10 位输入必须原样返回，不得被当成 7 位再次推导。
	if got := mustNormalize(t, "2202506853"); got != "2202506853" {
		t.Errorf("10-digit input changed to %q", got)
	}
}

// TestS02To7Formula 覆盖 to7 公式与往返幂等（S-02）。
func TestS02To7Formula(t *testing.T) {
	cases := map[string]string{
		"2202506853": "0256853",
		"2209807654": "0987654",
		"2200000000": "0000000",
	}
	for in, want := range cases {
		got, err := studentid.StudentID7(in)
		if err != nil {
			t.Fatalf("StudentID7(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("StudentID7(%q) = %q, want %q", in, got, want)
		}
		// 往返：7 -> 10 -> 7 必须回到原点。
		if back := mustNormalize(t, got); back != in {
			t.Errorf("round trip 7->10 of %q = %q, want %q", got, back, in)
		}
	}
	// 反向：10 -> 7 -> 10。
	for in := range cases {
		seven, err := studentid.StudentID7(in)
		if err != nil {
			t.Fatalf("StudentID7(%q): %v", in, err)
		}
		if ten := mustNormalize(t, seven); ten != in {
			t.Errorf("round trip 10->7->10 of %q = %q, want %q", in, ten, in)
		}
	}
}

// TestS03SevenDigitValidation 覆盖 ^0[0-9]{6}$（S-03）：不以 0 开头必须拒绝。
func TestS03SevenDigitValidation(t *testing.T) {
	if _, err := studentid.Normalize("1256853"); err == nil {
		t.Fatalf("7-digit id not starting with 0 must be rejected (Lead 规则)")
	}
	bad := []string{"02568a3", "025685", "02568530", "", "   ", "'"}
	for _, in := range bad {
		if _, err := studentid.Normalize(in); err == nil {
			t.Errorf("Normalize(%q) must fail", in)
		}
	}
}

// TestS04CanonicalValidation 覆盖 ^220[0-9]{2}0[0-9]{4}$（S-04）。
func TestS04CanonicalValidation(t *testing.T) {
	valid := []string{"2202506853", "2200000000", "2202500001"}
	for _, in := range valid {
		if err := studentid.ValidateCanonical(in); err != nil {
			t.Errorf("ValidateCanonical(%q) = %v, want nil", in, err)
		}
	}
	invalid := map[string]string{
		"2302506853":  "前缀不是 220",
		"2202516853":  "第 6 位不是 0",
		"220251685":   "长度 9",
		"22025168531": "长度 11",
		"22025a6853":  "含字母",
	}
	for in, why := range invalid {
		if err := studentid.ValidateCanonical(in); err == nil {
			t.Errorf("ValidateCanonical(%q) must fail (%s)", in, why)
		}
	}
}

// TestS05WhitespaceCleaning 覆盖首尾空白清洗（S-05），含全角空格。
func TestS05WhitespaceCleaning(t *testing.T) {
	if got := mustNormalize(t, "  0256853  "); got != "2202506853" {
		t.Errorf("ASCII spaces not trimmed: %q", got)
	}
	if got := mustNormalize(t, "　0256853　"); got != "2202506853" {
		t.Errorf("full-width spaces (U+3000) not trimmed: %q", got)
	}
	// 内部空白不是「首尾空白」：必须拒绝，而不是静默删除后归一。
	if _, err := studentid.Normalize("025 6853"); err == nil {
		t.Fatalf("internal whitespace must be rejected, not silently removed")
	}
	if _, err := studentid.Normalize(" 　 "); err == nil {
		t.Fatalf("whitespace-only input must be rejected")
	}
}

// TestS06ExcelApostrophe 覆盖 Excel 文本前缀单引号（S-06）。
func TestS06ExcelApostrophe(t *testing.T) {
	cases := []string{"'0256853", "' 0256853", "'2202506853"}
	for _, in := range cases {
		if got := mustNormalize(t, in); got != "2202506853" {
			t.Errorf("Normalize(%q) = %q, want 2202506853", in, got)
		}
	}
	// 内部单引号不是文本前缀，必须拒绝。
	if _, err := studentid.Normalize("025'6853"); err == nil {
		t.Fatalf("internal apostrophe must be rejected")
	}
	// 多个前导单引号：实测口径（实现只去一个前缀引号）。
	// 期望：第二个引号把剩余内容变成非数字 -> 拒绝；若实现接受则说明它循环去引号。
	got, err := studentid.Normalize("''0256853")
	t.Logf("multiple leading apostrophes: result=%q err=%v (recorded as measured, per Lead: do not预设)", got, err)
	if err == nil && got != "2202506853" {
		t.Fatalf("if accepted, %q must normalize to 2202506853, got %q", "''0256853", got)
	}
}

// TestS07FullWidthDigits 覆盖全角数字→半角（S-07）。
func TestS07FullWidthDigits(t *testing.T) {
	if got := mustNormalize(t, "０２５６８５３"); got != "2202506853" {
		t.Errorf("full-width 7-digit id not cleaned: %q", got)
	}
	if got := mustNormalize(t, "２２０２５０６８５３"); got != "2202506853" {
		t.Errorf("full-width 10-digit id not cleaned: %q", got)
	}
	// 全角混半角：清洗后应通过（记录实测口径）。
	mixed, err := studentid.Normalize("０256853")
	t.Logf("mixed width input: result=%q err=%v (recorded as measured)", mixed, err)
	if err == nil && mixed != "2202506853" {
		t.Errorf("mixed-width id normalized to %q, want 2202506853", mixed)
	}
	// 全角字母不能被当作数字。
	if _, err := studentid.Normalize("０２５６８５Ａ"); err == nil {
		t.Fatalf("full-width letter must be rejected")
	}
}

// TestS08NormalizeIsIdempotent 覆盖幂等与「不猜缺失数字」。
func TestS08NormalizeIsIdempotent(t *testing.T) {
	first := mustNormalize(t, "  '０２５６８５３ ")
	if second := mustNormalize(t, first); second != first {
		t.Fatalf("Normalize is not idempotent: %q -> %q", first, second)
	}
	// 6 位输入不得被补零成 7 位（清洗不猜数字）。
	if _, err := studentid.Normalize("256853"); err == nil {
		t.Fatalf("6-digit input must be rejected, not padded")
	}
}
