package service

// 名单文件解析（v1）：支持 .xlsx（只读第一个 sheet，流式）与 .csv（UTF-8/GBK）。
// 约束：文件 ≤5MB、数据行 ≤2000；同一文件内学号重复 → 整批拒绝并返回重复行号；
// 异常行整批拒绝（严格执行，不做"跳过坏行"的静默兜底），错误信息带「文件 + 行号」。
//
// 模板列（行政班）：学号 / 姓名 / 学院 / 专业 / 行政班级；
// 模板列（选班班）：学号 / 姓名 / 选班班名称（学号可为空，按行政班最近 committed 条目唯一姓名匹配）。
// v1 无学期列；文件里多余的列会被忽略但完整写入 source_row 供审计。

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"jufe-algo/app/user/internal/data/model"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const (
	// rosterMaxFileBytes 名单文件大小上限（≤5MB；超限整批拒绝并提示分批）。
	rosterMaxFileBytes = 5 << 20
	// rosterMaxRows 单批数据行上限（≤2000 行；超限整批拒绝并提示分批）。
	rosterMaxRows = 2000
)

// rosterRawRow 是解析后、入库前的名单行（学号已归一为 10 位）。
type rosterRawRow struct {
	RowNo      int
	StudentID  string // 10 位学号（唯一可写入 roster_entries.student_id 的值）
	StudentID7 string // 由 10 位派生，仅展示/审计
	Name       string
	College    string
	Major      string
	ClassName  string
	SourceRow  json.RawMessage // 原始单元格：表头 → 单元格值
}

// rosterColumnMap 是表头到列下标的映射；-1 表示该列不存在。
type rosterColumnMap struct {
	StudentNo int
	Name      int
	College   int
	Major     int
	ClassName int
}

// normalizeRosterHeader 归一化表头：去空白/全角空格、去必填星号、去括号说明、转小写（英文）。
func normalizeRosterHeader(cell string) string {
	s := strings.TrimSpace(cell)
	s = strings.ReplaceAll(s, "　", "")
	s = strings.ReplaceAll(s, "（必填）", "")
	s = strings.ReplaceAll(s, "(必填)", "")
	s = strings.ReplaceAll(s, "*", "")
	s = strings.TrimSpace(s)
	return strings.ToLower(s)
}

// adminRosterClassHeaders 行政班名单的班级列别名。
var adminRosterClassHeaders = []string{"行政班级", "行政班", "班级", "班级名称", "行政班级名称"}

// electiveRosterClassHeaders 选班名单的班级列别名。
var electiveRosterClassHeaders = []string{"选班班名称", "选班班级", "选班班", "班级名称", "班级"}

func rosterHeaderIndex(header []string, aliases ...string) int {
	for i, cell := range header {
		normalized := normalizeRosterHeader(cell)
		for _, alias := range aliases {
			if normalized == normalizeRosterHeader(alias) {
				return i
			}
		}
	}
	return -1
}

// resolveRosterColumns 按 kind 解析表头；缺必需列返回错误（错误信息给管理员看）。
func resolveRosterColumns(header []string, kind string) (rosterColumnMap, error) {
	columns := rosterColumnMap{
		StudentNo: rosterHeaderIndex(header, "学号", "学生学号", "学号或姓名"),
		Name:      rosterHeaderIndex(header, "姓名", "学生姓名", "名字"),
		College:   rosterHeaderIndex(header, "学院", "院系", "所在学院"),
		Major:     rosterHeaderIndex(header, "专业", "所学专业"),
	}
	if kind == model.RosterKindAdmin {
		columns.ClassName = rosterHeaderIndex(header, adminRosterClassHeaders...)
	} else {
		columns.ClassName = rosterHeaderIndex(header, electiveRosterClassHeaders...)
	}
	if columns.Name < 0 {
		return columns, fmt.Errorf("名单缺少「姓名」列")
	}
	if columns.ClassName < 0 {
		if kind == model.RosterKindAdmin {
			return columns, fmt.Errorf("名单缺少「行政班级」列")
		}
		return columns, fmt.Errorf("名单缺少「选班班名称」列")
	}
	if columns.StudentNo < 0 && kind == model.RosterKindAdmin {
		return columns, fmt.Errorf("行政班名单缺少「学号」列")
	}
	return columns, nil
}

