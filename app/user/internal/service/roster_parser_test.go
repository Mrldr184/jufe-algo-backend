package service

import (
	"bytes"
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
	content := []byte("学号,姓名,学院,专业,行政班级,学期\n0256853,张三,计算机学院,软件工程,软件工程231班,2026-1\n2202406853,李四,计算机学院,软件工程,软件工程231班,2026-1\n")
	rows, err := parseRosterFile(content, "roster.csv", model.RosterKindAdmin, "2026-1")
	if err != nil {
		t.Fatalf("parseRosterFile: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].StudentID7 != "0256853" || rows[0].StudentID10 != "2202506853" {
		t.Fatalf("第 1 行学号归一错误: %+v", rows[0])
	}
	if rows[1].StudentID7 != "0246853" || rows[1].StudentID10 != "2202406853" {
		t.Fatalf("第 2 行学号归一错误: %+v", rows[1])
	}
	if rows[0].ClassName != "软件工程231班" || rows[0].College != "计算机学院" {
		t.Fatalf("班级/学院解析错误: %+v", rows[0])
	}
	if rows[0].RowNo != 2 {
		t.Fatalf("RowNo = %d, want 2", rows[0].RowNo)
	}
}

func TestParseRosterFileCSVWithBOMAndGBK(t *testing.T) {
	utf8Content := "学号,姓名,学院,专业,行政班级,学期\n0256853,张三,计算机学院,软件工程,软件工程231班,2026-1\n"
	// UTF-8 BOM
	bomContent := append([]byte{0xEF, 0xBB, 0xBF}, []byte(utf8Content)...)
	if rows, err := parseRosterFile(bomContent, "roster.csv", model.RosterKindAdmin, "2026-1"); err != nil || len(rows) != 1 {
		t.Fatalf("BOM CSV 解析失败: rows=%d err=%v", len(rows), err)
	}
	// GBK（教务系统常见导出编码）
	gbkContent, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(utf8Content))
	if err != nil {
		t.Fatalf("GBK 编码失败: %v", err)
	}
	rows, err := parseRosterFile(gbkContent, "roster.csv", model.RosterKindAdmin, "2026-1")
	if err != nil || len(rows) != 1 {
		t.Fatalf("GBK CSV 解析失败: rows=%d err=%v", len(rows), err)
	}
	if rows[0].Name != "张三" {
		t.Fatalf("GBK 姓名解析错误: %q", rows[0].Name)
	}
}

func TestParseRosterFileXLSXNumericStudentNo(t *testing.T) {
	content := buildXLSXBytes(t, [][]any{
		{"学号", "姓名", "学院", "专业", "行政班级", "学期"},
		{256853, "张三", "计算机学院", "软件工程", "软件工程231班", "2026-1"},
		{int64(2202506853), "李四", "计算机学院", "软件工程", "软件工程231班", "2026-1"},
		{"2.202506853E+09", "王五", "计算机学院", "软件工程", "软件工程231班", "2026-1"},
	})
	rows, err := parseRosterFile(content, "roster.xlsx", model.RosterKindAdmin, "2026-1")
	if err != nil {
		t.Fatalf("xlsx 解析失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	wantIDs := []string{"0256853", "0256853", "0256853"}
	for i, want := range wantIDs {
		if rows[i].StudentID7 != want {
			t.Fatalf("第 %d 行学号 = %q, want %q（数值/科学计数法都要还原前导 0）", i+1, rows[i].StudentID7, want)
		}
	}
}

func TestParseRosterFileElectiveNameOnly(t *testing.T) {
	content := []byte("学号,姓名,选班班名称,学期\n,张三,算法竞赛1班,2026-1\n0256853,李四,算法竞赛2班,2026-1\n")
	rows, err := parseRosterFile(content, "elective.csv", model.RosterKindElective, "2026-1")
	if err != nil {
		t.Fatalf("选班名单解析失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].StudentID10 != "" || rows[0].Name != "张三" {
		t.Fatalf("姓名-only 行解析错误: %+v", rows[0])
	}
	if rows[1].StudentID10 != "2202506853" {
		t.Fatalf("选班名单学号归一错误: %+v", rows[1])
	}
}

func TestParseRosterFileRejectsAbnormalRows(t *testing.T) {
	tests := []struct {
		name    string
		content string
		kind    string
		wantMsg string
	}{
		{
			name:    "缺姓名列",
			content: "学号,行政班级\n0256853,软件工程231班\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "姓名",
		},
		{
			name:    "行政班缺学号值",
			content: "学号,姓名,行政班级\n,张三,软件工程231班\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "学号不能为空",
		},
		{
			name:    "学号格式非法",
			content: "学号,姓名,行政班级\n12345,张三,软件工程231班\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "学号应为 7 位或 10 位",
		},
		{
			name:    "学期与批次不一致",
			content: "学号,姓名,行政班级,学期\n0256853,张三,软件工程231班,2025-2\n",
			kind:    model.RosterKindAdmin,
			wantMsg: "学期",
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
			_, err := parseRosterFile([]byte(tt.content), "roster.csv", tt.kind, "2026-1")
			if err == nil || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("err = %v, want 包含 %q", err, tt.wantMsg)
			}
		})
	}
}

func TestParseRosterFileFileSizeLimit(t *testing.T) {
	big := bytes.Repeat([]byte("a"), rosterMaxFileBytes+1)
	if _, err := parseRosterFile(big, "roster.csv", model.RosterKindAdmin, "2026-1"); err == nil || !strings.Contains(err.Error(), "5MB") {
		t.Fatalf("超限文件应被拒绝, err=%v", err)
	}
}

func TestParseRosterFileRowLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("学号,姓名,行政班级\n")
	for i := 0; i < rosterMaxRows+1; i++ {
		b.WriteString(fmt.Sprintf("025%04d,学生%d,软件工程231班\n", i, i))
	}
	if _, err := parseRosterFile([]byte(b.String()), "roster.csv", model.RosterKindAdmin, "2026-1"); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("超行数文件应被拒绝, err=%v", err)
	}
}

func TestRosterDuplicateRows(t *testing.T) {
	rows := []rosterRawRow{
		{RowNo: 2, StudentID10: "2202506853"},
		{RowNo: 3, StudentID10: "2202406853"},
		{RowNo: 4, StudentID10: "2202506853"},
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
