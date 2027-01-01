package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	orgrepo "jufe-algo/internal/org/internal/repo/db"
)

// MembershipRepo implements app.MembershipRepo on org.memberships.
type MembershipRepo struct {
	src func(context.Context) orgrepo.DBTX
}

// NewMembershipRepo binds the repo to a query source (pool or ambient tx).
func NewMembershipRepo(src func(context.Context) orgrepo.DBTX) *MembershipRepo {
	return &MembershipRepo{src: src}
}

// q returns queries bound to the pool or the ambient transaction.
func (r *MembershipRepo) q(ctx context.Context) *orgrepo.Queries {
	return orgrepo.New(r.src(ctx))
}

// Get returns the user's membership; missing rows report ok=false.
func (r *MembershipRepo) Get(ctx context.Context, userID string) (app.Membership, bool, error) {
	uid, err := parseUUID(userID)
	if err != nil {
		return app.Membership{}, false, err
	}
	row, err := r.q(ctx).GetMembership(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Membership{}, false, nil
	}
	if err != nil {
		return app.Membership{}, false, fmt.Errorf("org: get membership: %w", err)
	}
	return toMembership(row), true, nil
}

// Create writes both class columns for one user (claim registration).
func (r *MembershipRepo) Create(ctx context.Context, userID, adminClassID, electiveClassID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	adminID, err := optionalUUID(adminClassID)
	if err != nil {
		return err
	}
	electiveID, err := optionalUUID(electiveClassID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).CreateMembership(ctx, orgrepo.CreateMembershipParams{
		UserID: uid, AdminClassID: adminID, ElectiveClassID: electiveID,
	}), "create membership")
}

// SetAdmin sets the administrative class, preserving the elective one.
func (r *MembershipRepo) SetAdmin(ctx context.Context, userID, classID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	cid, err := parseUUID(classID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpsertAdminMembership(ctx, orgrepo.UpsertAdminMembershipParams{
		UserID: uid, ClassID: cid,
	}), "upsert admin membership")
}

// SetElective sets the elective class, preserving the administrative one.
func (r *MembershipRepo) SetElective(ctx context.Context, userID, classID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	cid, err := parseUUID(classID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpsertElectiveMembership(ctx, orgrepo.UpsertElectiveMembershipParams{
		UserID: uid, ClassID: cid,
	}), "upsert elective membership")
}

// MoveAdmin repoints administrative memberships (class merge).
func (r *MembershipRepo) MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error) {
	src, dst, err := parsePair(sourceID, targetID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).MoveAdminMemberships(ctx, orgrepo.MoveAdminMembershipsParams{
		SourceClassID: src, TargetClassID: dst,
	})
	return n, wrapCount(err)
}

// MoveElective repoints elective memberships (class merge).
func (r *MembershipRepo) MoveElective(ctx context.Context, sourceID, targetID string) (int64, error) {
	src, dst, err := parsePair(sourceID, targetID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).MoveElectiveMemberships(ctx, orgrepo.MoveElectiveMembershipsParams{
		SourceClassID: src, TargetClassID: dst,
	})
	return n, wrapCount(err)
}

// Delete removes a user's membership (account purge).
func (r *MembershipRepo) Delete(ctx context.Context, userID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).DeleteMembership(ctx, uid), "delete membership")
}

// ListByClass returns member user ids for the given class role column.
func (r *MembershipRepo) ListByClass(ctx context.Context, classID, classType string) ([]string, error) {
	cid, err := parseUUID(classID)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	var listErr error
	if classType == domain.ClassTypeElective {
		ids, listErr = r.q(ctx).ListMembersByElectiveClass(ctx, cid)
		if listErr != nil {
			return nil, fmt.Errorf("org: list elective members: %w", listErr)
		}
	} else {
		ids, listErr = r.q(ctx).ListMembersByAdminClass(ctx, cid)
		if listErr != nil {
			return nil, fmt.Errorf("org: list admin members: %w", listErr)
		}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, uuidString(id))
	}
	return out, nil
}

// ListAll returns every membership (Reader / ranking snapshot).
func (r *MembershipRepo) ListAll(ctx context.Context) ([]app.Membership, error) {
	rows, err := r.q(ctx).ListMemberships(ctx)
	if err != nil {
		return nil, fmt.Errorf("org: list memberships: %w", err)
	}
	out := make([]app.Membership, 0, len(rows))
	for _, row := range rows {
		out = append(out, toMembership(row))
	}
	return out, nil
}

// CountAdmin counts memberships in an administrative class.
func (r *MembershipRepo) CountAdmin(ctx context.Context, classID string) (int64, error) {
	cid, err := parseUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).CountAdminMembers(ctx, cid)
	return n, wrapCount(err)
}

// CountElective counts memberships in an elective class.
func (r *MembershipRepo) CountElective(ctx context.Context, classID string) (int64, error) {
	cid, err := parseUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).CountElectiveMembers(ctx, cid)
	return n, wrapCount(err)
}

// ClearAdmin clears the administrative class column (membership row kept).
func (r *MembershipRepo) ClearAdmin(ctx context.Context, classID string) (int64, error) {
	id, err := optionalUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).ClearAdminMemberships(ctx, id)
	return n, wrapCount(err)
}

// ClearElective clears the elective class column (membership row kept).
func (r *MembershipRepo) ClearElective(ctx context.Context, classID string) (int64, error) {
	id, err := optionalUUID(classID)
	if err != nil {
		return 0, err
	}
	n, err := r.q(ctx).ClearElectiveMemberships(ctx, id)
	return n, wrapCount(err)
}

// ClearAdminByUserIDs clears the administrative class of the given accounts.
func (r *MembershipRepo) ClearAdminByUserIDs(ctx context.Context, userIDs []string) (int64, error) {
	ids, err := parseUUIDs(userIDs)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	n, err := r.q(ctx).ClearAdminMembershipsByUserIDs(ctx, ids)
	return n, wrapCount(err)
}

// ClearElectiveByUserIDs clears the elective class of the given accounts.
func (r *MembershipRepo) ClearElectiveByUserIDs(ctx context.Context, userIDs []string) (int64, error) {
	ids, err := parseUUIDs(userIDs)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	n, err := r.q(ctx).ClearElectiveMembershipsByUserIDs(ctx, ids)
	return n, wrapCount(err)
}

func toMembership(row orgrepo.OrgMembership) app.Membership {
	return app.Membership{
		UserID:          uuidString(row.UserID),
		AdminClassID:    uuidPtrString(row.AdminClassID),
		ElectiveClassID: uuidPtrString(row.ElectiveClassID),
		UpdatedAt:       row.UpdatedAt,
	}
}

// app.MembershipRepo assertion.
var _ app.MembershipRepo = (*MembershipRepo)(nil)

// mapError translates a PostgreSQL unique/foreign-key violation into a domain
// error so use cases can decide 409/422 without importing pgx.
//
// 23505 unique_violation -> ALREADY_EXISTS
// 23503 foreign_key_violation -> FAILED_PRECONDITION
func mapError(err error, op string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.AlreadyExists("数据已存在（%s）", op)
		case "23503":
			return domain.FailedPrecondition("引用的数据不存在（%s）", op)
		}
	}
	return fmt.Errorf("org: %s: %w", op, err)
}
