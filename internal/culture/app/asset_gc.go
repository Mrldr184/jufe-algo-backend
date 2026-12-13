package app

// Orphan asset GC (08 §2.13-4).
//
// Uploading a cover writes a culture.assets row plus a file; replacing a cover or
// deleting an honor leaves the previous asset unreferenced forever (article delete
// cleans up its own cover, but nothing else does). This sweep is the compensating
// job: delete rows nobody points at, then delete their files after the commit.
//
// Two hard rules:
//   - an asset referenced by ANY article (ARCHIVED included) or any honor never goes;
//   - the reference check runs twice (candidate query under FOR UPDATE, then again in
//     the DELETE statement), so a concurrent "attach this cover" cannot lose its file.

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/culture/internal/imagestore"
)

// AssetGCBatch bounds one transaction (and one file-removal wave).
const AssetGCBatch = 200

// assetGCMaxRounds bounds one sweep so a huge backlog cannot hold a transaction
// storm forever; the next tick continues where this one stopped.
const assetGCMaxRounds = 50

// AssetGCResult is the tally of one sweep.
type AssetGCResult struct {
	// Candidates is how many orphan rows the batches returned.
	Candidates int
	// Deleted is how many rows (and files) actually went away.
	Deleted int
	// FileFailures counts rows deleted whose file could not be removed.
	FileFailures int
	// Rounds is how many batches the sweep processed.
	Rounds int
	// DryRun reports that nothing was deleted (candidates only).
	DryRun bool
}

// PurgeOrphanAssets removes unreferenced assets created before createdBefore.
//
// Each batch runs in its own transaction: lock the candidates, re-check their
// references, delete the ones that are still orphans, commit, and only then remove
// the files (imagestore.Remove is idempotent, so a failure just leaves an orphan file
// for the next sweep to notice).
func (s *Service) PurgeOrphanAssets(ctx context.Context, createdBefore time.Time, batch int, dryRun bool) (AssetGCResult, error) {
	if batch <= 0 {
		batch = AssetGCBatch
	}
	result := AssetGCResult{DryRun: dryRun}
	for round := 0; round < assetGCMaxRounds; round++ {
		removed, seen, err := s.purgeAssetBatch(ctx, createdBefore, batch, dryRun)
		if err != nil {
			return result, err
		}
		result.Candidates += seen
		result.Rounds++
		// Files are removed only after the rows are committed.
		result.FileFailures += s.RemoveAssetFiles(ctx, removed)
		result.Deleted += len(removed)
		// A short candidate batch means the set is drained; a dry run would see the
		// same rows again, so it always stops after one batch.
		if dryRun || seen < batch {
			break
		}
	}
	return result, nil
}

// purgeAssetBatch handles one transaction and returns the assets it removed.
func (s *Service) purgeAssetBatch(ctx context.Context, createdBefore time.Time, batch int, dryRun bool) ([]domain.Asset, int, error) {
	var removed []domain.Asset
	seen := 0
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		candidates, err := s.assets.ListOrphansForUpdate(txCtx, createdBefore, batch)
		if err != nil {
			return err
		}
		seen = len(candidates)
		for _, asset := range candidates {
			if dryRun {
				continue
			}
			refs, err := s.assets.CountRefs(txCtx, asset.ID)
			if err != nil {
				return err
			}
			if refs > 0 {
				continue
			}
			rows, err := s.assets.DeleteIfUnreferenced(txCtx, asset.ID)
			if err != nil {
				return err
			}
			if rows == 0 {
				continue
			}
			removed = append(removed, asset)
		}
		return nil
	})
	if err != nil {
		return nil, seen, err
	}
	return removed, seen, nil
}

// RemoveAssetFiles deletes the files of the rows a batch already removed. It runs
// AFTER the commit and never fails the sweep: a leftover file is retried next tick.
func (s *Service) RemoveAssetFiles(ctx context.Context, assets []domain.Asset) int {
	failures := 0
	for _, asset := range assets {
		if err := imagestore.Remove(s.uploadDir, asset.StoredName); err != nil {
			failures++
			s.logger.WarnContext(ctx, "culture: orphan asset file delete failed", "asset_id", asset.ID)
		}
	}
	return failures
}
