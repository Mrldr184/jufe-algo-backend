package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
