// Class rules (W2-09): type/name validation, uniqueness shape and the
// archive/restore/merge invariants from 《班级与名单》

package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Class types and statuses mirroring the CHECK constraints in 《数据长什么样》
const (
	ClassTypeAdmin    = "ADMIN"
	ClassTypeElective = "ELECTIVE"

	ClassStatusActive   = "ACTIVE"
	ClassStatusArchived = "ARCHIVED"
)

// Class is the class projection used by use cases and the Reader.
type Class struct {
	ID      string
	Type    string
	Name    string
	College string
	Major   string
	Status  string
	// MemberCount is the contract's Class.member_count: org.students rows that
	// reference this class through the column of its type (ADMIN ->
	// admin_class_id, ELECTIVE -> elective_class_id). It counts unclaimed roster
	// students too, so it is the "has members, cannot archive" cardinality; it is
	// NOT the claimed-account count from org.memberships.
	MemberCount int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// IsActive reports whether the class can receive members/merges.
func (c Class) IsActive() bool { return c.Status == ClassStatusActive }

// ValidateClassType normalizes and validates the class type.
func ValidateClassType(raw string) (string, error) {
	t := strings.ToUpper(strings.TrimSpace(raw))
	switch t {
	case ClassTypeAdmin, ClassTypeElective:
		return t, nil
	default:
		return "", InvalidArgument("班级类型必须是 ADMIN 或 ELECTIVE，收到 %q", raw)
	}
}

// ValidateClassName trims and validates the 1..128 rune rule (《数据长什么样》).
func ValidateClassName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", InvalidArgument("班级名称不能为空")
	}
	if utf8.RuneCountInString(name) > 128 {
		return "", InvalidArgument("班级名称超过 128 个字符")
	}
	return name, nil
}

// ValidateCollegeMajor applies the same trim + length cap to the optional
// college/major columns (both NOT NULL DEFAULT ” in the schema).
func ValidateCollegeMajor(college, major string) (string, string, error) {
	c := strings.TrimSpace(college)
	m := strings.TrimSpace(major)
	if utf8.RuneCountInString(c) > 128 || utf8.RuneCountInString(m) > 128 {
		return "", "", InvalidArgument("学院/专业超过 128 个字符")
	}
	return c, m, nil
}

// ClassRefs counts the rows that still point at one class.
type ClassRefs struct {
	Students int64 // org.students rows in this class column
	Members  int64 // org.memberships rows in this class column
}

// CheckArchiveRefs blocks archiving a class that is still referenced by roster
// students or claimed members (《班级与名单》 #2: 409, transfer or merge first).
// Both counts matter: a class full of unclaimed students cannot be archived,
// otherwise those students could never claim again.
func CheckArchiveRefs(refs ClassRefs) error {
	if refs.Students > 0 || refs.Members > 0 {
		return FailedPrecondition("班级仍有 %d 名名单学生、%d 名已认领成员，请先转班或合并后再归档",
			refs.Students, refs.Members)
	}
	return nil
}

// CheckMerge validates a class merge (《班级与名单》 #3):
// same type, target ACTIVE, source != target.
func CheckMerge(source, target Class) error {
	if source.ID == target.ID {
		return FailedPrecondition("源班级与目标班级不能相同")
	}
	if !source.IsActive() {
		// 已归档的源班不能再次合并（重复合并 -> 409，《班级与名单》 #3）。
		return FailedPrecondition("源班级已归档，不能再次合并")
	}
	if source.Type != target.Type {
		return FailedPrecondition("只能合并同类型班级（%s -> %s）", source.Type, target.Type)
	}
	if !target.IsActive() {
		return FailedPrecondition("目标班级已归档，不能作为合并目标")
	}
	return nil
}

// CheckDelete blocks physical deletion; classes are archived instead
// (《班级与名单》 #2). Kept as an explicit rule so a future "hard delete" endpoint
// cannot be added without touching this decision.
func CheckDelete() error {
	return FailedPrecondition("班级只能归档（status=ARCHIVED），不支持物理删除")
}

// RestoreDecision reports whether creating a class with the same (type, name)
// should revive the ARCHIVED row instead of inserting a new one (《班级与名单》 #1).
func RestoreDecision(existing *Class) (restore bool) {
	return existing != nil && !existing.IsActive()
}