// decodeRosterText 把 CSV 文本解码为 UTF-8：先探 BOM；非 UTF-8 再按 GB18030（兼容 GBK）转码。
func decodeRosterText(raw []byte) ([]byte, error) {
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		return raw[3:], nil
	}
	if utf8.Valid(raw) {
		return raw, nil
	}
	decoded, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw)
	if err != nil {
		return nil, fmt.Errorf("文件编码无法识别（请另存为 UTF-8 或 GBK 的 CSV/Excel）")
	}
	if !utf8.Valid(decoded) {
		return nil, fmt.Errorf("文件编码无法识别（请另存为 UTF-8 或 GBK 的 CSV/Excel）")
	}
	return decoded, nil
}

// parseCSVRosterRows 解析 CSV 为二维单元格。
func parseCSVRosterRows(content []byte) ([][]string, error) {
	decoded, err := decodeRosterText(content)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(decoded))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true
	rows := make([][]string, 0, 64)
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("CSV 解析失败：%v", readErr)
		}
		rows = append(rows, record)
		if len(rows) > rosterMaxRows+50 {
			return nil, fmt.Errorf("文件行数超过上限（最多 %d 行数据）", rosterMaxRows)
		}
	}
	return rows, nil
}

// parseXLSXRosterRows 流式解析 xlsx 第一个 sheet 为二维单元格。
func parseXLSXRosterRows(content []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("Excel 文件解析失败（仅支持 .xlsx）")
	}
	defer f.Close()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("Excel 文件里没有工作表")
	}
	rowsIter, err := f.Rows(sheets[0])
	if err != nil {
		return nil, fmt.Errorf("Excel 工作表读取失败：%v", err)
	}
	defer rowsIter.Close()
	rows := make([][]string, 0, 64)
	for rowsIter.Next() {
		cells, colErr := rowsIter.Columns()
		if colErr != nil {
			return nil, fmt.Errorf("Excel 行读取失败：%v", colErr)
		}
		rows = append(rows, cells)
		if len(rows) > rosterMaxRows+50 {
			return nil, fmt.Errorf("文件行数超过上限（最多 %d 行数据）", rosterMaxRows)
		}
	}
	if err := rowsIter.Error(); err != nil {
		return nil, fmt.Errorf("Excel 行读取失败：%v", err)
	}
	return rows, nil
}

