package service

// safeCSVCell 增强单测（03 §4.8 全部用例）：前导空白不能绕过公式注入防护，正常内容不误伤。

import "testing"

// TestSafeCSVCellEnhanced 覆盖 03 §4.8 新增的前导空白绕过用例；基础用例见 task_stats_unit_test.go。
func TestSafeCSVCellEnhanced(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"等号", "=1+1", "'=1+1"},
		{"加号", "+1", "'+1"},
		{"减号", "-1", "'-1"},
		{"at 号", "@SUM(A1)", "'@SUM(A1)"},
		{"前导空格绕过", " =1+1", "' =1+1"},
		{"前导 Tab 绕过", "\t=cmd|' /C calc'!A0", "'\t=cmd|' /C calc'!A0"},
		{"前导 CRLF 绕过", "\r\n=1+1", "'\r\n=1+1"},
		{"反斜杠不处理", "\\=x", "\\=x"},
		{"空串", "", ""},
		{"纯空白", "   ", "   "},
		{"中文题名", "两数之和", "两数之和"},
		{"正常 URL", "https://codeforces.com/problemset/problem/1850/A", "https://codeforces.com/problemset/problem/1850/A"},
		{"题号 P1001 不误伤", "P1001", "P1001"},
		{"题号 1679-B 不误伤", "1679-B", "1679-B"},
		{"中间等号不处理", "a=b", "a=b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := safeCSVCell(tt.input); got != tt.want {
				t.Fatalf("safeCSVCell(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
