package service

// 二期文化板块：点赞 / 收藏 toggle 与待审红点（spec §9.4 / §9.5；迁移 0010）。
//
// 口径：
//   - 只有已发布文章可点赞/收藏；toggle 幂等（重复调用返回相反的布尔值与一致计数）；
//   - 计数变化在事务内完成（锁文章行 + INSERT ON CONFLICT / DELETE 按影响行数 ±1）；
//   - 待审红点仅教师/助教/管理员可见（学生 403）。

import (
	stderrors "errors"

	"context"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
)

// ToggleLike POST /v1/core/culture/article/like：点赞 toggle（幂等）。
func (s *CultureService) ToggleLike(ctx context.Context, id int64) (*CultureLikeReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	article, err := s.dal.GetArticle(ctx, id)
	if err != nil {
		return nil, cultureMappedError("点赞失败", "CultureService.ToggleLike.GetArticle", err)
	}
	if article == nil || !article.IsPublished() {
		return nil, cultureNotFound()
	}
	var liked bool
	var likeCount int
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var toggleErr error
		liked, likeCount, toggleErr = s.dal.ToggleLikeTx(ctx, tx, id, sess.UserID)
		return toggleErr
	})
	if err != nil {
		return nil, cultureMappedError("点赞失败", "CultureService.ToggleLike", mapRecordNotFound(err))
	}
	return &CultureLikeReply{
		Code:    0,
		Message: "操作成功",
		Data:    CultureLikeData{Liked: liked, LikeCount: likeCount},
	}, nil
}

// ToggleFavorite POST /v1/core/culture/article/favorite：收藏 toggle（幂等）。
func (s *CultureService) ToggleFavorite(ctx context.Context, id int64) (*CultureFavoriteReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	article, err := s.dal.GetArticle(ctx, id)
	if err != nil {
		return nil, cultureMappedError("收藏失败", "CultureService.ToggleFavorite.GetArticle", err)
	}
	if article == nil || !article.IsPublished() {
		return nil, cultureNotFound()
	}
	var favorited bool
	var favoriteCount int
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var toggleErr error
		favorited, favoriteCount, toggleErr = s.dal.ToggleFavoriteTx(ctx, tx, id, sess.UserID)
		return toggleErr
	})
	if err != nil {
		return nil, cultureMappedError("收藏失败", "CultureService.ToggleFavorite", mapRecordNotFound(err))
	}
	return &CultureFavoriteReply{
		Code:    0,
		Message: "操作成功",
		Data:    CultureFavoriteData{Favorited: favorited, FavoriteCount: favoriteCount},
	}, nil
}

// Badge GET /v1/core/culture/badge：待审数（教师/助教/管理员）。
func (s *CultureService) Badge(ctx context.Context) (*CultureBadgeReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canReviewCulture(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/助教/管理员可查看待审数")
	}
	count, err := s.dal.CountArticles(ctx, []string{model.CultureStatusPending})
	if err != nil {
		return nil, cultureMappedError("获取待审数失败", "CultureService.Badge", err)
	}
	return &CultureBadgeReply{Code: 0, Message: "获取成功", Data: CultureBadgeData{Count: count}}, nil
}

// mapRecordNotFound 把 gorm.ErrRecordNotFound 映射为 404（点赞/收藏事务内文章被并发删除时）。
func mapRecordNotFound(err error) error {
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return cultureNotFound()
	}
	return err
}
