package app

// Manual roster correction and single-row deletion (《班级与名单》).
//
// These are the "fix one row" half of RosterAdminService: the row is replaced or
// removed, the claimed account keeps existing and only its membership projection
// is rewritten/cleared — all inside the caller's transaction.

import (
	"context"

	"jufe-algo/internal/org/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// StudentEdit is the whole-row replacement of a manual correction.
//
// The student number is not part of the payload: it is the primary key and can
// only be corrected by deleting the row and re-importing (《用户与登录》).
type StudentEdit struct {
	StudentID       string
	Name            string
	College         string
	Major           string
	AdminClassID    string // "" clears the column
	ElectiveClassID string
}

// UpdateStudent replaces one roster row, rewrites the claimed account's placement
// and (only when the name really changed) the account name, all in one transaction.
func (s *RosterAdminService) UpdateStudent(ctx context.Context, actor authz.Principal, in StudentEdit) (RosterStudentView, error) {
	next, err := s.normalizeEdit(ctx, in)
	if err != nil {
		return RosterStudentView{}, err
	}
	var previous domain.Student
	claimed := false
	nameSynced := false
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		current, found, err := s.students.GetForUpdate(ctx, next.StudentID)
		if err != nil {
			return err
		}
		if !found {
			return domain.NotFound("名单中未找到学号 %s 的记录", next.StudentID)
		}
		previous = current
		if err := s.placement.ReplaceStudent(ctx, next); err != nil {
			return err
		}
		userID, err := s.claimedUser(ctx, next.StudentID)
		if err != nil {
			return err
		}
		if userID == "" {
			return nil
		}
		claimed = true
		if err := s.placement.ReplacePlacement(ctx, userID, next); err != nil {
			return err
		}
		if previous.Name == next.Name || s.names == nil {
			return nil
		}
		nameSynced = true
		return s.names.SyncNamesFromRoster(ctx, map[string]string{userID: next.Name})
	})
	if err != nil {
		return RosterStudentView{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.student.update", "roster", next.StudentID,
		map[string]any{"changed": editChanges(previous, next), "claimed": claimed, "name_synced": nameSynced})
	return s.viewOne(ctx, next.StudentID)
}

// normalizeEdit validates the payload and resolves both class references: a
// missing/archived/mismatched class is UNPROCESSABLE (08 口径), not NOT_FOUND.
func (s *RosterAdminService) normalizeEdit(ctx context.Context, in StudentEdit) (domain.Student, error) {
	studentID, err := domain.ValidateStudentID(in.StudentID)
	if err != nil {
		return domain.Student{}, err
	}
	name, err := domain.ValidateStudentName(in.Name)
	if err != nil {
		return domain.Student{}, err
	}
	college, major, err := domain.ValidateCollegeMajor(in.College, in.Major)
	if err != nil {
		return domain.Student{}, err
	}
	adminClassID, err := s.editClass(ctx, in.AdminClassID, domain.ClassTypeAdmin, "行政班")
	if err != nil {
		return domain.Student{}, err
	}
	electiveClassID, err := s.editClass(ctx, in.ElectiveClassID, domain.ClassTypeElective, "选课班")
	if err != nil {
		return domain.Student{}, err
	}
	if err := domain.CheckAtLeastOneClass(adminClassID, electiveClassID); err != nil {
		return domain.Student{}, err
	}
	return domain.Student{StudentID: studentID, Name: name, College: college, Major: major,
		AdminClassID: adminClassID, ElectiveClassID: electiveClassID}, nil
}

// editClass resolves one class column of a manual edit.
func (s *RosterAdminService) editClass(ctx context.Context, classID, wantType, label string) (string, error) {
	if classID == "" {
		return "", nil
	}
	class, err := s.classes.Get(ctx, classID)
	if err != nil {
		if code, ok := domain.CodeOf(err); ok && code == domain.CodeNotFound {
			return "", domain.Unprocessable("%s不存在：%s", label, classID)
		}
		return "", err
	}
	if err := domain.CheckStudentClass(class, wantType); err != nil {
		return "", err
	}
	return class.ID, nil
}

