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
	// Trim here as well: callers normally pass an already normalized name, but
	// this function must not depend on that (O-2) — a stray leading/trailing
	// space (including U+3000) must not turn a valid claim into a 422.
	trimmedName := strings.TrimSpace(name)
	match := ClaimMatch{StudentID: studentID, Name: trimmedName}
	for _, entry := range entries {
		// Defensive precondition check (O-1): the caller is expected to load the
		// entries for studentID only. If that filter is ever forgotten, failing
		// loudly is mandatory — silently matching would place the student in
		// another student's class.
		if entry.StudentID != studentID {
			return ClaimMatch{}, FailedPrecondition("认领条目学号 %q 与请求学号 %q 不一致（调用方违反前置条件）", entry.StudentID, studentID)
		}
		if strings.TrimSpace(entry.Name) != trimmedName {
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
