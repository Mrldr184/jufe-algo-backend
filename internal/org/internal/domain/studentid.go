// Student-id normalization (W2-10 / W2-13).
//
// Both formats exist in real rosters (00-需求澄清决策记录 §学号映射):
//   7 位  = 0 + 入学年份后两位 + 学号后 4 位      例 0256853
//   10 位 = 22 + 入学年份后两位 + 0 + 学号后 4 位 例 2202506853
// The database stores only the 10-digit form (varchar(10) CHECK ^[0-9]{10}$),
// so every import/claim path normalizes to 10 digits first.

package domain

import "strings"

const (
	studentIDLen7  = 7
	studentIDLen10 = 10
	// studentIDPrefix10 is the fixed school prefix of the 10-digit form.
	studentIDPrefix10 = "22"
	// studentIDSeparator10 is the fixed '0' at index 5 (0-based) of the 10-digit form.
	studentIDSeparator10 = '0'
)

// NormalizeStudentID accepts a 7- or 10-digit student number (surrounding
// whitespace trimmed) and returns the canonical 10-digit form.
//
// Rejections are INVALID_ARGUMENT: empty, non-digits, wrong length, or a
// 10-digit value that does not follow the 22XXXX0XXXX layout.
func NormalizeStudentID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", InvalidArgument("学号不能为空")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", InvalidArgument("学号只能包含数字，收到 %q", raw)
		}
	}
	switch len(s) {
	case studentIDLen10:
		if err := validateStudentID10(s); err != nil {
			return "", err
		}
		return s, nil
	case studentIDLen7:
		return fromStudentID7(s), nil
	default:
		return "", InvalidArgument("学号必须是 7 位或 10 位数字，收到 %q", raw)
	}
}

// StudentID7 derives the 7-digit form from a canonical 10-digit id.
func StudentID7(studentID10 string) (string, error) {
	canonical, err := NormalizeStudentID(studentID10)
	if err != nil {
		return "", err
	}
	return canonical[2:5] + canonical[6:10], nil
}

// fromStudentID7 maps 0YYXXXX -> 22YYY0XXXX.
func fromStudentID7(s string) string {
	return studentIDPrefix10 + s[0:3] + string(studentIDSeparator10) + s[3:7]
}

// validateStudentID10 enforces the fixed layout of the 10-digit form.
func validateStudentID10(s string) error {
	if s[0:2] != studentIDPrefix10 {
		return InvalidArgument("10 位学号必须以 %q 开头，收到 %q", studentIDPrefix10, s)
	}
	if s[5] != studentIDSeparator10 {
		return InvalidArgument("10 位学号第 6 位必须是 %q，收到 %q", string(studentIDSeparator10), s)
	}
	return nil
}
