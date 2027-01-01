package app

// Bulk roster cleanup (《班级与名单》): the only way to undo a bad import, because the
// import log keeps counts only (no row-level snapshot, no before-image). A cleanup
// therefore acts on the CURRENT roster, scoped to one kind (+ optional class and
// keyword), and never deletes accounts, classes or import history.

import (
	"context"

	"jufe-algo/internal/org/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// ClearInput is one bulk cleanup request (private.yaml#/postRosterClear).
//
// ClassID and Keyword are optional; Kind picks the class column and Mode picks
// between detaching that column and deleting the matched rows.
type ClearInput struct {
	Kind    string
	ClassID string
	Keyword string
	Mode    string
	DryRun  bool
}

// ClearResult is the count set returned to the admin (identical for dry runs).
type ClearResult struct {
	Kind               string
	ClassID            string
	Keyword            string
	Mode               string
	DryRun             bool
	MatchedRows        int
	DetachedRows       int
	DeletedRows        int
	MembershipsCleared int64
	ClaimedRows        int
}

// Clear detaches one placement column or deletes the matched roster rows.
//
// It runs under the import advisory lock so a cleanup can never interleave with
// an upload; dry_run reads inside the same transaction and writes nothing.
func (s *RosterAdminService) Clear(ctx context.Context, actor authz.Principal, in ClearInput) (ClearResult, error) {
	scope, normalized, err := s.resolveClear(ctx, in)
	if err != nil {
		return ClearResult{}, err
	}
	result := ClearResult{Kind: normalized.Kind, ClassID: normalized.ClassID,
		Keyword: normalized.Keyword, Mode: normalized.Mode, DryRun: normalized.DryRun}
	err = s.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := s.imports.AcquireLock(ctx); err != nil {
			return err
		}
		return s.applyClear(ctx, normalized, scope, &result)
	})
	if err != nil {
		return ClearResult{}, err
	}
	if !result.DryRun {
		writeAudit(ctx, s.logger, s.audit, actor, "admin.roster.clear", "roster", clearTargetID(result),
			clearAuditDetail(result))
	}
	return result, nil
}

// resolveClear validates the request and resolves the class scope: an archived
// class is FAILED_PRECONDITION (409, it must have zero references anyway) and a
// class whose type does not match the kind is UNPROCESSABLE (422).
func (s *RosterAdminService) resolveClear(ctx context.Context, in ClearInput) (StudentScope, ClearInput, error) {
	kind, err := domain.ValidateRosterKind(in.Kind)
	if err != nil {
		return StudentScope{}, ClearInput{}, err
	}
	mode, err := domain.ValidateClearMode(in.Mode)
	if err != nil {
		return StudentScope{}, ClearInput{}, err
	}
	keyword, err := domain.ValidateRosterKeyword(in.Keyword)
	if err != nil {
		return StudentScope{}, ClearInput{}, err
	}
	normalized := ClearInput{Kind: kind, Mode: mode, Keyword: keyword, DryRun: in.DryRun}
	scope := StudentScope{Kind: kind, Keyword: keyword}
	if in.ClassID == "" {
		return scope, normalized, nil
	}
	class, err := s.classes.Get(ctx, in.ClassID)
	if err != nil {
		return StudentScope{}, ClearInput{}, err // missing class -> NOT_FOUND
	}
	if !class.IsActive() {
		return StudentScope{}, ClearInput{}, domain.FailedPrecondition(
			"班级 %q 已归档（归档班必为 0 引用），无需清空", class.Name)
	}
	if class.Type != kind {
		return StudentScope{}, ClearInput{}, domain.Unprocessable(
			"班级 %q 的类型是 %s，与名单类型 %s 不一致", class.Name, class.Type, kind)
	}
	normalized.ClassID = class.ID
	scope.ClassID = class.ID
	return scope, normalized, nil
}

// applyClear reads the matched rows and (unless this is a dry run) rewrites them.
func (s *RosterAdminService) applyClear(ctx context.Context, in ClearInput, scope StudentScope, result *ClearResult) error {
	students, err := s.students.ListInScope(ctx, scope)
	if err != nil {
		return err
	}
	result.MatchedRows = len(students)
	users, err := s.claimedUsers(ctx, studentIDsOf(students))
	if err != nil {
		return err
	}
	result.ClaimedRows = len(users)
	deleteIDs, detachIDs := partitionScope(in, students)
	if in.DryRun {
		result.DeletedRows = len(deleteIDs)
		result.DetachedRows = len(detachIDs)
		result.MembershipsCleared, err = s.predictMemberships(ctx, in, users)
		return err
	}
	if err := s.writeClear(ctx, in, deleteIDs, detachIDs, users, result); err != nil {
		return err
	}
	return nil
}

