package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
)

// ClassRepo implements app.ClassRepo on org.classes.
type ClassRepo struct {
	src func(context.Context) orgrepo.DBTX
}

// NewClassRepo binds the repo to a query source (pool or ambient tx).
func NewClassRepo(src func(context.Context) orgrepo.DBTX) *ClassRepo {
	return &ClassRepo{src: src}
}

// q returns queries bound to the pool or the ambient transaction.
func (r *ClassRepo) q(ctx context.Context) *orgrepo.Queries {
	return orgrepo.New(r.src(ctx))
}

// Create inserts a class.
func (r *ClassRepo) Create(ctx context.Context, class domain.Class) (domain.Class, error) {
	id, err := parseUUID(class.ID)
	if err != nil {
		return domain.Class{}, err
	}
	row, err := r.q(ctx).CreateClass(ctx, orgrepo.CreateClassParams{
		ID: id, Type: class.Type, Name: class.Name, College: class.College, Major: class.Major,
	})
	if err != nil {
		return domain.Class{}, mapError(err, "create class")
	}
	return toClass(row), nil
}

// Get loads a class by id; missing rows become domain.NotFound.
func (r *ClassRepo) Get(ctx context.Context, id string) (domain.Class, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Class{}, err
	}
	row, err := r.q(ctx).GetClassByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	if err != nil {
		return domain.Class{}, fmt.Errorf("org: get class: %w", err)
	}
	return toClass(row), nil
}

// GetByTypeAndName finds an ACTIVE-preferred class by (type, lower(name)).
func (r *ClassRepo) GetByTypeAndName(ctx context.Context, classType, name string) (domain.Class, bool, error) {
	row, err := r.q(ctx).GetClassByTypeAndName(ctx, orgrepo.GetClassByTypeAndNameParams{Type: classType, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Class{}, false, nil
	}
	if err != nil {
		return domain.Class{}, false, fmt.Errorf("org: get class by name: %w", err)
	}
	return toClass(row), true, nil
}

// List returns classes filtered by optional type/status.
func (r *ClassRepo) List(ctx context.Context, classType, status string) ([]domain.Class, error) {
	rows, err := r.q(ctx).ListClasses(ctx, orgrepo.ListClassesParams{
		Type:   optionalText(classType),
		Status: optionalText(status),
	})
	if err != nil {
		return nil, fmt.Errorf("org: list classes: %w", err)
	}
	out := make([]domain.Class, 0, len(rows))
	for _, row := range rows {
		out = append(out, toClass(row))
	}
	return out, nil
}

// Update writes name/college/major (type is immutable).
func (r *ClassRepo) Update(ctx context.Context, id, name, college, major string) (domain.Class, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Class{}, err
	}
	row, err := r.q(ctx).UpdateClass(ctx, orgrepo.UpdateClassParams{ID: uid, Name: name, College: college, Major: major})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	if err != nil {
		return domain.Class{}, mapError(err, "update class")
	}
	return toClass(row), nil
}

// SetStatus archives or restores a class.
func (r *ClassRepo) SetStatus(ctx context.Context, id, status string) (domain.Class, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Class{}, err
	}
	row, err := r.q(ctx).UpdateClassStatus(ctx, orgrepo.UpdateClassStatusParams{ID: uid, Status: status})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Class{}, domain.NotFound("班级不存在")
	}
	if err != nil {
		return domain.Class{}, mapError(err, "update class status")
	}
	return toClass(row), nil
}

// CountMembers counts memberships referencing the class in the given role column.
func (r *ClassRepo) CountMembers(ctx context.Context, classID, classType string) (int, error) {
	uid, err := parseUUID(classID)
	if err != nil {
		return 0, err
	}
	if classType == domain.ClassTypeElective {
		n, err := r.q(ctx).CountElectiveMembers(ctx, uid)
		return int(n), wrapCount(err)
	}
	n, err := r.q(ctx).CountAdminMembers(ctx, uid)
	return int(n), wrapCount(err)
}

// MoveMembers repoints memberships from source to target (merge).
func (r *ClassRepo) MoveMembers(ctx context.Context, sourceID, targetID, classType string) (int64, error) {
	src, err := parseUUID(sourceID)
	if err != nil {
		return 0, err
	}
	dst, err := parseUUID(targetID)
	if err != nil {
		return 0, err
	}
	if classType == domain.ClassTypeElective {
		n, err := r.q(ctx).MoveElectiveMemberships(ctx, orgrepo.MoveElectiveMembershipsParams{
			SourceClassID: src, TargetClassID: dst,
		})
		return n, wrapCount(err)
	}
	n, err := r.q(ctx).MoveAdminMemberships(ctx, orgrepo.MoveAdminMembershipsParams{
		SourceClassID: src, TargetClassID: dst,
	})
	return n, wrapCount(err)
}

func toClass(row orgrepo.OrgClass) domain.Class {
	return domain.Class{
		ID: uuidString(row.ID), Type: row.Type, Name: row.Name,
		College: row.College, Major: row.Major, Status: row.Status,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func optionalText(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: value != ""}
}

func wrapCount(err error) error {
	if err != nil {
		return fmt.Errorf("org: membership count/move: %w", err)
	}
	return nil
}

// app.ClassRepo assertion.
var _ app.ClassRepo = (*ClassRepo)(nil)
