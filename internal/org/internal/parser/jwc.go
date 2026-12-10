package parser

// The academic affairs office (JWC) roster layout: a "班级名册" workbook with a
// header somewhere in the first rows of any sheet. Header names differ from the
// platform template (学号/工号, 院系), and the export carries extra columns
// (加入时间/入学年份/学校代码/学校) that the import ignores (00 §8.1).

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/xuri/excelize/v2"

	"jufe-algo/internal/org/internal/domain"
)

// jwcParser reads the academic affairs office roster export.
type jwcParser struct{}

// Parse implements Parser. JWC only accepts .xlsx: its exports are never csv,
// and accepting csv would hide a wrong source selection.
func (jwcParser) Parse(kind, fileName string, data []byte) ([]domain.RosterRow, error) {
	if _, err := domain.ValidateRosterKind(kind); err != nil {
		return nil, err
	}
	if err := checkFileSize(int64(len(data))); err != nil {
		return nil, err
	}
	if !strings.EqualFold(filepath.Ext(fileName), ".xlsx") {
		return nil, &UnsupportedMediaTypeError{FileName: fileName, Allowed: ".xlsx"}
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, domain.InvalidArgument("xlsx 文件无法解析：%v", err))
	}
	defer func() { _ = workbook.Close() }()

	sheet, headerIndex, headers, err := locateJWCHeader(workbook)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	cols, err := resolveColumns(headers)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：工作表 %s 第 %d 行：%w", fileName, sheet, headerIndex+1, err)
	}
	raw, err := workbook.GetRows(sheet)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：读取工作表 %s 失败：%w", fileName, sheet, err)
	}

	rows := make([]domain.RosterRow, 0, len(raw)-headerIndex-1)
	for index := headerIndex + 1; index < len(raw); index++ {
		if isBlankRow(raw[index]) {
			continue
		}
		rowNo := index + 1
		row, err := buildRow(rowNo, raw[index], headers, cols)
		if err != nil {
			if hint := numericStudentIDHint(workbook, sheet, rowNo, cols, raw[index]); hint != nil {
				return nil, fmt.Errorf("文件 %s：工作表 %s：%w", fileName, sheet, hint)
			}
			return nil, fmt.Errorf("文件 %s：工作表 %s：%w", fileName, sheet, err)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("文件 %s：%w", fileName, domain.InvalidArgument("名单里没有数据行"))
	}
	if err := domain.CheckRosterSize(int64(len(data)), len(rows)); err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	if err := domain.CheckDuplicateStudentIDs(rows); err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	return rows, nil
}

// locateJWCHeader searches every sheet's first rows for a roster header. The
// sheet with the header wins; title/note sheets without one are skipped.
func locateJWCHeader(workbook *excelize.File) (string, int, []string, error) {
	for _, sheet := range workbook.GetSheetList() {
		raw, err := workbook.GetRows(sheet)
		if err != nil || len(raw) == 0 {
			continue
		}
		if index, headers, ok := findHeader(raw); ok {
			return sheet, index, headers, nil
		}
	}
	return "", 0, nil, domain.Unprocessable("未找到表头行：请确认导出的班级名册包含学号、姓名、班级列名")
}

// numericStudentIDHint explains the one failure Excel itself causes: a numeric
// cell drops leading zeros, so a 7-digit id 0256853 arrives as the number
// 256853. The import never guesses the missing digit; it asks the operator to
// format the column as text and re-export (00 §8.5 #7).
func numericStudentIDHint(workbook *excelize.File, sheet string, rowNo int, cols columns, cells []string) error {
	if cols.student < 0 {
		return nil
	}
	raw := cellAt(cells, cols.student)
	if len(raw) < 4 || len(raw) > 9 {
		return nil
	}
	for index := 0; index < len(raw); index++ {
		if raw[index] < '0' || raw[index] > '9' {
			return nil
		}
	}
	cell, err := excelize.CoordinatesToCellName(cols.student+1, rowNo)
	if err != nil {
		return nil
	}
	cellType, err := workbook.GetCellType(sheet, cell)
	if err != nil {
		return nil
	}
	// SetCellInt/Excel default numeric cells carry no type attribute, which
	// excelize reports as CellTypeUnset; both mean "stored as a number".
	if cellType != excelize.CellTypeNumber && cellType != excelize.CellTypeUnset {
		return nil
	}
	return domain.Unprocessable(
		"第 %d 行：学号 %q 是数字格式，开头的 0 已丢失；请把学号列设为文本格式后重新导出，不会自动补 0",
		rowNo, raw,
	)
}
