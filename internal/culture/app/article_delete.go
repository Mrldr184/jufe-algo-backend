package app

// Culture article hard delete (《文化与公告》, revised: archive -> real delete).
//
// One physical DELETE removes culture.articles. The two interaction tables follow
// by ON DELETE CASCADE (culture.likes / culture.favorites, 《数据长什么样》); the honor
// wall keeps its entries and only loses the reference, because honors.article_id
// is a bare uuid without a foreign key and must be cleared in the same
// transaction. The cover image is metadata + a file on disk: the row and the file
// are removed AFTER the commit, best-effort and only when no row references the
// asset any more (《文化与公告》: zero file IO inside a transaction).
//
// Idempotency is 404 (a deleted row cannot be told apart from one that never
// existed) and there is deliberately no 409: any status may be deleted, ARCHIVED
// included (it is a legacy state the API no longer produces).

import (
	"context"
	"strings"

	"jufe-algo/internal/culture/internal/domain"
	"jufe-algo/internal/culture/internal/imagestore"

	"jufe-algo/internal/platform/authz"
)

// DeleteDigest is the audit payload of one deletion.
//
// It keeps ids and enum values only: the title is a public article field, but the
// body and the asset file names never enter ops.operation_logs.
type DeleteDigest struct {
	Status      string   `json:"status"`
	AssetIDs    []string `json:"asset_ids"`
	HadHonorRef bool     `json:"had_honor_ref"`
}

// DeleteArticle implements DELETE /api/culture/articles/{id} as a hard delete.
//
// confirmTitle must match the stored title after trimming (422 otherwise). The
// permission check runs BEFORE the title comparison so an unauthorized caller
// cannot probe the title (403, never 422), same order as the task delete.
func (s *Service) DeleteArticle(ctx context.Context, actor authz.Principal, articleID, confirmTitle string) error {
	var digest DeleteDigest
	assetID := ""
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		current, err := s.articles.GetForUpdate(txCtx, articleID)
		if err != nil {
			return err
		}
		if current.AuthorID != actor.UserID && !s.isStaff(actor) {
			return domain.Forbidden("只有作者本人或 staff 可以删除文章。")
		}
		if strings.TrimSpace(confirmTitle) != current.Title {
			return domain.Unprocessable(domain.ErrUnprocessable, "确认标题与文章标题不一致")
		}
		cleared, err := s.articles.ClearHonorArticleRef(txCtx, articleID)
		if err != nil {
			return err
		}
		if _, err := s.articles.Delete(txCtx, articleID); err != nil {
			return err
		}
		if current.CoverAssetID != nil && *current.CoverAssetID != "" {
			assetID = *current.CoverAssetID
		}
		digest = DeleteDigest{Status: current.Status, AssetIDs: []string{}, HadHonorRef: cleared > 0}
		if assetID != "" {
			digest.AssetIDs = []string{assetID}
		}
		return nil
	})
	if err != nil {
		return AsProblem(err)
	}
	// After commit only: a rollback must leave the file untouched.
	s.dropOrphanAsset(ctx, assetID)
	s.writeAudits(ctx, actor, []pendingAudit{{
		Action: "culture.article.delete", TargetID: articleID, Detail: digest.detail(),
	}})
	return nil
}

// dropOrphanAsset removes one asset row and its file when nothing references it.
//
// The compensation is deliberately silent: a failed cleanup leaves an orphan row
// (invisible to the API, the article is gone) and must never turn a successful
// delete into an error. imagestore.Remove is idempotent, so a retry is safe.
func (s *Service) dropOrphanAsset(ctx context.Context, assetID string) {
	if assetID == "" || s.assets == nil {
		return
	}
	refs, err := s.assets.CountRefs(ctx, assetID)
	if err != nil {
		s.logger.WarnContext(ctx, "culture: asset reference count failed", "asset_id", assetID)
		return
	}
	if refs > 0 {
		return
	}
	asset, err := s.assets.Get(ctx, assetID)
	if err != nil {
		return // already gone: nothing to clean up
	}
	if _, err := s.assets.Delete(ctx, assetID); err != nil {
		s.logger.WarnContext(ctx, "culture: asset row delete failed", "asset_id", assetID)
		return
	}
	if err := imagestore.Remove(s.uploadDir, asset.StoredName); err != nil {
		s.logger.WarnContext(ctx, "culture: asset file delete failed", "asset_id", assetID)
	}
}

// detail renders the digest as the audit map (an empty asset list stays an empty
// array so consumers can index it unconditionally).
func (d DeleteDigest) detail() map[string]any {
	return map[string]any{
		"status": d.Status, "asset_ids": d.AssetIDs, "had_honor_ref": d.HadHonorRef,
	}
}
