package model

// 文化板块 PostgreSQL 数组类型读写单测：TEXT[]（标签）与 BIGINT[]（荣誉成员）。
// 不依赖 DB：直接验证 driver.Valuer / sql.Scanner 的序列化与反序列化。

import (
	"testing"
)

func TestStringArrayValue(t *testing.T) {
	tests := []struct {
		name  string
		input StringArray
		want  string
	}{
		{name: "nil 空数组", input: nil, want: "{}"},
		{name: "空数组", input: StringArray{}, want: "{}"},
		{name: "普通标签", input: StringArray{"算法", "训练"}, want: `{"算法","训练"}`},
		{name: "含逗号", input: StringArray{"a,b", "c"}, want: `{"a,b","c"}`},
		{name: "含双引号", input: StringArray{`a"b`}, want: `{"a\"b"}`},
		{name: "含反斜杠", input: StringArray{`a\b`}, want: `{"a\\b"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := tt.input.Value()
			if err != nil {
				t.Fatalf("Value() error: %v", err)
			}
			if value != tt.want {
				t.Fatalf("Value() = %v, want %q", value, tt.want)
			}
		})
	}
}

func TestStringArrayScan(t *testing.T) {
	tests := []struct {
		name string
		src  any
		want StringArray
	}{
		{name: "nil", src: nil, want: nil},
		{name: "空数组字符串", src: "{}", want: StringArray{}},
		{name: "byte 普通标签", src: []byte(`{"算法","训练"}`), want: StringArray{"算法", "训练"}},
		{name: "字符串含逗号", src: `{"a,b","c"}`, want: StringArray{"a,b", "c"}},
		{name: "带转义引号", src: `{"a\"b"}`, want: StringArray{`a"b`}},
		{name: "带转义反斜杠", src: `{"a\\b"}`, want: StringArray{`a\b`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got StringArray
			if err := got.Scan(tt.src); err != nil {
				t.Fatalf("Scan() error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Scan() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("Scan()[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestStringArrayScanInvalid(t *testing.T) {
	for _, src := range []any{123, "{unclosed", "not-array"} {
		var got StringArray
		if err := got.Scan(src); err == nil {
			t.Errorf("Scan(%v) 应返回错误", src)
		}
	}
	if err := (&StringArray{}).Scan([]byte(`{}`)); err != nil {
		t.Errorf("空数组扫描失败: %v", err)
	}
}

func TestInt64ArrayValue(t *testing.T) {
	tests := []struct {
		name  string
		input Int64Array
		want  string
	}{
		{name: "nil", input: nil, want: "{}"},
		{name: "单个", input: Int64Array{1}, want: "{1}"},
		{name: "多个", input: Int64Array{3, 1, 2}, want: "{3,1,2}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := tt.input.Value()
			if err != nil {
				t.Fatalf("Value() error: %v", err)
			}
			if value != tt.want {
				t.Fatalf("Value() = %v, want %q", value, tt.want)
			}
		})
	}
}

func TestInt64ArrayScan(t *testing.T) {
	tests := []struct {
		name string
		src  any
		want Int64Array
	}{
		{name: "nil", src: nil, want: nil},
		{name: "空数组", src: "{}", want: Int64Array{}},
		{name: "普通", src: []byte("{3,1,2}"), want: Int64Array{3, 1, 2}},
		{name: "带空格", src: "{ 3 , 1 }", want: Int64Array{3, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Int64Array
			if err := got.Scan(tt.src); err != nil {
				t.Fatalf("Scan() error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Scan() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("Scan()[%d] = %d, want %d", i, got[i], tt.want[i])
				}
			}
		})
	}
	var got Int64Array
	if err := got.Scan("{1,abc}"); err == nil {
		t.Error("非法整数元素应返回错误")
	}
}
