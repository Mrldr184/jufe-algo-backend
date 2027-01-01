// Roster row validation and import limits (《班级与名单》).
//
// A roster row is one student's placement in the current file. Import writes the
// row into org.students; students missing from the file keep their current state
// (the file is never a full snapshot).
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/internal/studentid"
)

// Roster kinds (kind CHECK in 《数据长什么样》).
const (
	RosterKindAdmin    = "ADMIN"
	RosterKindElective = "ELECTIVE"
)

// Roster sources: TEMPLATE is the downloadable template; JWC is the academic
// affairs office export (parser lands with the JWC task; until then it answers 422).
const (
	RosterSourceTemplate = "TEMPLATE"
	RosterSourceJWC      = "JWC"
)

// Import limits (《班级与名单》).
const (
	MaxRosterFileBytes = 5 * 1024 * 1024
	MaxRosterRows      = 2000
)

// RosterRow is one normalized roster line.
type RosterRow struct {
	RowNo     int
	StudentID string // canonical 10-digit (7-digit input is expanded here)
	Name      string
	College   string
	Major     string
	ClassName string
	SourceRow map[string]string // original cells, for traceability
}

// ValidateRosterKind normalizes the import kind.
func ValidateRosterKind(raw string) (string, error) {
	k := strings.ToUpper(strings.TrimSpace(raw))
	switch k {
	case RosterKindAdmin, RosterKindElective:
		return k, nil
	default:
		return "", InvalidArgument("名单类型必须是 ADMIN 或 ELECTIVE，收到 %q", raw)
	}
}

// ValidateRosterSource normalizes the import source; an empty value means the
// template (the contract default).
func ValidateRosterSource(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return RosterSourceTemplate, nil
	}
	switch s {
	case RosterSourceTemplate, RosterSourceJWC:
		return s, nil
	default:
		return "", InvalidArgument("名单来源必须是 TEMPLATE 或 JWC，收到 %q", raw)
	}
}

// ValidateRosterRow normalizes one raw row. studentID may be 7 or 10 digits.
// Errors carry the row number so the caller can return "文件 X 第 N 行".
func ValidateRosterRow(rowNo int, studentID, name, college, major, className string, sourceRow map[string]string) (RosterRow, error) {
	canonical, err := studentid.Normalize(studentID)
	if err != nil {
		return RosterRow{}, rowError(rowNo, InvalidArgument("%v", err))
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return RosterRow{}, rowError(rowNo, InvalidArgument("姓名不能为空且不超过 64 个字符"))
	}
	class, err := ValidateClassName(className)
	if err != nil {
		return RosterRow{}, rowError(rowNo, err)
	}
	c, m, err := ValidateCollegeMajor(college, major)
	if err != nil {
		return RosterRow{}, rowError(rowNo, err)
	}
	return RosterRow{
		RowNo:     rowNo,
		StudentID: canonical,
		Name:      name,
		College:   c,
		Major:     m,
		ClassName: class,
		SourceRow: sourceRow,
	}, nil
}

// CheckRosterSize enforces the 5 MB / 2000-row limits. The size check also runs
// before decoding (parser.checkFileSize); the row count is only known after it.
func CheckRosterSize(fileSizeBytes int64, rows int) error {
	if fileSizeBytes <= 0 {
		return InvalidArgument("名单文件为空")
	}
	if fileSizeBytes > MaxRosterFileBytes {
		return InvalidArgument("名单文件超过 5MB 上限（%d 字节）", fileSizeBytes)
	}
	if rows <= 0 {
		return InvalidArgument("名单里没有数据行")
	}
	if rows > MaxRosterRows {
		// 业务上限（《班级与名单》 #1）不是请求体过大：按 ADR-011 用 422，不用 413/400。
		return Unprocessable("名单超过 %d 行上限（收到 %d 行）", MaxRosterRows, rows)
	}
	return nil
}

// CheckDuplicateStudentIDs rejects the whole batch when a student appears twice
// (《班级与名单》 #4) and reports every offending row number.
// Rows must already be normalized; callers do that in ValidateRosterRow.
func CheckDuplicateStudentIDs(rows []RosterRow) error {
	seen := make(map[string]int, len(rows))
	var dups []string
	for _, row := range rows {
		if first, ok := seen[row.StudentID]; ok {
			dups = append(dups, fmt.Sprintf("学号 %s（第 %d 行与第 %d 行重复）", row.StudentID, first, row.RowNo))
			continue
		}
		seen[row.StudentID] = row.RowNo
	}
	if len(dups) > 0 {
		// 整批语义校验失败 → 422 UNPROCESSABLE（private.yaml#postRosterImport / ADR-011）。
		return Unprocessable("名单存在重复学号，整批拒绝：%s", strings.Join(dups, "；"))
	}
	return nil
}

// rowError wraps one row-level validation failure with the 1-based row number.
//
// A bad row is a well-formed upload whose data cannot be processed, so the batch
// is rejected with 422 UNPROCESSABLE (private.yaml#postRosterImport; ADR-011).
// Re-code here so field checks shared with plain request validation (class name,
// college/major) still inherit the batch semantics.
func rowError(rowNo int, err error) error {
	var de *Error
	if errors.As(err, &de) {
		err = &Error{Code: CodeUnprocessable, Message: de.Message}
	}
	return fmt.Errorf("第 %d 行：%w", rowNo, err)
}

// Import log statuses (status CHECK in 《数据长什么样》).
const (
	RosterImportStatusSucceeded = "SUCCEEDED"
	RosterImportStatusFailed    = "FAILED"
)

// ValidateRosterImportStatus normalizes an import-log status filter.
func ValidateRosterImportStatus(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	switch s {
	case RosterImportStatusSucceeded, RosterImportStatusFailed:
		return s, nil
	default:
		return "", InvalidArgument("导入状态必须是 SUCCEEDED 或 FAILED，收到 %q", raw)
	}
}

// Student is one roster student (org.students). It is not an account: the
// student number only becomes a user after a successful claim.
type Student struct {
	StudentID       string
	Name            string
	College         string
	Major           string
	AdminClassID    string // "" when the student only has an elective class
	ElectiveClassID string // "" when the student only has an admin class
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// AdminClass reports whether the student has an administrative class.
func (s Student) AdminClass() bool { return s.AdminClassID != "" }

// ElectiveClass reports whether the student has an elective class.
func (s Student) ElectiveClass() bool { return s.ElectiveClassID != "" }
