package parser

// The platform template layout (08 §2.4 #6): xlsx or csv, UTF-8 (BOM/GBK
// tolerated), columns mapped by header name.

import (
	"fmt"
	"path/filepath"
	"strings"

	"jufe-algo/internal/org/internal/domain"
)

// templateParser reads the platform's own roster template.
type templateParser struct{}

// Parse implements Parser.
func (templateParser) Parse(kind, fileName string, data []byte) ([]domain.RosterRow, error) {
	if _, err := domain.ValidateRosterKind(kind); err != nil {
		return nil, err
	}
	if err := checkFileSize(int64(len(data))); err != nil {
		return nil, err
	}
	var raw [][]string
	var err error
	switch strings.ToLower(filepath.Ext(fileName)) {
	case ".xlsx":
		raw, err = parseXLSX(data)
	case ".csv":
		raw, err = parseCSV(data)
	default:
		return nil, &UnsupportedMediaTypeError{FileName: fileName}
	}
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	rows, err := buildTemplateRows(raw)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	if err := domain.CheckRosterSize(int64(len(data)), len(rows)); err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	if err := domain.CheckDuplicateStudentIDs(rows); err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	return rows, nil
}

// buildTemplateRows locates the header in the first worksheet and converts the
// rows below it.
func buildTemplateRows(raw [][]string) ([]domain.RosterRow, error) {
	headerIndex, headers, ok := findHeader(raw)
	if !ok {
		return nil, domain.Unprocessable("未找到表头行：请保留模板首行的学号、姓名、班级列名后重新导入")
	}
	cols, err := resolveColumns(headers)
	if err != nil {
		return nil, fmt.Errorf("第 %d 行：%w", headerIndex+1, err)
	}
	return convertRows(raw, headerIndex, headers, cols)
}

// convertRows turns every non-blank row below the header into a validated row.
// The row number is the 1-based spreadsheet line, so a header on row 1 makes
// the first data row 2 (operators fix files by that number).
func convertRows(raw [][]string, headerIndex int, headers []string, cols columns) ([]domain.RosterRow, error) {
	rows := make([]domain.RosterRow, 0, len(raw)-headerIndex-1)
	for index := headerIndex + 1; index < len(raw); index++ {
		if isBlankRow(raw[index]) {
			continue
		}
		row, err := buildRow(index+1, raw[index], headers, cols)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, domain.InvalidArgument("名单里没有数据行")
	}
	return rows, nil
}
