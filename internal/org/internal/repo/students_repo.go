package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
)

// StudentRepo implements app.StudentRepo on org.students.
type StudentRepo struct {
	src func(context.Context) orgrepo.DBTX
}

// NewStudentRepo binds the repo to a query source (pool or ambient tx).
func NewStudentRepo(src func(context.Context) orgrepo.DBTX) *StudentRepo {
	return &StudentRepo{src: src}
}

// q returns queries bound to the pool or the ambient transaction.
func (r *StudentRepo) q(ctx context.Context) *orgrepo.Queries {
	return orgrepo.New(r.src(ctx))
}

// GetForShare locks the student row for claim registration.
func (r *StudentRepo) GetForShare(ctx context.Context, studentID string) (domain.Student, bool, error) {
	row, err := r.q(ctx).GetStudentForShare(ctx, studentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Student{}, false, nil
	}
	if err != nil {
		return domain.Student{}, false, fmt.Errorf("org: get student for share: %w", err)
	}
	return toStudent(row), true, nil
}

// GetForUpdate locks the student row for import.
func (r *StudentRepo) GetForUpdate(ctx context.Context, studentID string) (domain.Student, bool, error) {
	row, err := r.q(ctx).GetStudentForUpdate(ctx, studentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Student{}, false, nil
	}
	if err != nil {
		return domain.Student{}, false, fmt.Errorf("org: get student for update: %w", err)
	}
	return toStudent(row), true, nil
}

// Insert creates one roster student.
func (r *StudentRepo) Insert(ctx context.Context, student domain.Student) error {
	adminClassID, err := optionalUUID(student.AdminClassID)
	if err != nil {
		return err
	}
	electiveClassID, err := optionalUUID(student.ElectiveClassID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).InsertStudent(ctx, orgrepo.InsertStudentParams{
		StudentID: student.StudentID, Name: student.Name, College: student.College, Major: student.Major,
		AdminClassID: adminClassID, ElectiveClassID: electiveClassID,
	}), "insert student")
}

// UpdateAdmin rewrites the ADMIN-owned fields of one student.
func (r *StudentRepo) UpdateAdmin(ctx context.Context, student domain.Student) error {
	adminClassID, err := parseUUID(student.AdminClassID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpdateStudentAdmin(ctx, orgrepo.UpdateStudentAdminParams{
		Name: student.Name, College: student.College, Major: student.Major,
		AdminClassID: adminClassID, StudentID: student.StudentID,
	}), "update student admin")
}

// UpdateElective rewrites the elective class of one student.
func (r *StudentRepo) UpdateElective(ctx context.Context, studentID, classID string) error {
	classUUID, err := parseUUID(classID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpdateStudentElective(ctx, orgrepo.UpdateStudentElectiveParams{
		ElectiveClassID: classUUID, StudentID: studentID,
	}), "update student elective")
}

// MoveAdmin repoints students' administrative class (class merge).
func (r *StudentRepo) MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error) {
	src, dst, err := parsePair(sourceID, targetID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).MoveAdminStudents(ctx, orgrepo.MoveAdminStudentsParams{TargetClassID: dst, SourceClassID: src})
	return n, wrapCount(err)
}

// MoveElective repoints students' elective class (class merge).
func (r *StudentRepo) MoveElective(ctx context.Context, sourceID, targetID string) (int64, error) {
	src, dst, err := parsePair(sourceID, targetID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).MoveElectiveStudents(ctx, orgrepo.MoveElectiveStudentsParams{TargetClassID: dst, SourceClassID: src})
	return n, wrapCount(err)
}

// CountAdmin counts roster students in an administrative class.
func (r *StudentRepo) CountAdmin(ctx context.Context, classID string) (int64, error) {
	id, err := parseUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).CountAdminStudents(ctx, id)
	return n, wrapCount(err)
}

// CountElective counts roster students in an elective class.
func (r *StudentRepo) CountElective(ctx context.Context, classID string) (int64, error) {
	id, err := parseUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).CountElectiveStudents(ctx, id)
	return n, wrapCount(err)
}

// ListByIDs returns the students for the given numbers (batch read).
func (r *StudentRepo) ListByIDs(ctx context.Context, studentIDs []string) ([]domain.Student, error) {
	if len(studentIDs) == 0 {
		return nil, nil
	}
	rows, err := r.q(ctx).ListStudentsByIDs(ctx, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("org: list students: %w", err)
	}
	out := make([]domain.Student, 0, len(rows))
	for _, row := range rows {
		out = append(out, toStudent(row))
	}
	return out, nil
}

