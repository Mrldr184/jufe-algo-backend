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

// UpsertAdmin sets the administrative class, preserving the elective one.
func (r *MembershipRepo) UpsertAdmin(ctx context.Context, userID, classID, batchID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	cid, err := parseUUID(classID)
	if err != nil {
		return err
	}
	bid, err := parseUUID(batchID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpsertAdminMembership(ctx, orgrepo.UpsertAdminMembershipParams{
		UserID: uid, ClassID: cid, BatchID: bid,
	}), "upsert admin membership")
}

// UpsertElective sets the elective class, preserving the administrative one.
func (r *MembershipRepo) UpsertElective(ctx context.Context, userID, classID, batchID string) error {
	uid, err := parseUUID(userID)
	if err != nil {
		return err
	}
	cid, err := parseUUID(classID)
	if err != nil {
		return err
	}
	bid, err := parseUUID(batchID)
	if err != nil {
		return err
	}
	return mapError(r.q(ctx).UpsertElectiveMembership(ctx, orgrepo.UpsertElectiveMembershipParams{
		UserID: uid, ClassID: cid, BatchID: bid,
	}), "upsert elective membership")
}

// MoveAdmin repoints administrative memberships (class merge).
func (r *MembershipRepo) MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error) {
	src, err := parseUUID(sourceID)
	if err != nil {
		return 0, err
	}
	dst, err := parseUUID(targetID)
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
	src, err := parseUUID(sourceID)
	if err != nil {
		return 0, err
	}
	dst, err := parseUUID(targetID)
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

func toMembership(row orgrepo.OrgMembership) app.Membership {
	return app.Membership{
		UserID:          uuidString(row.UserID),
		AdminClassID:    uuidPtrString(row.AdminClassID),
		ElectiveClassID: uuidPtrString(row.ElectiveClassID),
		SourceBatchID:   uuidPtrString(row.SourceBatchID),
		UpdatedAt:       row.UpdatedAt,
	}
}

// app.MembershipRepo assertion.
var _ app.MembershipRepo = (*MembershipRepo)(nil)
