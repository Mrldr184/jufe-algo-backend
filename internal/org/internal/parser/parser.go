// Package parser turns roster uploads (xlsx/csv) into normalized rows.
//
// It owns decoding only: no database, no HTTP (08 §2.4 #1; W2-10 acceptance is
// fixture unit tests). All business validation is delegated to internal/domain.
package parser

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"jufe-algo/internal/org/internal/domain"
)

// Column layouts per kind. ADMIN has college/major; ELECTIVE only has the class.
var (
	columnsAdmin    = []string{"学号", "姓名", "学院", "专业", "班级"}
	columnsElective = []string{"学号", "姓名", "班级"}
)

// UnsupportedMediaTypeError reports a roster upload whose extension is neither
// .xlsx nor .csv. The HTTP boundary maps it to 415 UNSUPPORTED_MEDIA_TYPE
// (R43); the parser itself stays transport-agnostic.
type UnsupportedMediaTypeError struct {
	FileName string
	// Detail overrides the default message (for sources with a narrower format set).
	Detail string
}

// Error implements error.
func (e *UnsupportedMediaTypeError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("仅支持 .xlsx 或 .csv 名单文件，收到 %q", e.FileName)
}

// Parse decodes fileName's content into validated roster rows.
//
// fileSize is the uploaded size (checked against the 5 MB cap before parsing);
// the 2000-row cap is enforced after decoding.
func Parse(kind, fileName string, data []byte) ([]domain.RosterRow, error) {
	normKind, err := domain.ValidateRosterKind(kind)
	if err != nil {
		return nil, err
	}
	if err := checkFileSize(int64(len(data))); err != nil {
		return nil, err
	}
	var raw [][]string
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
	rows, err := buildRows(normKind, raw)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%w", fileName, err)
	}
	if err := domain.CheckRosterSize(int64(len(data)), len(rows)); err != nil {
		return nil, err
	}
	if err := domain.CheckDuplicateStudentIDs(rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// checkFileSize applies the 5 MB cap before decoding (cheap rejection).
func checkFileSize(size int64) error {
	if size <= 0 {
		return domain.InvalidArgument("名单文件为空")
	}
	if size > domain.MaxRosterFileBytes {
		return domain.InvalidArgument("名单文件超过 5MB 上限（%d 字节）", size)
	}
	return nil
}

// buildRows maps raw cells to validated domain rows, skipping a header line.
func buildRows(kind string, raw [][]string) ([]domain.RosterRow, error) {
	cols := columnsFor(kind)
	if len(raw) == 0 {
		return nil, domain.InvalidArgument("名单里没有数据行")
	}
	start := 0
	if isHeader(raw[0]) {
		start = 1
	}
	rows := make([]domain.RosterRow, 0, len(raw)-start)
	for i := start; i < len(raw); i++ {
		rowNo := i + 1 // 1-based file line for error messages
		if isBlankRow(raw[i]) {
			continue
		}
		cells := padCells(raw[i], len(cols))
		row, err := domain.ValidateRosterRow(rowNo,
			cells[0], cells[1], cellAt(cells, 2, len(cols) == 5),
			cellAt(cells, 3, len(cols) == 5), cells[len(cols)-1],
			sourceRow(cols, cells))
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

func columnsFor(kind string) []string {
	if kind == domain.RosterKindElective {
		return columnsElective
	}
	return columnsAdmin
}

// isHeader reports whether the first cell is the template's 学号 header.
func isHeader(row []string) bool {
	return len(row) > 0 && strings.Contains(strings.TrimSpace(row[0]), "学号")
}

func isBlankRow(row []string) bool {
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func padCells(row []string, n int) []string {
	if len(row) >= n {
		return row[:n]
	}
	out := make([]string, n)
	copy(out, row)
	return out
}

// cellAt returns "" when the layout has no such column (ELECTIVE has 3 columns).
func cellAt(cells []string, idx int, present bool) string {
	if !present || idx >= len(cells) {
		return ""
	}
	return cells[idx]
}

func sourceRow(cols, cells []string) map[string]string {
	out := make(map[string]string, len(cols))
	for i, col := range cols {
		if i < len(cells) {
			out[col] = strings.TrimSpace(cells[i])
		}
	}
	return out
}

// decodeTextBOM strips a UTF-8 BOM and, when the payload is not valid UTF-8,
// decodes GB18030 (superset of GBK; 08 §2.4 requires GBK compatibility).
func decodeTextBOM(data []byte) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if utf8.Valid(data) {
		return data, nil
	}
	decoded, err := decodeGB18030(data)
	if err != nil {
		return nil, domain.InvalidArgument("文件编码无法识别（需要 UTF-8 或 GBK）")
	}
	return decoded, nil
}
