package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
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
	return toClassDetail(row), nil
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

// List returns classes filtered by type/status and ordered by (name, id), using
// an exclusive (name, id) keyset cursor. Limit is passed through unchanged so
// the use case can fetch limit+1 and detect a next page; Limit 0 means all rows
// (internal callers such as ranking snapshots and roster class lookup).
func (r *ClassRepo) List(ctx context.Context, filter app.ClassListFilter) ([]domain.Class, error) {
	params := orgrepo.ListClassesParams{
		Type:   optionalText(filter.Type),
		Status: optionalText(filter.Status),
	}
	if filter.Limit > 0 {
		params.Limit = pgtype.Int4{Int32: int32(filter.Limit), Valid: true}
	}
	if filter.After != nil {
		if filter.After.Name == "" {
			return nil, domain.InvalidArgument("cursor 非法。")
		}
		afterID, err := uuid.Parse(filter.After.ID)
		if err != nil {
			return nil, domain.InvalidArgument("cursor 非法。")
		}
		params.AfterName = optionalText(filter.After.Name)
		params.AfterID = &afterID
	}
	rows, err := r.q(ctx).ListClasses(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("org: list classes: %w", err)
	}
	out := make([]domain.Class, 0, len(rows))
	for _, row := range rows {
		out = append(out, toClassListed(row))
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

func toClass(row orgrepo.OrgClass) domain.Class {
	return toClassCounted(row.ID, row.Type, row.Name, row.College, row.Major, row.Status, 0,
		row.CreatedAt, row.UpdatedAt)
}

// toClassListed maps one ListClasses row (member_count from its aggregate).
func toClassListed(row orgrepo.ListClassesRow) domain.Class {
	return toClassCounted(row.ID, row.Type, row.Name, row.College, row.Major, row.Status,
		row.MemberCount, row.CreatedAt, row.UpdatedAt)
}

// toClassDetail maps one GetClassByID row (member_count from its aggregate).
func toClassDetail(row orgrepo.GetClassByIDRow) domain.Class {
	return toClassCounted(row.ID, row.Type, row.Name, row.College, row.Major, row.Status,
		row.MemberCount, row.CreatedAt, row.UpdatedAt)
}

// toClassCounted maps the columns org.classes shares with every row shape.
//
// Write queries (Create/Update/SetStatus) do not aggregate students; callers
// that expose them fill MemberCount from the read they already did in the same
// transaction (app.ClassService.Update).
func toClassCounted(id uuid.UUID, classType, name, college, major, status string,
	memberCount int64, createdAt, updatedAt time.Time) domain.Class {
	return domain.Class{
		ID: uuidString(id), Type: classType, Name: name,
		College: college, Major: major, Status: status,
		MemberCount: int(memberCount),
		CreatedAt:   createdAt, UpdatedAt: updatedAt,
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