// ListInScope returns the rows a browse page or a bulk cleanup covers.
//
// The keyword is escaped here so a "%" in an admin's input matches a literal
// character instead of widening the pattern.
func (r *StudentRepo) ListInScope(ctx context.Context, scope app.StudentScope) ([]domain.Student, error) {
	classID, err := optionalUUID(scope.ClassID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListStudentsInScope(ctx, orgrepo.ListStudentsInScopeParams{
		Kind:            optionalTextValue(scope.Kind),
		ClassID:         classID,
		Keyword:         optionalTextValue(escapeLike(scope.Keyword)),
		BeforeStudentID: optionalTextValue(scope.BeforeStudentID),
		PageSize:        pgtype.Int4{Int32: int32(scope.Limit), Valid: scope.Limit > 0},
	})
	if err != nil {
		return nil, fmt.Errorf("org: list students in scope: %w", err)
	}
	out := make([]domain.Student, 0, len(rows))
	for _, row := range rows {
		out = append(out, toStudent(row))
	}
	return out, nil
}

// UpdateManual rewrites one roster row (admin correction).
func (r *StudentRepo) UpdateManual(ctx context.Context, student domain.Student) error {
	adminClassID, err := optionalUUID(student.AdminClassID)
	if err != nil {
		return err
	}
	electiveClassID, err := optionalUUID(student.ElectiveClassID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpdateStudentManual(ctx, orgrepo.UpdateStudentManualParams{
		Name: student.Name, College: student.College, Major: student.Major,
		AdminClassID: adminClassID, ElectiveClassID: electiveClassID, StudentID: student.StudentID,
	}), "update student manual")
}

// DeleteByIDs physically removes roster rows.
func (r *StudentRepo) DeleteByIDs(ctx context.Context, studentIDs []string) (int64, error) {
	if len(studentIDs) == 0 {
		return 0, nil
	}
	n, err := r.q(ctx).DeleteStudentsByIDs(ctx, studentIDs)
	return n, wrapCount(err)
}

// DetachAdminByIDs clears the administrative class on the given rows.
func (r *StudentRepo) DetachAdminByIDs(ctx context.Context, studentIDs []string) (int64, error) {
	if len(studentIDs) == 0 {
		return 0, nil
	}
	n, err := r.q(ctx).DetachAdminClassesByIDs(ctx, studentIDs)
	return n, wrapCount(err)
}

// DetachElectiveByIDs clears the elective class on the given rows.
func (r *StudentRepo) DetachElectiveByIDs(ctx context.Context, studentIDs []string) (int64, error) {
	if len(studentIDs) == 0 {
		return 0, nil
	}
	n, err := r.q(ctx).DetachElectiveClassesByIDs(ctx, studentIDs)
	return n, wrapCount(err)
}

// escapeLike escapes the SQL LIKE metacharacters so a keyword is literal.
//
// It lives in the repo — the single choke point of ListStudentsInScope — rather
// than at each call site, so the browse page and the destructive clear cannot
// drift apart (same semantics as team's app-level helper; the query declares
// ESCAPE '\' so the escape character never depends on the server default).
func escapeLike(raw string) string {
	if raw == "" {
		return ""
	}
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(raw)
}

// optionalTextValue renders a nullable text parameter ("" -> NULL).
func optionalTextValue(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

func toStudent(row orgrepo.OrgStudent) domain.Student {
	return domain.Student{
		StudentID: row.StudentID, Name: row.Name, College: row.College, Major: row.Major,
		AdminClassID: uuidPtrString(row.AdminClassID), ElectiveClassID: uuidPtrString(row.ElectiveClassID),
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func optionalUUID(raw string) (*uuid.UUID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := parseUUID(raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func parsePair(sourceID, targetID string) (uuid.UUID, uuid.UUID, error) {
	src, err := parseUUID(sourceID)
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, err
	}
	dst, err := parseUUID(targetID)
	if err != nil {
		return uuid.UUID{}, uuid.UUID{}, err
	}
	return src, dst, nil
}

// app.StudentRepo assertion.
var _ app.StudentRepo = (*StudentRepo)(nil)

// parseUUID converts a string id to the uuid.UUID sqlc expects for query params.
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("org: invalid uuid %q: %w", id, err)
	}
	return parsed, nil
}

// uuidString renders a non-null uuid column.
func uuidString(id uuid.UUID) string { return id.String() }

// parseUUIDs converts a string id list, rejecting a malformed id instead of
// silently dropping it: a roster write must not half-apply.
func parseUUIDs(ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		id, err := parseUUID(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// uuidPtrString renders a nullable uuid column ("" when NULL).
func uuidPtrString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}
