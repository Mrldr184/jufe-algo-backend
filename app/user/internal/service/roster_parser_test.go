package service

// 名单解析单测（v1：无学期列、单学号归一 10 位、source_row 保留原始单元格、错误带文件+行号）。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"jufe-algo/app/user/internal/data/model"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// buildXLSXBytes 构造内存 xlsx（只含一个 sheet）用于解析测试。
func buildXLSXBytes(t *testing.T, rows [][]any) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	sheet := f.GetSheetName(0)
	for rowIdx, row := range rows {
		for colIdx, value := range row {
			cell, err := excelize.CoordinatesToCellName(colIdx+1, rowIdx+1)
			if err != nil {
				t.Fatalf("CoordinatesToCellName: %v", err)
			}
			if err := f.SetCellValue(sheet, cell, value); err != nil {
				t.Fatalf("SetCellValue: %v", err)
			}
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatalf("WriteToBuffer: %v", err)
	}
	return buf.Bytes()
}

func TestParseRosterFileAdminCSV(t *testing.T) {
	content := []byte("学号,姓名,学院,专业,行政班级,备注\n0256853,张三,计算机学院,软件工程,软件工程231班,走读\n2202406853,李四,计算机学院,软件工程,软件工程231班,\n")
	rows, err := parseRosterFile(content, "roster.csv", model.RosterKindAdmin)
	if err != nil {
		t.Fatalf("parseRosterFile: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	// 7 位输入归一成 10 位单列值，7 位由单列派生（供展示/审计）。
	if rows[0].StudentID != "2202506853" || rows[0].StudentID7 != "0256853" {
		t.Fatalf("第 1 行学号归一错误: %+v", rows[0])
	}
	if rows[1].StudentID != "2202406853" || rows[1].StudentID7 != "0246853" {
		t.Fatalf("第 2 行学号归一错误: %+v", rows[1])
	}
	if rows[0].ClassName != "软件工程231班" || rows[0].College != "计算机学院" || rows[0].RowNo != 2 {
		t.Fatalf("班级/学院/行号解析错误: %+v", rows[0])
	}
	// source_row 必须保留原始单元格（表头 → 值，含未使用的备注列与未归一的 7 位原值）。
	var source map[string]string
	if err := json.Unmarshal(rows[0].SourceRow, &source); err != nil {
		t.Fatalf("source_row 不是合法 JSON: %v (%s)", err, string(rows[0].SourceRow))
	}
	if source["学号"] != "0256853" || source["姓名"] != "张三" || source["备注"] != "走读" {
		t.Fatalf("source_row = %+v, 期望保留原始单元格", source)
	}
}

func TestParseRosterFileCSVWithBOMAndGBK(t *testing.T) {
	utf8Content := "学号,姓名,学院,专业,行政班级\n0256853,张三,计算机学院,软件工程,软件工程231班\n"
	// UTF-8 BOM
	bomContent := append([]byte{0xEF, 0xBB, 0xBF}, []byte(utf8Content)...)
	if rows, err := parseRosterFile(bomContent, "roster.csv", model.RosterKindAdmin); err != nil || len(rows) != 1 {
		t.Fatalf("BOM CSV 解析失败: rows=%d err=%v", len(rows), err)
	}
	// GBK（教务系统常见导出编码）
	gbkContent, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(utf8Content))
	if err != nil {
		t.Fatalf("GBK 编码失败: %v", err)
	}
	rows, err := parseRosterFile(gbkContent, "roster.csv", model.RosterKindAdmin)
	if err != nil || len(rows) != 1 {
		t.Fatalf("GBK CSV 解析失败: rows=%d err=%v", len(rows), err)
	}
	if rows[0].Name != "张三" || rows[0].StudentID != "2202506853" {
		t.Fatalf("GBK 解析结果错误: %+v", rows[0])
	}
}

func TestParseRosterFileXLSXNumericStudentNo(t *testing.T) {
	content := buildXLSXBytes(t, [][]any{
		{"学号", "姓名", "学院", "专业", "行政班级"},
		{256853, "张三", "计算机学院", "软件工程", "软件工程231班"},
		{int64(2202506853), "李四", "计算机学院", "软件工程", "软件工程231班"},
		{"2.202506853E+09", "王五", "计算机学院", "软件工程", "软件工程231班"},
	})
	rows, err := parseRosterFile(content, "roster.xlsx", model.RosterKindAdmin)
	if err != nil {
		t.Fatalf("xlsx 解析失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	for i := range rows {
		if rows[i].StudentID != "2202506853" {
			t.Fatalf("第 %d 行学号 = %q, want 2202506853（数值/科学计数法都要还原前导 0）", i+1, rows[i].StudentID)
		}
		if rows[i].StudentID7 != "0256853" {
			t.Fatalf("第 %d 行派生 7 位学号 = %q, want 0256853", i+1, rows[i].StudentID7)
		}
	}
}

func TestParseRosterFileElectiveNameOnly(t *testing.T) {
	content := []byte("学号,姓名,选班班名称\n,张三,算法竞赛1班\n0256853,李四,算法竞赛2班\n")
	rows, err := parseRosterFile(content, "elective.csv", model.RosterKindElective)
	if err != nil {
		t.Fatalf("选班名单解析失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	// 姓名-only 行在解析层保持空学号，由 service 在「最近 committed 行政班条目」里唯一姓名匹配后补全。
	if rows[0].StudentID != "" || rows[0].Name != "张三" {
		t.Fatalf("姓名-only 行解析错误: %+v", rows[0])
	}
	if rows[1].StudentID != "2202506853" {
		t.Fatalf("选班名单学号归一错误: %+v", rows[1])
	}
}

func TestParseRosterFileRejectsAbnormalRows(t *testing.T) {
	tests := []struct {
		name           string
		content        string
		kind           string
		wantMsg        string
		wantFileAndRow bool
	}{
		{
			name:    "缺姓名列",
			content: "学号,行政班级\n0256853,软件工程231班\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "姓名",
		},
		{
			name:           "行政班缺学号值",
			content:        "学号,姓名,行政班级\n,张三,软件工程231班\n",
			kind:           model.RosterKindAdmin,
			wantMsg:        "学号不能为空",
			wantFileAndRow: true,
		},
		{
			name:           "学号格式非法",
			content:        "学号,姓名,行政班级\n12345,张三,软件工程231班\n",
			kind:           model.RosterKindAdmin,
			wantMsg:        "学号应为 7 位或 10 位",
			wantFileAndRow: true,
		},
		{
			name:    "缺班级列",
			content: "学号,姓名\n0256853,张三\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "行政班级",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseRosterFile([]byte(tt.content), "roster.csv", tt.kind)
			if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("err = %v, want 包含 %q", err, tt.wantMsg)
			}
			if tt.wantFileAndRow {
				if !strings.Contains(err.Error(), "文件 roster.csv 第 2 行") {
					t.Fatalf("err = %v, want 带「文件 + 行号」定位", err)
				}
			}
		})
	}
}

func TestParseRosterFileFileSizeLimit(t *testing.T) {
	big := bytes.Repeat([]byte("a"), rosterMaxFileBytes+1)
	if _, err := parseRosterFile(big, "roster.csv", model.RosterKindAdmin); err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("超限文件应被拒绝, err=%v", err)
	}
}

func TestParseRosterFileRowLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("学号,姓名,行政班级\n")
	for i := 0; i < rosterMaxRows+1; i++ {
		b.WriteString(fmt.Sprintf("025%04d,学生%d,软件工程231班\n", i, i))
	}
	if _, err := parseRosterFile([]byte(b.String()), "roster.csv", model.RosterKindAdmin); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("超行数文件应被拒绝, err=%v", err)
	}
}

func TestRosterDuplicateRows(t *testing.T) {
	rows := []rosterRawRow{
		{RowNo: 2, StudentID: "2202506853"},
		{RowNo: 3, StudentID: "2202406853"},
		{RowNo: 4, StudentID: "2202506853"},
	}
	got := rosterDuplicateRows(rows)
	if len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("duplicate rows = %v, want [2 4]", got)
	}
}

func TestNormalizeNumericStudentNoCell(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "0256853", want: "0256853"},
		{in: "2202506853", want: "2202506853"},
		{in: "256853", want: "0256853"},
		{in: "2.202506853E+09", want: "2202506853"},
		{in: "2202506853.0", want: "2202506853"},
		{in: "abc", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := normalizeNumericStudentNoCell(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Fatalf("normalizeNumericStudentNoCell(%q) 应返回错误, got %q", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeNumericStudentNoCell(%q) = (%q, %v), want %q", tt.in, got, err, tt.want)
		}
	}
}
