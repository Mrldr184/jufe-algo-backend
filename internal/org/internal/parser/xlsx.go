package parser

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"

	"jufe-algo/internal/org/internal/domain"
)

// parseXLSX reads the first worksheet and returns its non-empty rows.
// Column count is tolerated (template variants exist), but headers and the
// required columns are validated downstream by buildRows/domain.
func parseXLSX(data []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, domain.InvalidArgument("xlsx 文件无法解析：%v", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, domain.InvalidArgument("xlsx 文件没有工作表")
	}
	rows, err := f.GetRows(sheets[0])
	if err != nil {
		return nil, fmt.Errorf("读取工作表 %s 失败：%w", sheets[0], err)
	}
	return rows, nil
}

// splitCellList is a small helper kept for tests / future multi-value cells.
func splitCellList(cell string) []string {
	parts := strings.FieldsFunc(cell, func(r rune) bool { return r == ',' || r == '，' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
