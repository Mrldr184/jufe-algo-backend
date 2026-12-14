// Roster admin rules (《班级与名单》): manual correction, single-row deletion and the
// scoped cleanup an admin needs after a bad import.
//
// The roster (org.students) stays the single source of names and placements; a
// cleanup only touches the roster and the membership projection — never accounts,
// classes or the import log.
//
// Nothing here knows HTTP: every rule returns a coded *Error and the boundary maps
// the code to a status (400 malformed / 409 state / 422 data contradicts the DB).

package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Roster clear modes (private.yaml#/components/schemas/RosterClearMode).
const (
	// RosterClearDetach clears the kind's class column and drops the rows that
	// would be left without any class (ck_students_has_class).
	RosterClearDetach = "DETACH"
	// RosterClearDeleteRows removes the matched roster rows outright.
	RosterClearDeleteRows = "DELETE_ROWS"
)

// rosterKeywordMax bounds the scope keyword (1..32 runes after trimming).
const rosterKeywordMax = 32

// rosterNameMax mirrors ck_students_name_length (org.students.name 1..64).
const rosterNameMax = 64

var studentIDPattern = regexp.MustCompile(`^[0-9]{10}$`)

// ValidateStudentID checks the 10-digit roster key taken from a path parameter.
func ValidateStudentID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !studentIDPattern.MatchString(id) {
		return "", InvalidArgument("学号必须是 10 位数字，收到 %q", raw)
	}
	return id, nil
}

// ValidateClearMode normalizes the bulk cleanup mode.
func ValidateClearMode(raw string) (string, error) {
	mode := strings.ToUpper(strings.TrimSpace(raw))
	switch mode {
	case RosterClearDetach, RosterClearDeleteRows:
		return mode, nil
	default:
		return "", InvalidArgument("清理模式必须是 DETACH 或 DELETE_ROWS，收到 %q", raw)
	}
}

// ValidateRosterKeyword normalizes the optional scope keyword. Empty stays empty
// (no filter); a blank or over-long value is a malformed request, because it
// would silently match nothing or too much.
func ValidateRosterKeyword(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if raw == "" {
			return "", nil
		}
		return "", InvalidArgument("keyword 不能为空白")
	}
	if utf8.RuneCountInString(trimmed) > rosterKeywordMax {
		return "", InvalidArgument("keyword 不能超过 %d 个字符", rosterKeywordMax)
	}
	return trimmed, nil
}

// ValidateStudentName applies the roster name rule (1..64 runes).
func ValidateStudentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > rosterNameMax {
		return "", InvalidArgument("姓名不能为空且不超过 %d 个字符", rosterNameMax)
	}
	return name, nil
}

// CheckAtLeastOneClass rejects an edit that clears both class columns: the table
// CHECK does not allow a roster row without any class (《数据长什么样》).
func CheckAtLeastOneClass(adminClassID, electiveClassID string) error {
	if adminClassID == "" && electiveClassID == "" {
		return Unprocessable("两个班级不能同时为空；要清空该学生请删除名单行")
	}
	return nil
}

// CheckStudentClass verifies one class column of a manual edit: the class must be
// ACTIVE and match the column's type. A missing class is reported by the caller as
// UNPROCESSABLE too (08 口径: 名单指向缺失/归档班级是 422).
func CheckStudentClass(class Class, wantType string) error {
	if !class.IsActive() {
		return Unprocessable("班级 %q 已归档，不能写入名单", class.Name)
	}
	if class.Type != wantType {
		return Unprocessable("班级 %q 的类型是 %s，不能作为 %s 归属", class.Name, class.Type, wantType)
	}
	return nil
}
