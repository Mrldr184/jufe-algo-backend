// Claim matching (W2-13 / 08 §2.2).
//
// The caller loads the student's most recent COMMITTED entry for each kind
// (ADMIN, ELECTIVE). This package decides whether a claim may create an
// account and which class names the new membership gets.

package domain

import (
	"strings"

	"jufe-algo/internal/studentid"
)

// ClaimEntry is one previously committed roster line relevant to a claim.
type ClaimEntry struct {
	Kind      string
	StudentID string
	Name      string
	ClassName string
}

// ClaimMatch is the resolved placement for a new student account.
type ClaimMatch struct {
	StudentID     string
	Name          string
	AdminClass    string
	ElectiveClass string
}

// ValidateClaimInput trims and validates the two user-supplied fields.
func ValidateClaimInput(studentID, name string) (string, string, error) {
	canonical, err := studentid.Normalize(studentID)
	if err != nil {
		return "", "", InvalidArgument("%v", err)
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", "", InvalidArgument("姓名不能为空")
	}
	if len([]rune(trimmed)) > 64 {
		return "", "", InvalidArgument("姓名超过 64 个字符")
	}
	return canonical, trimmed, nil
}

// ResolveClaim matches the claim against the latest committed entries.
//
// Rules (08 §2.2 #2/#4):
//   - at least one entry must exist           -> NOT_FOUND 404
//   - name must match exactly after trimming  -> UNPROCESSABLE 422
//   - admin/elective class names are collected per kind
func ResolveClaim(entries []ClaimEntry, studentID, name string) (ClaimMatch, error) {
	if len(entries) == 0 {
		return ClaimMatch{}, NotFound("名单中未找到学号 %s 的记录", studentID)
	}
	match := ClaimMatch{StudentID: studentID, Name: name}
	for _, entry := range entries {
		if strings.TrimSpace(entry.Name) != name {
			return ClaimMatch{}, Unprocessable("姓名与名单不一致")
		}
		switch entry.Kind {
		case RosterKindAdmin:
			match.AdminClass = entry.ClassName
		case RosterKindElective:
			match.ElectiveClass = entry.ClassName
		default:
			return ClaimMatch{}, FailedPrecondition("名单类型异常：%q", entry.Kind)
		}
	}
	return match, nil
}
