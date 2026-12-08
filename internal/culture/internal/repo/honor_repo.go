package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	culturerepo "jufe-algo/internal/culture/internal/repo/db"
)

// HonorRepo implements app.HonorRepo on culture.honors.
type HonorRepo struct {
	src func(context.Context) culturerepo.DBTX
}

// NewHonorRepo binds the repo to a query source.
func NewHonorRepo(src func(context.Context) culturerepo.DBTX) *HonorRepo {
	return &HonorRepo{src: src}
}

func (r *HonorRepo) q(ctx context.Context) *culturerepo.Queries {
	return culturerepo.New(r.src(ctx))
}

// Create inserts one honor entry.
func (r *HonorRepo) Create(ctx context.Context, honor domain.Honor) (domain.Honor, error) {
	params, err := createHonorParams(honor)
	if err != nil {
		return domain.Honor{}, err
	}
	row, err := r.q(ctx).CreateHonor(ctx, params)
	if err != nil {
		return domain.Honor{}, fmt.Errorf("culture: create honor: %w", err)
	}
	return toHonor(row), nil
}

// Get loads one honor entry; a missing row becomes domain.NotFound.
func (r *HonorRepo) Get(ctx context.Context, id string) (domain.Honor, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return domain.Honor{}, err
	}
	row, err := r.q(ctx).GetHonor(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Honor{}, domain.NotFound("荣誉条目不存在。")
	}
	if err != nil {
		return domain.Honor{}, fmt.Errorf("culture: get honor: %w", err)
	}
	return toHonor(row), nil
}

// List returns honors ordered awarded_on DESC NULLS LAST, id DESC.
func (r *HonorRepo) List(ctx context.Context, filter cultureapp.HonorFilter) ([]domain.Honor, error) {
	params := culturerepo.ListHonorsParams{
		BeforeAwardedOn: filter.BeforeAwardedOn, PageSize: int32(filter.PageSize),
	}
	if filter.BeforeID != "" {
		id, err := parseUUID(filter.BeforeID)
		if err != nil {
			return nil, err
		}
		params.BeforeID = &id
	}
	rows, err := r.q(ctx).ListHonors(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("culture: list honors: %w", err)
	}
	out := make([]domain.Honor, 0, len(rows))
	for _, row := range rows {
		out = append(out, toHonor(row))
	}
	return out, nil
}

// Update rewrites every mutable honor column.
func (r *HonorRepo) Update(ctx context.Context, honor domain.Honor) (domain.Honor, error) {
	params, err := updateHonorParams(honor)
	if err != nil {
		return domain.Honor{}, err
	}
	row, err := r.q(ctx).UpdateHonor(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Honor{}, domain.NotFound("荣誉条目不存在。")
	}
	if err != nil {
		return domain.Honor{}, fmt.Errorf("culture: update honor: %w", err)
	}
	return toHonor(row), nil
}

// Delete removes the row physically (culture.honors has no soft delete).
func (r *HonorRepo) Delete(ctx context.Context, id string) (int64, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteHonor(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: delete honor: %w", err)
	}
	return rows, nil
}

func createHonorParams(honor domain.Honor) (culturerepo.CreateHonorParams, error) {
	id, err := parseUUID(honor.ID)
	if err != nil {
		return culturerepo.CreateHonorParams{}, err
	}
	members, err := parseUUIDs(honor.MemberUserIDs)
	if err != nil {
		return culturerepo.CreateHonorParams{}, err
	}
	certID, err := optionalUUID(honor.CertificateAssetID)
	if err != nil {
		return culturerepo.CreateHonorParams{}, err
	}
	articleID, err := optionalUUID(honor.ArticleID)
	if err != nil {
		return culturerepo.CreateHonorParams{}, err
	}
	createdBy, err := parseUUID(honor.CreatedBy)
	if err != nil {
		return culturerepo.CreateHonorParams{}, err
	}
	return culturerepo.CreateHonorParams{
		ID: id, ContestName: honor.ContestName, AwardLevel: honor.AwardLevel,
		MemberUserIds: members, AwardedOn: honor.AwardedOn,
		CertificateAssetID: certID, ArticleID: articleID,
		Link: textValue(honor.Link), CreatedBy: createdBy,
	}, nil
}

func updateHonorParams(honor domain.Honor) (culturerepo.UpdateHonorParams, error) {
	id, err := parseUUID(honor.ID)
	if err != nil {
		return culturerepo.UpdateHonorParams{}, err
	}
	members, err := parseUUIDs(honor.MemberUserIDs)
	if err != nil {
		return culturerepo.UpdateHonorParams{}, err
	}
	certID, err := optionalUUID(honor.CertificateAssetID)
	if err != nil {
		return culturerepo.UpdateHonorParams{}, err
	}
	articleID, err := optionalUUID(honor.ArticleID)
	if err != nil {
		return culturerepo.UpdateHonorParams{}, err
	}
	return culturerepo.UpdateHonorParams{
		ContestName: honor.ContestName, AwardLevel: honor.AwardLevel,
		MemberUserIds: members, AwardedOn: honor.AwardedOn,
		CertificateAssetID: certID, ArticleID: articleID,
		Link: textValue(honor.Link), ID: id,
	}, nil
}

func parseUUIDs(ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		parsed, err := parseUUID(id)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}
