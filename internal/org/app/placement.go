package app

import (
	"context"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/tx"
)

// PlacementService is the single writer of org.students' class columns and
// org.memberships. Roster import, claim registration, class merge and archiving
// all go through it; no other service writes those columns.
//
// It runs inside the caller's transaction (repos join the ambient tx through
// platform/db.Querier), so a failed import or merge rolls back as one unit.
type PlacementService struct {
	students StudentRepo
	members  MembershipRepo
}

// NewPlacementService wires the placement writer.
func NewPlacementService(students StudentRepo, members MembershipRepo) *PlacementService {
	return &PlacementService{students: students, members: members}
}

// UpsertOutcome describes what one roster row changed.
type UpsertOutcome string

// Outcomes reported by the import (they become the import log counters).
const (
	RowInserted  UpsertOutcome = "INSERTED"
	RowUpdated   UpsertOutcome = "UPDATED"
	RowUnchanged UpsertOutcome = "UNCHANGED"
)

// UpsertAdminStudent writes one ADMIN roster row: the name/college/major and the
// administrative class come from the file; empty college/major keep the stored
// value; the elective class is untouched.
func (p *PlacementService) UpsertAdminStudent(ctx context.Context, row domain.RosterRow, classID string) (UpsertOutcome, error) {
	current, found, err := p.students.GetForUpdate(ctx, row.StudentID)
	if err != nil {
		return "", err
	}
	if !found {
		err := p.students.Insert(ctx, domain.Student{
			StudentID: row.StudentID, Name: row.Name, College: row.College, Major: row.Major,
			AdminClassID: classID,
		})
		return RowInserted, err
	}
	next := current
	next.Name = row.Name
	if row.College != "" {
		next.College = row.College
	}
	if row.Major != "" {
		next.Major = row.Major
	}
	next.AdminClassID = classID
	if samePlacement(current, next) {
		return RowUnchanged, nil
	}
	return RowUpdated, p.students.UpdateAdmin(ctx, next)
}

// UpsertElectiveStudent writes one ELECTIVE roster row: only the elective class
// changes on an existing student; the name is written only when the student is
// new, and college/major/admin class stay as they are.
func (p *PlacementService) UpsertElectiveStudent(ctx context.Context, row domain.RosterRow, classID string) (UpsertOutcome, error) {
	current, found, err := p.students.GetForUpdate(ctx, row.StudentID)
	if err != nil {
		return "", err
	}
	if !found {
		err := p.students.Insert(ctx, domain.Student{
			StudentID: row.StudentID, Name: row.Name, ElectiveClassID: classID,
		})
		return RowInserted, err
	}
	if current.ElectiveClassID == classID {
		return RowUnchanged, nil
	}
	return RowUpdated, p.students.UpdateElective(ctx, row.StudentID, classID)
}

// InsertStudent writes one brand-new roster row with both class columns already
// set (admin single-row creation). The import path uses the kind-specific upserts
// instead, because a file may add either or both columns.
func (p *PlacementService) InsertStudent(ctx context.Context, student domain.Student) error {
	return p.students.Insert(ctx, student)
}

// StudentForClaim locks and returns the roster row for claim registration.
func (p *PlacementService) StudentForClaim(ctx context.Context, studentID string) (domain.Student, error) {
	student, found, err := p.students.GetForShare(ctx, studentID)
	if err != nil {
		return domain.Student{}, err
	}
	if !found {
		return domain.Student{}, domain.NotFound("名单中未找到学号 %s 的记录", studentID)
	}
	return student, nil
}

// PlaceUser writes the new account's membership from the roster row. Both class
// columns may be empty individually (a student can have only an elective class).
func (p *PlacementService) PlaceUser(ctx context.Context, userID string, student domain.Student) error {
	return p.members.Create(ctx, userID, student.AdminClassID, student.ElectiveClassID)
}

// SetAdminClass points an already claimed user at the imported administrative class.
func (p *PlacementService) SetAdminClass(ctx context.Context, userID, classID string) error {
	return p.members.SetAdmin(ctx, userID, classID)
}

// SetElectiveClass points an already claimed user at the imported elective class.
func (p *PlacementService) SetElectiveClass(ctx context.Context, userID, classID string) error {
	return p.members.SetElective(ctx, userID, classID)
}

// ReplaceStudent rewrites one roster row (admin correction: name/college/major
// and both class columns). The student number is the primary key and never moves.
func (p *PlacementService) ReplaceStudent(ctx context.Context, student domain.Student) error {
	return p.students.UpdateManual(ctx, student)
}

// DeleteStudents removes roster rows outright and reports how many disappeared.
// The caller clears the matching memberships in the same transaction.
func (p *PlacementService) DeleteStudents(ctx context.Context, studentIDs []string) (int64, error) {
	return p.students.DeleteByIDs(ctx, studentIDs)
}

// DetachStudents clears one class column on the given rows. The caller deletes the
// rows that would lose their last class first (ck_students_has_class).
func (p *PlacementService) DetachStudents(ctx context.Context, kind string, studentIDs []string) (int64, error) {
	if kind == domain.RosterKindElective {
		return p.students.DetachElectiveByIDs(ctx, studentIDs)
	}
	return p.students.DetachAdminByIDs(ctx, studentIDs)
}