// CreateStudent inserts one roster row (POST /api/roster-students, 《班级与名单》).
//
// Nothing is invented around the row: no account (accounts come from claim
// registration), no class (a typo must not mint a class), no import log (only a
// file import writes org.roster_imports). When the student number already has an
// account — the roster row was deleted while the account survived — the same
// transaction restores the membership projection and re-projects the roster name
// onto that account (roster is the single source of names, ADR-024).
func (s *RosterAdminService) CreateStudent(ctx context.Context, actor authz.Principal, in StudentEdit) (RosterStudentView, error) {
	next, err := s.normalizeEdit(ctx, in)
	if err != nil {
		return RosterStudentView{}, err
	}
	claimed := false
	nameSynced := false
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if _, found, err := s.students.GetForUpdate(ctx, next.StudentID); err != nil {
			return err
		} else if found {
			// Friendly 409 first; the primary key still catches a racing insert
			// (the repo maps 23505 to ALREADY_EXISTS as well).
			return domain.AlreadyExists("名单中已有学号 %s 的记录", next.StudentID)
		}
		if err := s.placement.InsertStudent(ctx, next); err != nil {
			return err
		}
		userID, err := s.claimedUser(ctx, next.StudentID)
		if err != nil {
			return err
		}
		if userID == "" {
			return nil
		}
		claimed = true
		if err := s.placement.ReplacePlacement(ctx, userID, next); err != nil {
			return err
		}
		if s.names == nil {
			return nil
		}
		nameSynced = true
		return s.names.SyncNamesFromRoster(ctx, map[string]string{userID: next.Name})
	})
	if err != nil {
		return RosterStudentView{}, err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.student.create", "roster", next.StudentID,
		map[string]any{
			"claimed": claimed, "name_synced": nameSynced,
			"has_admin_class": next.AdminClassID != "", "has_elective_class": next.ElectiveClassID != "",
		})
	return s.viewOne(ctx, next.StudentID)
}

// DeleteStudent removes one roster row; the claimed account survives detached.
func (s *RosterAdminService) DeleteStudent(ctx context.Context, actor authz.Principal, studentID string) error {
	id, err := domain.ValidateStudentID(studentID)
	if err != nil {
		return err
	}
	claimed := false
	var cleared int64
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		userID, err := s.deleteTarget(ctx, id)
		if err != nil {
			return err
		}
		claimed = userID != ""
		if _, err := s.placement.DeleteStudents(ctx, []string{id}); err != nil {
			return err
		}
		if userID == "" {
			return nil
		}
		cleared, err = s.placement.ClearPlacementsByUsers(ctx, []string{userID})
		return err
	})
	if err != nil {
		return err
	}
	writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.student.delete", "roster", id,
		map[string]any{"claimed": claimed, "memberships_cleared": cleared})
	return nil
}

// deleteTarget locks the row (404 when gone) and returns its account id.
func (s *RosterAdminService) deleteTarget(ctx context.Context, studentID string) (string, error) {
	if _, found, err := s.students.GetForUpdate(ctx, studentID); err != nil {
		return "", err
	} else if !found {
		return "", domain.NotFound("名单中未找到学号 %s 的记录", studentID)
	}
	return s.claimedUser(ctx, studentID)
}

// viewOne reloads one roster row after a write (fresh updated_at + projections).
func (s *RosterAdminService) viewOne(ctx context.Context, studentID string) (RosterStudentView, error) {
	rows, err := s.students.ListByIDs(ctx, []string{studentID})
	if err != nil {
		return RosterStudentView{}, err
	}
	views, err := s.views(ctx, rows)
	if err != nil {
		return RosterStudentView{}, err
	}
	if len(views) == 0 {
		return RosterStudentView{}, domain.NotFound("名单中未找到学号 %s 的记录", studentID)
	}
	return views[0], nil
}

// editChanges lists the fields a manual edit actually changed (audit detail).
func editChanges(previous, next domain.Student) []string {
	changed := make([]string, 0, 5)
	for _, field := range []struct {
		name     string
		previous string
		next     string
	}{
		{"name", previous.Name, next.Name},
		{"college", previous.College, next.College},
		{"major", previous.Major, next.Major},
		{"admin_class_id", previous.AdminClassID, next.AdminClassID},
		{"elective_class_id", previous.ElectiveClassID, next.ElectiveClassID},
	} {
		if field.previous != field.next {
			changed = append(changed, field.name)
		}
	}
	return changed
}
