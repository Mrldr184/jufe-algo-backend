package service

// 二期文化板块：文章创建 / 编辑 / 删除 / 审核（spec §9.2；迁移 0010）。
//
// 状态机口径：
//   - 学生投稿 pending；教师/助教/管理员直接 published；
//   - 学生修改已发布/已驳回文章会重新进入 pending 复核（防止先审后改绕过审核），并清掉置顶；
//   - 审核只允许 pending -> published/rejected；驳回必填理由；
//   - 编辑/删除：作者本人或教师/管理员（助教只能改删自己的）。

import (
	"context"
	"time"

	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"gorm.io/gorm"
)

// Create POST /v1/core/culture/article/create：投稿/发布。
func (s *CultureService) Create(ctx context.Context, req *CultureCreateRequest) (*CultureArticleMutationReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	article, err := s.buildCreateDraft(ctx, sess, req)
	if err != nil {
		return nil, err
	}
	if article.Pinned {
		err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if lockErr := cultureLockPinSlotTx(ctx, tx); lockErr != nil {
				return lockErr
			}
			count, countErr := cultureCountPinnedTx(ctx, tx, 0)
			if countErr != nil {
				return countErr
			}
			if pinErr := culturePinLimitError(count); pinErr != nil {
				return pinErr
			}
			return tx.WithContext(ctx).Create(article).Error
		})
	} else {
		err = s.dal.CreateArticle(ctx, article)
	}
	if err != nil {
		return nil, cultureMappedError("保存文章失败", "CultureService.Create", err)
	}
	return &CultureArticleMutationReply{
		Code:    0,
		Message: "保存成功",
		Data:    CultureArticleMutationData{ID: int64(article.ID), Status: article.Status},
	}, nil
}

// buildCreateDraft 校验创建参数并组装待写入文章（不做 DB 写入）。
func (s *CultureService) buildCreateDraft(ctx context.Context, sess *auth.Session, req *CultureCreateRequest) (*model.CultureArticle, error) {
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求不能为空")
	}
	category, err := normalizeCultureCategory(req.Category)
	if err != nil {
		return nil, err
	}
	if category == model.CultureCategoryHonor && !canManageCultureHonors(sess) {
		return nil, kerrors.Forbidden("权限不足", "荣誉墙长文仅教师/管理员可创建")
	}
	title, err := normalizeCultureTitle(req.Title)
	if err != nil {
		return nil, err
	}
	summary, err := normalizeCultureSummary(req.Summary)
	if err != nil {
		return nil, err
	}
	contentMD, err := normalizeCultureContent(req.ContentMD)
	if err != nil {
		return nil, err
	}
	tags, err := normalizeCultureTags(req.Tags)
	if err != nil {
		return nil, err
	}
	if err := s.validateCultureImageAsset(ctx, req.CoverAssetID); err != nil {
		return nil, err
	}
	status := cultureSubmitStatus(sess)
	pinned := false
	if req.Pinned {
		if !canPinCulture(sess) {
			return nil, kerrors.Forbidden("权限不足", "仅教师/管理员可置顶文章")
		}
		if status != model.CultureStatusPublished {
			return nil, kerrors.Forbidden("权限不足", "只有已发布文章才能置顶")
		}
		pinned = true
	}
	article := &model.CultureArticle{
		Category:     category,
		Title:        title,
		Summary:      summary,
		ContentMD:    contentMD,
		CoverAssetID: req.CoverAssetID,
		Tags:         model.StringArray(tags),
		Status:       status,
		Pinned:       pinned,
		AuthorID:     sess.UserID,
	}
	if status == model.CultureStatusPublished {
		now := time.Now()
		article.PublishedAt = &now
	}
	return article, nil
}

// Update POST /v1/core/culture/article/update：编辑（支持局部更新）。
func (s *CultureService) Update(ctx context.Context, req *CultureUpdateRequest) (*CultureArticleMutationReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	// 没有置顶能力的角色忽略 pinned 字段（避免前端回填表单时误触发 403；置顶保持原值）。
	if req.Pinned != nil && !canPinCulture(sess) {
		req.Pinned = nil
	}
	var newStatus string
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		article, lockErr := s.dal.GetArticleForUpdateTx(ctx, tx, req.ID)
		if lockErr != nil {
			return lockErr
		}
		if article == nil {
			return cultureNotFound()
		}
		if !canEditCultureArticle(sess, article) {
			return kerrors.Forbidden("权限不足", "无权编辑该文章")
		}
		updates, status, newPinned, buildErr := s.buildUpdateFields(ctx, sess, article, req)
		if buildErr != nil {
			return buildErr
		}
		if newPinned && !article.Pinned {
			if lockErr := cultureLockPinSlotTx(ctx, tx); lockErr != nil {
				return lockErr
			}
			count, countErr := cultureCountPinnedTx(ctx, tx, int64(article.ID))
			if countErr != nil {
				return countErr
			}
			if pinErr := culturePinLimitError(count); pinErr != nil {
				return pinErr
			}
		}
		if len(updates) > 0 {
			if updateErr := s.dal.UpdateArticleTx(ctx, tx, int64(article.ID), updates); updateErr != nil {
				return updateErr
			}
		}
		newStatus = status
		return nil
	})
	if err != nil {
		return nil, cultureMappedError("编辑文章失败", "CultureService.Update", err)
	}
	return &CultureArticleMutationReply{
		Code:    0,
		Message: "保存成功",
		Data:    CultureArticleMutationData{ID: req.ID, Status: newStatus},
	}, nil
}