// writeClear deletes first and detaches afterwards: detaching a row that would be
// left without any class would violate ck_students_has_class.
func (s *RosterAdminService) writeClear(ctx context.Context, in ClearInput,
	deleteIDs, detachIDs []string, users map[string]string, result *ClearResult) error {
	deleted, err := s.placement.DeleteStudents(ctx, deleteIDs)
	if err != nil {
		return err
	}
	result.DeletedRows = int(deleted)
	detached, err := s.placement.DetachStudents(ctx, in.Kind, detachIDs)
	if err != nil {
		return err
	}
	result.DetachedRows = int(detached)
	result.MembershipsCleared, err = s.clearMemberships(ctx, in, users)
	return err
}

// partitionScope splits the matched rows into "delete now" and "detach".
//
// DELETE_ROWS deletes every match. DETACH keeps the rows that still have the other
// class and deletes the rows that would be left empty (the CHECK forbids that).
func partitionScope(in ClearInput, students []domain.Student) (deleteIDs, detachIDs []string) {
	deleteIDs = make([]string, 0, len(students))
	detachIDs = make([]string, 0, len(students))
	for _, student := range students {
		if in.Mode == domain.RosterClearDeleteRows || losesLastClass(in.Kind, student) {
			deleteIDs = append(deleteIDs, student.StudentID)
			continue
		}
		detachIDs = append(detachIDs, student.StudentID)
	}
	return deleteIDs, detachIDs
}

// losesLastClass reports whether detaching the kind's column empties the row.
func losesLastClass(kind string, student domain.Student) bool {
	if kind == domain.RosterKindElective {
		return !student.AdminClass()
	}
	return !student.ElectiveClass()
}

// clearMemberships detaches the claimed accounts' projection.
//
// Scope rule: a class-wide detach without a keyword clears the whole column (it
// must also detach members whose roster row is already gone, otherwise the class
// could never be archived); a keyword scope only clears the matched students.
func (s *RosterAdminService) clearMemberships(ctx context.Context, in ClearInput, users map[string]string) (int64, error) {
	userIDs := userIDsOf(users)
	if in.Mode == domain.RosterClearDeleteRows {
		return s.placement.ClearPlacementsByUsers(ctx, userIDs)
	}
	if in.Keyword != "" {
		return s.placement.ClearPlacementByUsers(ctx, in.Kind, userIDs)
	}
	return s.placement.ClearPlacementByClass(ctx, in.Kind, in.ClassID)
}

// predictMemberships computes the dry-run count without writing anything.
func (s *RosterAdminService) predictMemberships(ctx context.Context, in ClearInput, users map[string]string) (int64, error) {
	claimed := make(map[string]bool, len(users))
	for _, userID := range users {
		claimed[userID] = true
	}
	memberships, err := s.memberships.ListAll(ctx)
	if err != nil {
		return 0, err
	}
	var planned int64
	for _, membership := range memberships {
		planned += plannedColumns(in, membership, claimed)
	}
	return planned, nil
}

// plannedColumns counts the membership columns one row would lose.
func plannedColumns(in ClearInput, membership Membership, claimed map[string]bool) int64 {
	if in.Mode == domain.RosterClearDeleteRows {
		if !claimed[membership.UserID] {
			return 0
		}
		return columnSet(membership.AdminClassID) + columnSet(membership.ElectiveClassID)
	}
	if in.Keyword != "" && !claimed[membership.UserID] {
		return 0
	}
	classID := membership.AdminClassID
	if in.Kind == domain.RosterKindElective {
		classID = membership.ElectiveClassID
	}
	if classID == "" || (in.ClassID != "" && classID != in.ClassID) {
		return 0
	}
	return 1
}

// columnSet reports whether one membership column currently points at a class.
func columnSet(classID string) int64 {
	if classID == "" {
		return 0
	}
	return 1
}

// clearTargetID names the audit target: the class when scoped to one, else the kind.
func clearTargetID(result ClearResult) string {
	if result.ClassID != "" {
		return result.ClassID
	}
	return result.Kind
}

// clearAuditDetail is the audit payload: scope + counts only, never a name.
func clearAuditDetail(result ClearResult) map[string]any {
	return map[string]any{
		"kind": result.Kind, "class_id": result.ClassID, "keyword": result.Keyword,
		"mode": result.Mode, "dry_run": result.DryRun,
		"matched": result.MatchedRows, "detached": result.DetachedRows, "deleted": result.DeletedRows,
		"memberships_cleared": result.MembershipsCleared, "claimed": result.ClaimedRows,
	}
}
