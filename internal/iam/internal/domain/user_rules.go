package domain

import (
	"regexp"
	"strings"
	"time"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/studentid"
)

// User account rules shared by registration, profile, admin management and
// deletion (《用户与登录》, 《数据长什么样》). Pure functions only: no pgx, no
// http, no clock globals.
//
// Errors map directly onto problem codes (《接口怎么走》) so the HTTP adapter never
// re-invents a status: 400 INVALID_ARGUMENT, 403 PERMISSION_DENIED,
// 404 NOT_FOUND, 409 ALREADY_EXISTS, 422 UNPROCESSABLE.

// Domain errors reused across IAM use cases.
var (
	// ErrUserNotFound is returned when the target id/username does not exist.
	ErrUserNotFound = problem.ErrNotFound("用户不存在。")
	// ErrForbidden is the generic permission failure for protected targets.
	ErrForbidden = problem.ErrForbidden("没有权限执行该操作。")
	// ErrUsernameTaken maps the unique-index violation on lower(username).
	ErrUsernameTaken = problem.ErrConflict(problem.AlreadyExists, "用户名已被使用。")
	// ErrStudentIDTaken maps the unique-index violation on student_id.
	ErrStudentIDTaken = problem.ErrConflict(problem.AlreadyExists, "该学号已注册。")
	// ErrStudentIDImmutable is the 422 for admin attempts to rewrite student_id.
	ErrStudentIDImmutable = problem.ErrUnprocessable(
		"学号不可修改；如需纠正，请删除账号后重建并重新导入名单。")
	// ErrCannotModifySelf blocks self role/status changes (《用户与登录》 #2).
	ErrCannotModifySelf = problem.ErrForbidden("不能修改自己的角色或状态。")
	// ErrCannotModifyAdmin blocks changes to another ADMIN (《用户与登录》 #2).
	ErrCannotModifyAdmin = problem.ErrForbidden("不能修改其他管理员账号。")
	// ErrCannotDeleteSelf blocks self-deletion (《用户与登录》; 403 on the delete route).
	ErrCannotDeleteSelf = problem.ErrForbidden("不能删除自己的账号。")
	// ErrCannotDeleteAdmin blocks deleting another ADMIN (《用户与登录》; 403).
	ErrCannotDeleteAdmin = problem.ErrForbidden("不能删除其他管理员账号。")
)

// usernamePattern mirrors the iam.users CHECK constraint (《数据长什么样》).
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

// Name length bounds from 《数据长什么样》 (name text 1..64).
const (
	MinNameLen = 1
	MaxNameLen = 64
)

// ValidRole reports whether role is one of the four enum values.
func ValidRole(role string) bool {
	switch role {
	case RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher:
		return true
	}
	return false
}

// ValidStatus reports whether status is one of the four enum values.
func ValidStatus(status string) bool {
	switch status {
	case StatusActive, StatusLeft, StatusGraduated, StatusDisabled:
		return true
	}
	return false
}

// NormalizeName trims the display name (08 uses trim for roster matching).
func NormalizeName(name string) string { return strings.TrimSpace(name) }

// ValidateName enforces the 1..64 length rule.
func ValidateName(name string) error {
	length := len([]rune(NormalizeName(name)))
	if length < MinNameLen || length > MaxNameLen {
		return problem.ErrInvalid("姓名长度必须在 1..64 个字符之间。")
	}
	return nil
}

// ValidateUsername enforces the ^[A-Za-z0-9_]{3,32}$ rule.
func ValidateUsername(username string) error {
	if !usernamePattern.MatchString(strings.TrimSpace(username)) {
		return problem.ErrInvalid("用户名必须为 3..32 位字母、数字或下划线。")
	}
	return nil
}

// ValidateStudentID checks the canonical 10-digit form for callers that already
// hold a normalized value. The rule lives in internal/studentid (shared with ORG);
// this forwarder exists only so callers do not import the shared package directly.
func ValidateStudentID(studentID string) error {
	if err := studentid.ValidateCanonical(strings.TrimSpace(studentID)); err != nil {
		return problem.ErrInvalid(err.Error())
	}
	return nil
}

// ValidateRoleInput rejects unknown roles before they reach the DB CHECK.
func ValidateRoleInput(role string) error {
	if !ValidRole(role) {
		return problem.ErrInvalid("角色必须是 STUDENT/ASSISTANT/ADMIN/TEACHER 之一。")
	}
	return nil
}

// ValidateStatusInput rejects unknown statuses before they reach the DB CHECK.
func ValidateStatusInput(status string) error {
	if !ValidStatus(status) {
		return problem.ErrInvalid("状态必须是 ACTIVE/LEFT/GRADUATED/DISABLED 之一。")
	}
	return nil
}

// ValidateAvatarURL is a cheap sanity check (empty means "no avatar").
func ValidateAvatarURL(avatarURL string) error {
	if len(avatarURL) > 512 {
		return problem.ErrInvalid("头像地址过长（最多 512 字符）。")
	}
	return nil
}

// CheckAdminTargetRules enforces the protected-target rules of 《用户与登录》 #2.
//
//	actorID == targetID                -> 403 (cannot change own role/status)
//	actorRole == ADMIN && target ADMIN -> 403 (cannot modify another ADMIN)
//
// Only ADMIN may reach these use cases at all (authz users.role_status), so the
// actor role check here is defence in depth.
func CheckAdminTargetRules(actorID, actorRole, targetID, targetRole string) error {
	if actorRole != RoleAdmin {
		return ErrForbidden
	}
	if actorID == targetID {
		return ErrCannotModifySelf
	}
	if targetRole == RoleAdmin {
		return ErrCannotModifyAdmin
	}
	return nil
}

// CheckStudentIDUnchanged is the 422 guard for PATCH /api/users/{id}.
//
// 《用户与登录》 #2: 管理员不得改 student_id；纠正学号走删号重建+名单重导. A nil request
// value means "field absent" and is always allowed.
func CheckStudentIDUnchanged(current *string, requested *string) error {
	if requested == nil {
		return nil
	}
	if current == nil || strings.TrimSpace(*requested) != *current {
		return ErrStudentIDImmutable
	}
	return nil
}

// EnsureAssignableRole prevents promoting an account into ADMIN through the
// generic role switch without an explicit, audited decision: 《用户与登录》 allows
// the four roles, so ADMIN remains allowed but the caller MUST audit it.
func EnsureAssignableRole(role string) error { return ValidateRoleInput(role) }

// User is the login/session projection shared by repo and app.
//
// It lives in domain so the repo adapter and the use case agree on one shape
// without either importing the other (《代码怎么组织》 layering).
type User struct {
	ID             string
	Username       string
	Name           string
	Role           string
	Status         string
	PasswordHash   string
	SessionVersion int
	AvatarURL      string
	StudentID      *string

	// PasswordChangedAt is the "password was set by the user" marker.
	//
	// SEMANTICS (project owner decision, no DDL): NULL means the current
	// password was issued by a machine/administrator (seed bootstrap admin or
	// admin password reset) and the user MUST change it before using anything
	// else. A successful user-initiated change sets it to the change time.
	PasswordChangedAt   *time.Time
	PasswordChangeCount int
	IsTest              bool
	CreatedAt           time.Time
}

// MustChangePassword reports whether the account still uses a machine-issued
// password and therefore has to change it (see PasswordChangedAt semantics).
func (u User) MustChangePassword() bool { return u.PasswordChangedAt == nil }
