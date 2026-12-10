// Claim matching (08 §2.2).
//
// The roster row is read from org.students by the caller. This package decides
// whether the submitted student number/name may create an account.

package domain

import (
	"strings"

	"jufe-algo/internal/studentid"
)

// ValidateClaimInput trims and validates the two user-supplied fields.
//
// Only the canonical 10-digit form is accepted: unlike the roster import, the
// claim entry point never expands 7-digit input (D1 / 08 §2.2). A 7-digit value
// is an INVALID_ARGUMENT (400), not a silent rewrite.
func ValidateClaimInput(studentID, name string) (string, string, error) {
	id := strings.TrimSpace(studentID)
	if err := studentid.ValidateCanonical(id); err != nil {
		return "", "", InvalidArgument("学号必须是 10 位数字：%v", err)
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", "", InvalidArgument("姓名不能为空")
	}
	if len([]rune(trimmed)) > 64 {
		return "", "", InvalidArgument("姓名超过 64 个字符")
	}
	return id, trimmed, nil
}

// MatchClaimName compares the submitted name with the roster row (both trimmed).
func MatchClaimName(student Student, name string) error {
	if strings.TrimSpace(student.Name) != strings.TrimSpace(name) {
		return Unprocessable("姓名与名单不一致")
	}
	return nil
}
