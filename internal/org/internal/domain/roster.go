// Roster row validation and diff (W2-10 / W2-11).
//
// A roster row is one student's current placement; the diff compares each row
// with that student's most recently COMMITTED entry and never infers removals
// (08 §2.4 #3: students missing from the file keep their current state).

package domain

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"jufe-algo/internal/studentid"
)

// Roster kinds (kind column CHECK in 07 §3.3).
const (
	RosterKindAdmin    = "ADMIN"
	RosterKindElective = "ELECTIVE"
)

// Limits from 08 §2.4 / 07 §3.3.
const (
	MaxRosterFileBytes = 5 * 1024 * 1024
	MaxRosterRows      = 2000
)

// RosterRow is one normalized roster line.
type RosterRow struct {
	RowNo     int
	StudentID string // canonical 10-digit
	Name      string
	College   string
	Major     string
	ClassName string
	SourceRow map[string]string // original cells, for audit/traceability
}

// RosterEntry is a previously committed roster line (projection for diff).
type RosterEntry struct {
	StudentID string
	Name      string
	College   string
	Major     string
	ClassName string
}

// ChangeKind is the diff verdict for one row.
type ChangeKind string

// Diff verdicts.
const (
	ChangeAdded     ChangeKind = "ADDED"
	ChangeUpdated   ChangeKind = "UPDATED"
	ChangeUnchanged ChangeKind = "UNCHANGED"
)

// RowChange is one diff record. Previous is nil for ADDED rows.
type RowChange struct {
	Change   ChangeKind   `json:"change"`
	Row      RosterRow    `json:"row"`
	Previous *RosterEntry `json:"previous,omitempty"`
}

// DiffSummary is the aggregate stored in roster_batches counts + jsonb diff.
type DiffSummary struct {
	Total     int         `json:"total"`
	Added     int         `json:"added"`
	Updated   int         `json:"updated"`
	Unchanged int         `json:"unchanged"`
	Changes   []RowChange `json:"changes"`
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
		// 业务上限（08 §2.4 #1）不是请求体过大：按 ADR-011 用 422，不用 413/400。
		return Unprocessable("名单超过 %d 行上限（收到 %d 行）", MaxRosterRows, rows)
	}
	return nil
}

// CheckDuplicateStudentIDs rejects the whole batch when a student appears twice
// (08 §2.4 #4) and reports every offending row number.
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

// ComputeDiff compares rows against the student's latest committed entry.
// previous is keyed by canonical student id. Rows missing from the file are not
// inferred as removals (08 §2.4 #3).
func ComputeDiff(rows []RosterRow, previous map[string]RosterEntry) DiffSummary {
	summary := DiffSummary{Total: len(rows)}
	for _, row := range rows {
		prev, ok := previous[row.StudentID]
		if !ok {
			summary.Added++
			summary.Changes = append(summary.Changes, RowChange{Change: ChangeAdded, Row: row})
			continue
		}
		prevCopy := prev
		if samePlacement(prev, row) {
			summary.Unchanged++
			summary.Changes = append(summary.Changes, RowChange{Change: ChangeUnchanged, Row: row, Previous: &prevCopy})
			continue
		}
		summary.Updated++
		summary.Changes = append(summary.Changes, RowChange{Change: ChangeUpdated, Row: row, Previous: &prevCopy})
	}
	sort.SliceStable(summary.Changes, func(i, j int) bool {
		return summary.Changes[i].Row.RowNo < summary.Changes[j].Row.RowNo
	})
	return summary
}

// samePlacement compares the fields a roster controls (name/college/major/class).
func samePlacement(prev RosterEntry, row RosterRow) bool {
	return prev.Name == row.Name &&
		prev.College == row.College &&
		prev.Major == row.Major &&
		prev.ClassName == row.ClassName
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
