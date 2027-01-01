package parser

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"

	"jufe-algo/internal/org/internal/domain"
)

// parseCSV decodes UTF-8/BOM/GBK content and returns its records.
func parseCSV(data []byte) ([][]string, error) {
	decoded, err := decodeTextBOM(data)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(decoded))
	reader.FieldsPerRecord = -1 // tolerate ragged rows; convertRows pads them
	records, err := reader.ReadAll()
	if err != nil {
		return nil, csvError(err)
	}
	return records, nil
}

// csvError turns encoding/csv's positional error into a user-facing message.
func csvError(err error) error {
	var parseErr *csv.ParseError
	if errors.As(err, &parseErr) {
		return domain.InvalidArgument("CSV 第 %d 行格式错误：%v", parseErr.Line, parseErr.Err)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return domain.InvalidArgument("CSV 内容被截断")
	}
	return fmt.Errorf("CSV 解析失败：%w", err)
}

// decodeTextBOM strips a UTF-8 BOM and, when the payload is not valid UTF-8,
// decodes GB18030 (superset of GBK; 《班级与名单》 requires GBK compatibility).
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

// decodeGB18030 decodes GBK/GB18030 bytes (ragged decoded output is rejected by
// the UTF-8 check in decodeTextBOM).
func decodeGB18030(data []byte) ([]byte, error) {
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data)
	if err != nil {
		return nil, err
	}
	// The decoder replaces invalid sequences; treat replacement runes as failure
	// so a binary file cannot be silently imported as garbage names.
	if bytes.ContainsRune(decoded, '\uFFFD') {
		return nil, errors.New("gb18030 decode produced replacement runes")
	}
	return decoded, nil
}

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