// ReplacePlacement overwrites both membership columns of one claimed account
// (manual correction of an already claimed student).
func (p *PlacementService) ReplacePlacement(ctx context.Context, userID string, student domain.Student) error {
	return p.members.Create(ctx, userID, student.AdminClassID, student.ElectiveClassID)
}

// ClearPlacementByClass clears one membership column, optionally limited to one
// class. Rows stay: the account is detached, never deleted. Without a keyword the
// column-wide form also detaches members whose roster row is already gone, which
// is what makes the class archivable again (《班级与名单》).
func (p *PlacementService) ClearPlacementByClass(ctx context.Context, kind, classID string) (int64, error) {
	if kind == domain.RosterKindElective {
		return p.members.ClearElective(ctx, classID)
	}
	return p.members.ClearAdmin(ctx, classID)
}

// ClearPlacementByUsers clears one membership column for the given accounts
// (keyword-scoped cleanup: only the students the keyword actually matched).
func (p *PlacementService) ClearPlacementByUsers(ctx context.Context, kind string, userIDs []string) (int64, error) {
	if kind == domain.RosterKindElective {
		return p.members.ClearElectiveByUserIDs(ctx, userIDs)
	}
	return p.members.ClearAdminByUserIDs(ctx, userIDs)
}

// ClearPlacementsByUsers clears both membership columns of the given accounts
// (their roster rows were deleted; the accounts survive without a class).
func (p *PlacementService) ClearPlacementsByUsers(ctx context.Context, userIDs []string) (int64, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	admin, err := p.members.ClearAdminByUserIDs(ctx, userIDs)
	if err != nil {
		return 0, err
	}
	elective, err := p.members.ClearElectiveByUserIDs(ctx, userIDs)
	if err != nil {
		return 0, err
	}
	return admin + elective, nil
}

// ClassRefs counts the roster students and claimed members still pointing at a class.
func (p *PlacementService) ClassRefs(ctx context.Context, classType, classID string) (domain.ClassRefs, error) {
	students, err := p.countStudents(ctx, classType, classID)
	if err != nil {
		return domain.ClassRefs{}, err
	}
	members, err := p.countMembers(ctx, classType, classID)
	if err != nil {
		return domain.ClassRefs{}, err
	}
	return domain.ClassRefs{Students: students, Members: members}, nil
}

// MoveCounts reports how many rows a class merge moved.
type MoveCounts struct {
	Students int64
	Members  int64
}

// MoveClass repoints roster students and memberships from the source class to the
// target one. The caller archives the source afterwards (zero references).
func (p *PlacementService) MoveClass(ctx context.Context, classType, sourceID, targetID string) (MoveCounts, error) {
	var counts MoveCounts
	var err error
	if classType == domain.ClassTypeElective {
		counts.Students, err = p.students.MoveElective(ctx, sourceID, targetID)
		if err != nil {
			return MoveCounts{}, err
		}
		counts.Members, err = p.members.MoveElective(ctx, sourceID, targetID)
		return counts, err
	}
	counts.Students, err = p.students.MoveAdmin(ctx, sourceID, targetID)
	if err != nil {
		return MoveCounts{}, err
	}
	counts.Members, err = p.members.MoveAdmin(ctx, sourceID, targetID)
	return counts, err
}

func (p *PlacementService) countStudents(ctx context.Context, classType, classID string) (int64, error) {
	if classType == domain.ClassTypeElective {
		return p.students.CountElective(ctx, classID)
	}
	return p.students.CountAdmin(ctx, classID)
}

func (p *PlacementService) countMembers(ctx context.Context, classType, classID string) (int64, error) {
	if classType == domain.ClassTypeElective {
		return p.members.CountElective(ctx, classID)
	}
	return p.members.CountAdmin(ctx, classID)
}

func samePlacement(a, b domain.Student) bool {
	return a.StudentID == b.StudentID && a.Name == b.Name && a.College == b.College &&
		a.Major == b.Major && a.AdminClassID == b.AdminClassID && a.ElectiveClassID == b.ElectiveClassID
}

// ORG account-deletion purger (《用户与登录》: the eight domain purgers).
//
// IAM calls DeleteUserData inside its soft-delete transaction, so this code is
// DB-only and idempotent: deleting a missing membership is success. ORG is the
// only writer of org.memberships (ADR-019), hence the purge must live here.

// Purger removes one user's ORG rows.
type Purger struct {
	tx      tx.Runner
	members MembershipRepo
}

// NewPurger wires the account-deletion purger.
func NewPurger(tx tx.Runner, members MembershipRepo) *Purger {
	return &Purger{tx: tx, members: members}
}

// DeleteUserData removes the user's membership (both admin and elective class
// columns live on the same row) in the ambient transaction.
func (p *Purger) DeleteUserData(ctx context.Context, userID string) error {
	return p.tx.WithTx(ctx, func(txCtx context.Context) error {
		return p.members.Delete(txCtx, userID)
	})
}

// iam.app.Purger compile-time assertion (signature source of truth).
var _ iamapp.Purger = (*Purger)(nil)