// buildUpdateFields 组装编辑字段并计算编辑后的状态（学生改已发布/驳回文章 = 重新待审）。
func (s *CultureService) buildUpdateFields(ctx context.Context, sess *auth.Session, article *model.CultureArticle, req *CultureUpdateRequest) (map[string]any, string, bool, error) {
	updates := make(map[string]any)
	if req.Category != nil {
		category, err := normalizeCultureCategory(*req.Category)
		if err != nil {
			return nil, "", false, err
		}
		if category == model.CultureCategoryHonor && !canManageCultureHonors(sess) {
			return nil, "", false, kerrors.Forbidden("权限不足", "荣誉墙长文仅教师/管理员可编辑")
		}
		if category != article.Category {
			updates["category"] = category
		}
	}
	if req.Title != nil {
		title, err := normalizeCultureTitle(*req.Title)
		if err != nil {
			return nil, "", false, err
		}
		updates["title"] = title
	}
	if req.Summary != nil {
		summary, err := normalizeCultureSummary(*req.Summary)
		if err != nil {
			return nil, "", false, err
		}
		updates["summary"] = summary
	}
	if req.ContentMD != nil {
		contentMD, err := normalizeCultureContent(*req.ContentMD)
		if err != nil {
			return nil, "", false, err
		}
		updates["content_md"] = contentMD
	}
	if req.Tags != nil {
		tags, err := normalizeCultureTags(*req.Tags)
		if err != nil {
			return nil, "", false, err
		}
		updates["tags"] = model.StringArray(tags)
	}
	if req.CoverAssetID != nil {
		if err := s.validateCultureImageAsset(ctx, *req.CoverAssetID); err != nil {
			return nil, "", false, err
		}
		updates["cover_asset_id"] = *req.CoverAssetID
	}

	newStatus := cultureEditResubmitStatus(sess, article.Status)
	newPinned := article.Pinned
	if req.Pinned != nil {
		if *req.Pinned {
			if newStatus != model.CultureStatusPublished {
				return nil, "", false, kerrors.BadRequest("参数错误", "只有已发布文章才能置顶")
			}
			newPinned = true
		} else {
			newPinned = false
		}
	}
	if newStatus != model.CultureStatusPublished {
		newPinned = false
	}
	if newStatus != article.Status {
		updates["status"] = newStatus
		updates["pinned"] = newPinned
		// 重新进入审核：清空审核痕迹；通过时间由审核动作重写。
		updates["reviewer_id"] = int64(0)
		updates["reject_reason"] = ""
		if newStatus == model.CultureStatusPublished {
			updates["published_at"] = time.Now()
		} else {
			updates["published_at"] = nil
		}
	} else if newPinned != article.Pinned {
		updates["pinned"] = newPinned
	}
	return updates, newStatus, newPinned, nil
}

// Delete POST /v1/core/culture/article/delete：删除文章（作者本人或教师/管理员）。
func (s *CultureService) Delete(ctx context.Context, id int64) (*CultureSimpleReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		article, lockErr := s.dal.GetArticleForUpdateTx(ctx, tx, id)
		if lockErr != nil {
			return lockErr
		}
		if article == nil {
			return cultureNotFound()
		}
		if !canDeleteCultureArticle(sess, article) {
			return kerrors.Forbidden("权限不足", "无权删除该文章")
		}
		_, deleteErr := s.dal.DeleteArticleTx(ctx, tx, id)
		return deleteErr
	})
	if err != nil {
		return nil, cultureMappedError("删除文章失败", "CultureService.Delete", err)
	}
	return &CultureSimpleReply{Code: 0, Message: "删除成功"}, nil
}

// Review POST /v1/core/culture/article/review：审核（通过/驳回，驳回必填理由）。
func (s *CultureService) Review(ctx context.Context, req *CultureReviewRequest) (*CultureArticleMutationReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canReviewCulture(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/助教/管理员可审核文化投稿")
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	var targetStatus string
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		article, lockErr := s.dal.GetArticleForUpdateTx(ctx, tx, req.ID)
		if lockErr != nil {
			return lockErr
		}
		if article == nil {
			return cultureNotFound()
		}
		status, stateErr := cultureReviewTargetStatus(article.Status, req.Approve, req.Reason)
		if stateErr != nil {
			return stateErr
		}
		updates := map[string]any{
			"status":      status,
			"reviewer_id": sess.UserID,
		}
		if status == model.CultureStatusPublished {
			updates["published_at"] = time.Now()
			updates["reject_reason"] = ""
		} else {
			updates["published_at"] = nil
			updates["reject_reason"] = normalizeCultureRejectReason(req.Reason)
		}
		if updateErr := s.dal.UpdateArticleTx(ctx, tx, req.ID, updates); updateErr != nil {
			return updateErr
		}
		targetStatus = status
		return nil
	})
	if err != nil {
		return nil, cultureMappedError("审核文章失败", "CultureService.Review", err)
	}
	return &CultureArticleMutationReply{
		Code:    0,
		Message: "审核完成",
		Data:    CultureArticleMutationData{ID: req.ID, Status: targetStatus},
	}, nil
}