// parseRosterFile 解析名单文件为数据行（v1 无学期；已做表头映射、学号归一、必填校验与行数/大小限制）。
// 所有错误都带「文件 + 行号」，便于管理员定位改表。
func parseRosterFile(content []byte, fileName, kind string) ([]rosterRawRow, error) {
	if len(content) == 0 {
		return nil, fmt.Errorf("文件 %s：文件为空", fileName)
	}
	if len(content) > rosterMaxFileBytes {
		return nil, fmt.Errorf("文件 %s：文件不能超过 5MB（超限整批拒绝，请分批导入）", fileName)
	}
	if kind != model.RosterKindAdmin && kind != model.RosterKindElective {
		return nil, fmt.Errorf("文件 %s：kind 只能是 admin 或 elective", fileName)
	}
	var cells [][]string
	var err error
	if bytes.HasPrefix(content, []byte("PK\x03\x04")) || strings.HasSuffix(strings.ToLower(fileName), ".xlsx") {
		cells, err = parseXLSXRosterRows(content)
	} else {
		cells, err = parseCSVRosterRows(content)
	}
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%v", fileName, err)
	}
	// 跳过开头空行，定位表头。
	headerAt := -1
	for i, row := range cells {
		if !rowIsEmpty(row) {
			headerAt = i
			break
		}
	}
	if headerAt < 0 {
		return nil, fmt.Errorf("文件 %s：文件没有表头", fileName)
	}
	headerCells := cells[headerAt]
	columns, err := resolveRosterColumns(headerCells, kind)
	if err != nil {
		return nil, fmt.Errorf("文件 %s：%v", fileName, err)
	}
	rows := make([]rosterRawRow, 0, len(cells)-headerAt)
	for i := headerAt + 1; i < len(cells); i++ {
		cellsRow := cells[i]
		if rowIsEmpty(cellsRow) {
			continue
		}
		if len(rows) >= rosterMaxRows {
			return nil, fmt.Errorf("文件 %s：文件行数超过上限（最多 %d 行数据，请分批导入）", fileName, rosterMaxRows)
		}
		rowNo := i + 1 // 文件物理行号（1-based），用于定位错误与重复行
		row, rowErr := parseRosterRow(cellsRow, headerCells, columns, kind, rowNo)
		if rowErr != nil {
			return nil, fmt.Errorf("文件 %s 第 %d 行：%v", fileName, rowNo, rowErr)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func rowIsEmpty(cells []string) bool {
	for _, cell := range cells {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func rosterCell(cells []string, index int) string {
	if index < 0 || index >= len(cells) {
		return ""
	}
	return strings.TrimSpace(cells[index])
}

// buildRosterSourceRow 把该行原始单元格序列化为「表头 → 值」map（审计价值：保留未归一/未使用的列）。
func buildRosterSourceRow(headerCells, cells []string) json.RawMessage {
	source := make(map[string]string, len(headerCells))
	for i, header := range headerCells {
		key := strings.TrimSpace(header)
		if key == "" {
			continue
		}
		value := ""
		if i < len(cells) {
			value = cells[i]
		}
		source[key] = value
	}
	encoded, err := json.Marshal(source)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

// parseRosterRow 校验并归一单行；错误信息不带文件前缀（由 parseRosterFile 统一补「文件 + 行号」）。
func parseRosterRow(cells, headerCells []string, columns rosterColumnMap, kind string, rowNo int) (rosterRawRow, error) {
	row := rosterRawRow{
		RowNo:     rowNo,
		Name:      rosterCell(cells, columns.Name),
		College:   rosterCell(cells, columns.College),
		Major:     rosterCell(cells, columns.Major),
		ClassName: rosterCell(cells, columns.ClassName),
		SourceRow: buildRosterSourceRow(headerCells, cells),
	}
	if row.Name == "" {
		return row, fmt.Errorf("姓名不能为空")
	}
	if row.ClassName == "" {
		return row, fmt.Errorf("班级名称不能为空")
	}
	rawStudentNo := rosterCell(cells, columns.StudentNo)
	if rawStudentNo == "" && kind == model.RosterKindAdmin {
		return row, fmt.Errorf("行政班名单学号不能为空")
	}
	if rawStudentNo != "" {
		normalized, normalizeErr := normalizeRosterStudentNo(rawStudentNo)
		if normalizeErr != nil {
			return row, normalizeErr
		}
		row.StudentID = normalized.ID10
		row.StudentID7 = normalized.ID7
	}
	return row, nil
}

// normalizeRosterStudentNo 处理 Excel 数值化/科学计数法/缺前导 0 的学号，再走统一换算（7 位 → 10 位）。
func normalizeRosterStudentNo(raw string) (StudentNo, error) {
	cleaned, err := normalizeNumericStudentNoCell(raw)
	if err != nil {
		return StudentNo{}, err
	}
	return NormalizeStudentNo(cleaned)
}

// normalizeNumericStudentNoCell 把 Excel 常见的数值/科学计数法单元格还原成学号字符串：
//   - 2.202506853E+09 → 2202506853；
//   - 256853（Excel 丢前导 0）→ 0256853；
//   - 0256853 / 2202506853 原样保留。
func normalizeNumericStudentNoCell(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSpace(strings.TrimPrefix(s, "'"))
	if s == "" {
		return "", fmt.Errorf("学号不能为空")
	}
	if isAllDigits(s) {
		return padStudentNoDigits(s), nil
	}
	// 科学计数法 / 带小数点的数字单元格（Excel 10 位学号可能显示为 2.202506853E+09）。
	if value, parseErr := strconv.ParseFloat(s, 64); parseErr == nil && !math.IsInf(value, 0) && !math.IsNaN(value) {
		if value <= 0 || value != math.Trunc(value) || value >= 1e11 {
			return "", fmt.Errorf("学号格式无效：%s（请把学号列设为文本格式并保留前导 0）", raw)
		}
		return padStudentNoDigits(strconv.FormatFloat(value, 'f', -1, 64)), nil
	}
	return "", fmt.Errorf("学号格式无效：%s（请把学号列设为文本格式并保留前导 0）", raw)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// padStudentNoDigits 补齐 Excel 丢失的 7 位学号前导 0（6 位数字 → 0 开头 7 位）。
func padStudentNoDigits(digits string) string {
	if len(digits) == studentID7Length-1 {
		return "0" + digits
	}
	return digits
}
