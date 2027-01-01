package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/culture/internal/domain"
	culturerepo "jufe-algo/internal/culture/internal/repo/db"
)

// AssetRepo implements app.AssetRepo on culture.assets (metadata only).
type AssetRepo struct {
	src func(context.Context) culturerepo.DBTX
}

// NewAssetRepo binds the repo to a query source.
func NewAssetRepo(src func(context.Context) culturerepo.DBTX) *AssetRepo {
	return &AssetRepo{src: src}
}

func (r *AssetRepo) q(ctx context.Context) *culturerepo.Queries {
	return culturerepo.New(r.src(ctx))
}

// Create inserts one asset metadata row.
func (r *AssetRepo) Create(ctx context.Context, asset cultureapp.Asset) (cultureapp.Asset, error) {
	id, err := parseUUID(asset.ID)
	if err != nil {
		return cultureapp.Asset{}, err
	}
	uploader, err := parseUUID(asset.UploaderID)
	if err != nil {
		return cultureapp.Asset{}, err
	}
	row, err := r.q(ctx).CreateAsset(ctx, culturerepo.CreateAssetParams{
		ID: id, UploaderID: uploader, StoredName: asset.StoredName,
		OriginalName: textValue(&asset.OriginalName), Mime: asset.MIME, SizeBytes: int32(asset.SizeBytes),
	})
	if err != nil {
		return cultureapp.Asset{}, fmt.Errorf("culture: create asset: %w", err)
	}
	return toAsset(row), nil
}

// Get loads one asset by id; a missing row becomes domain.NotFound.
func (r *AssetRepo) Get(ctx context.Context, id string) (cultureapp.Asset, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return cultureapp.Asset{}, err
	}
	row, err := r.q(ctx).GetAssetByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return cultureapp.Asset{}, domain.NotFound("图片不存在。")
	}
	if err != nil {
		return cultureapp.Asset{}, fmt.Errorf("culture: get asset: %w", err)
	}
	return toAsset(row), nil
}

// CountRefs counts how many rows still point at this asset (article covers +
// honor certificates). Only 0 allows the row and the file to be removed.
func (r *AssetRepo) CountRefs(ctx context.Context, id string) (int, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return 0, err
	}
	refs, err := r.q(ctx).CountAssetRefs(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: count asset refs: %w", err)
	}
	return int(refs), nil
}

// Delete removes one asset metadata row; the file is removed by the use case after
// the transaction commits (never inside it).
func (r *AssetRepo) Delete(ctx context.Context, id string) (int64, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteAsset(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: delete asset: %w", err)
	}
	return rows, nil
}

// ListOrphansForUpdate locks up to batch unreferenced assets created before the
// cutoff (the GC grace period). The rows stay locked for the caller's transaction so
// the reference re-check and the delete see the same snapshot.
func (r *AssetRepo) ListOrphansForUpdate(ctx context.Context, createdBefore time.Time, batch int) ([]cultureapp.Asset, error) {
	rows, err := r.q(ctx).ListOrphanAssetsForUpdate(ctx, culturerepo.ListOrphanAssetsForUpdateParams{
		CreatedBefore: createdBefore, BatchSize: int32(batch),
	})
	if err != nil {
		return nil, fmt.Errorf("culture: list orphan assets: %w", err)
	}
	out := make([]cultureapp.Asset, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAsset(row))
	}
	return out, nil
}

// DeleteIfUnreferenced removes one asset row only when nothing references it at
// delete time (0 affected rows means "a reference appeared, keep it").
func (r *AssetRepo) DeleteIfUnreferenced(ctx context.Context, id string) (int64, error) {
	uid, err := parseUUID(id)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteOrphanAsset(ctx, uid)
	if err != nil {
		return 0, fmt.Errorf("culture: delete orphan asset: %w", err)
	}
	return rows, nil
}

// ListByUploader returns the caller's own assets, newest first.
func (r *AssetRepo) ListByUploader(ctx context.Context, filter cultureapp.AssetFilter) ([]cultureapp.Asset, error) {
	uploader, err := parseUUID(filter.UploaderID)
	if err != nil {
		return nil, err
	}
	params := culturerepo.ListAssetsByUploaderParams{
		UploaderID: uploader, BeforeCreatedAt: filter.BeforeCreatedAt, PageSize: int32(filter.PageSize),
	}
	if filter.BeforeID != "" {
		id, parseErr := parseUUID(filter.BeforeID)
		if parseErr != nil {
			return nil, parseErr
		}
		params.BeforeID = &id
	}
	rows, err := r.q(ctx).ListAssetsByUploader(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("culture: list assets: %w", err)
	}
	out := make([]cultureapp.Asset, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAsset(row))
	}
	return out, nil
}
