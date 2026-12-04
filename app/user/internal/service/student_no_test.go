package service

import "testing"

// TestStudentNoConversion 覆盖负责人给定的两组测试向量（真实样例 + 年份位变化构造样例）。
func TestStudentNoConversion(t *testing.T) {
	s10, err := ToStudentID10("0256853")
	if err != nil || s10 != "2202506853" {
		t.Fatalf("ToStudentID10(0256853) = (%q, %v), want 2202506853", s10, err)
	}
	s7, err := ToStudentID7("2202506853")
	if err != nil || s7 != "0256853" {
		t.Fatalf("ToStudentID7(2202506853) = (%q, %v), want 0256853", s7, err)
	}
	s10, err = ToStudentID10("0246853")
	if err != nil || s10 != "2202406853" {
		t.Fatalf("ToStudentID10(0246853) = (%q, %v), want 2202406853", s10, err)
	}
	s7, err = ToStudentID7("2202406853")
	if err != nil || s7 != "0246853" {
		t.Fatalf("ToStudentID7(2202406853) = (%q, %v), want 0246853", s7, err)
	}
}

func TestNormalizeStudentNo(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want7   string
		want10  string
		wantErr bool
	}{
		{name: "7 位标准", input: "0256853", want7: "0256853", want10: "2202506853"},
		{name: "10 位标准", input: "2202506853", want7: "0256853", want10: "2202506853"},
		{name: "去首尾空白", input: " 0256853 ", want7: "0256853", want10: "2202506853"},
		{name: "Excel 文本前缀单引号", input: "'0256853", want7: "0256853", want10: "2202506853"},
		{name: "全角数字", input: "０２５６８５３", want7: "0256853", want10: "2202506853"},
		{name: "空串", input: "  ", wantErr: true},
		{name: "7 位不以 0 开头", input: "1256853", wantErr: true},
		{name: "长度 8", input: "02568530", wantErr: true},
		{name: "10 位前缀非 22", input: "2302506853", wantErr: true},
		{name: "10 位第 6 位非 0", input: "2202516853", wantErr: true},
		{name: "含字母", input: "02568a3", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeStudentNo(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeStudentNo(%q) 应返回错误，实际 = %+v", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeStudentNo(%q) 返回错误: %v", tt.input, err)
			}
			if got.ID7 != tt.want7 || got.ID10 != tt.want10 {
				t.Fatalf("NormalizeStudentNo(%q) = %+v, want {ID7:%s ID10:%s}", tt.input, got, tt.want7, tt.want10)
			}
			// 双向换算必须自洽：7→10→7 与 10→7→10 都要回到原值。
			if back10, convErr := ToStudentID10(got.ID7); convErr != nil || back10 != got.ID10 {
				t.Fatalf("ToStudentID10(%s) = (%s, %v), want %s", got.ID7, back10, convErr, got.ID10)
			}
			if back7, convErr := ToStudentID7(got.ID10); convErr != nil || back7 != got.ID7 {
				t.Fatalf("ToStudentID7(%s) = (%s, %v), want %s", got.ID10, back7, convErr, got.ID7)
			}
		})
	}
}
