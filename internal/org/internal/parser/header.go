package parser

// Header handling shared by both roster layouts: a header row is located by
// name within the first rows, then each field's column index is resolved from
// aliases (08 §2.4).
//
// This is deliberately name-based. The old parser read fixed column positions,
// which silently mis-imported any export that reordered columns (the JWC sample
// uses 学号/工号 and 院系, not the template's 学号 and 学院).

import (
	"strings"

	"jufe-algo/internal/org/internal/domain"
)

// headerScanRows is how many rows from the top of a sheet may hold the header.
// Exports frequently put a report title in row 1 and the header in row 2.
const headerScanRows = 10

// columns holds the resolved index of each roster field; -1 means the file has
// no such column. 学号/姓名/班级 are required; 院系/专业 are optional.
type columns struct {
	student int
	name    int
	college int
	major   int
	class   int
}

func emptyColumns() columns {
	return columns{student: -1, name: -1, college: -1, major: -1, class: -1}
}

// columnAliases lists the recognized header names per field (08 §2.4).
var columnAliases = []struct {
	key     string
	label   string
	aliases []string
}{
	{key: "student", label: "学号", aliases: []string{"学号/工号", "学号", "学生学号", "学号(10位)"}},
	{key: "name", label: "姓名", aliases: []string{"姓名", "学生姓名"}},
	{key: "college", label: "院系", aliases: []string{"院系", "学院", "所属院系"}},
	{key: "major", label: "专业", aliases: []string{"专业", "专业名称"}},
	{key: "class", label: "班级", aliases: []string{"班级", "班级名称", "行政班级", "教学班"}},
}

// normalizeHeader strips layout noise that spreadsheet exports add to header
// cells: surrounding whitespace, line breaks, tabs and full-width spaces.
func normalizeHeader(raw string) string {
	replacer := strings.NewReplacer("\n", "", "\r", "", "\t", "", "\u3000", "")
	return strings.TrimSpace(replacer.Replace(strings.TrimPrefix(strings.TrimSpace(raw), "\ufeff")))
}

// aliasKey returns the field key a normalized header belongs to, or "".
func aliasKey(header string) string {
	for _, column := range columnAliases {
		for _, alias := range column.aliases {
			if header == alias {
				return column.key
			}
		}
	}
	return ""
}

func columnLabel(key string) string {
	for _, column := range columnAliases {
		if column.key == key {
			return column.label
		}
	}
	return key
}

// set stores the column index for one field key.
func (c *columns) set(key string, index int) {
	switch key {
	case "student":
		c.student = index
	case "name":
		c.name = index
	case "college":
		c.college = index
	case "major":
		c.major = index
	case "class":
		c.class = index
	}
}

// resolveColumns maps a header row to field indexes. A duplicated field and a
// missing required field are UNPROCESSABLE (422) with a reason naming the
// column, because the upload is well-formed but cannot be imported.
func resolveColumns(headers []string) (columns, error) {
	cols := emptyColumns()
	seen := make(map[string]string, len(columnAliases))
	for index, raw := range headers {
		header := normalizeHeader(raw)
		if header == "" {
			continue
		}
		key := aliasKey(header)
		if key == "" {
			continue
		}
		if previous, ok := seen[key]; ok {
			return cols, domain.Unprocessable("表头重复：%q 与 %q 都对应%s列，请只保留一列", previous, header, columnLabel(key))
		}
		seen[key] = header
		cols.set(key, index)
	}
	var missing []string
	if cols.student < 0 {
		missing = append(missing, columnLabel("student"))
	}
	if cols.name < 0 {
		missing = append(missing, columnLabel("name"))
	}
	if cols.class < 0 {
		missing = append(missing, columnLabel("class"))
	}
	if len(missing) > 0 {
		return cols, domain.Unprocessable("表头缺少必需列：%s（请补齐列名后重新导入）", strings.Join(missing, "、"))
	}
	return cols, nil
}

// headerCandidate reports whether a row looks like a header row. Two matching
// known columns are enough: a data row never repeats the header names, and a
// report title row does not contain two exact column names.
func headerCandidate(row []string) bool {
	matched := make(map[string]bool, len(columnAliases))
	for _, raw := range row {
		header := normalizeHeader(raw)
		if header == "" {
			continue
		}
		if key := aliasKey(header); key != "" {
			matched[key] = true
		}
	}
	return len(matched) >= 2
}

// findHeader returns the first header-like row and its index.
func findHeader(rows [][]string) (int, []string, bool) {
	for index := 0; index < len(rows) && index < headerScanRows; index++ {
		if headerCandidate(rows[index]) {
			return index, rows[index], true
		}
	}
	return 0, nil, false
}

// cellAt returns a trimmed cell value, or "" when the column is absent or the
// row is shorter than the header.
func cellAt(cells []string, index int) string {
	if index < 0 || index >= len(cells) {
		return ""
	}
	return strings.TrimSpace(cells[index])
}

// isBlankRow reports whether every cell is empty.
func isBlankRow(row []string) bool {
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

// sourceRow keeps the original cells by header text for traceability.
func sourceRow(headers, cells []string) map[string]string {
	out := make(map[string]string, len(headers))
	for index, raw := range headers {
		header := strings.TrimSpace(raw)
		if header == "" {
			continue
		}
		out[header] = cellAt(cells, index)
	}
	return out
}

// buildRow maps one decoded row into a validated domain row. It is the only
// place that turns cells into RosterRow, so TEMPLATE and JWC share row rules.
func buildRow(rowNo int, cells, headers []string, cols columns) (domain.RosterRow, error) {
	return domain.ValidateRosterRow(
		rowNo,
		cellAt(cells, cols.student),
		cellAt(cells, cols.name),
		cellAt(cells, cols.college),
		cellAt(cells, cols.major),
		cellAt(cells, cols.class),
		sourceRow(headers, cells),
	)
}
