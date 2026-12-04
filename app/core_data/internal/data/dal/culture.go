package dal

// 二期文化板块数据访问层（spec §9 / 迁移 0010）。
//
// 红线：
//   - 文章正文只存 Markdown 源，不做渲染/清洗；
//   - 点赞/收藏 toggle 在事务内先锁文章行，再 INSERT ON CONFLICT / DELETE，按影响行数维护冗余计数；
//   - 计数更新用 GREATEST(..., 0) 兜底，不出现负数；
//   - 荣誉墙成员只存 user_id 数组，本层不 JOIN user 模块的表（展示名由 service 走 contracts 补全）。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CultureDal 文化板块数据访问。
type CultureDal struct {
	db *gorm.DB
}

// NewCultureDal 构造文化板块 DAL。
func NewCultureDal(d *data.Data) *CultureDal {
	return &CultureDal{db: d.DB}
}

// cultureLockForUpdate 构造 SELECT ... FOR UPDATE 子句（点赞/收藏/审核/删除先锁文章行）。
func cultureLockForUpdate() clause.Expression {
	return clause.Locking{Strength: "UPDATE"}
}

// ---------------------------------------------------------------- 文章

// CultureArticleFilter 是文章列表过滤条件。
type CultureArticleFilter struct {
	Category        string   // 精确栏目（honor 由 service 拒绝）
	ExcludeCategory string   // 排除栏目（普通列表排除 honor）
	Statuses        []string // 状态白名单
	AuthorID        int64    // 我的投稿
	Page            int64
	PageSize        int64
	OrderByPinned   bool // true=列表（置顶优先）；false=我的投稿/审核（时间倒序）
}

// CreateArticle 插入文章，成功后回填 ID。
func (d *CultureDal) CreateArticle(ctx context.Context, article *model.CultureArticle) error {
	if article == nil {
		return fmt.Errorf("culture dal: article 不能为 nil")
	}
	return d.db.WithContext(ctx).Create(article).Error
}

// GetArticle 按 ID 读取文章；不存在返回 (nil, nil)。
func (d *CultureDal) GetArticle(ctx context.Context, articleID int64) (*model.CultureArticle, error) {
	return d.getArticle(d.db.WithContext(ctx), articleID)
}

// GetArticleForUpdateTx 在事务内对文章行加行锁并读取；不存在返回 (nil, nil)。
func (d *CultureDal) GetArticleForUpdateTx(ctx context.Context, tx *gorm.DB, articleID int64) (*model.CultureArticle, error) {
	if tx == nil {
		return nil, fmt.Errorf("culture dal: GetArticleForUpdateTx 需要事务")
	}
	return d.getArticle(tx.WithContext(ctx).Clauses(cultureLockForUpdate()), articleID)
}

func (d *CultureDal) getArticle(db *gorm.DB, articleID int64) (*model.CultureArticle, error) {
	if articleID <= 0 {
		return nil, nil
	}
	var article model.CultureArticle
	err := db.Where("id = ?", articleID).First(&article).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &article, nil
}

// UpdateArticleTx 在事务内更新文章字段（updates 由 service 组装，禁止拼接用户输入）。
func (d *CultureDal) UpdateArticleTx(ctx context.Context, tx *gorm.DB, articleID int64, updates map[string]any) error {
	if tx == nil {
		return fmt.Errorf("culture dal: UpdateArticleTx 需要事务")
	}
	if articleID <= 0 || len(updates) == 0 {
		return fmt.Errorf("culture dal: UpdateArticleTx 参数非法")
	}
	updates["updated_at"] = time.Now()
	return tx.WithContext(ctx).Model(&model.CultureArticle{}).Where("id = ?", articleID).Updates(updates).Error
}

// DeleteArticle 删除文章（likes/favorites 由外键级联清理）；返回影响行数。
func (d *CultureDal) DeleteArticle(ctx context.Context, articleID int64) (int64, error) {
	result := d.db.WithContext(ctx).Where("id = ?", articleID).Delete(&model.CultureArticle{})
	return result.RowsAffected, result.Error
}

// DeleteArticleTx 在事务内删除文章（likes/favorites 由外键级联清理）；返回影响行数。
func (d *CultureDal) DeleteArticleTx(ctx context.Context, tx *gorm.DB, articleID int64) (int64, error) {
	if tx == nil {
		return 0, fmt.Errorf("culture dal: DeleteArticleTx 需要事务")
	}
	result := tx.WithContext(ctx).Where("id = ?", articleID).Delete(&model.CultureArticle{})
	return result.RowsAffected, result.Error
}

// CountArticles 统计满足状态条件的文章数（待审红点用）。
func (d *CultureDal) CountArticles(ctx context.Context, statuses []string) (int64, error) {
	query := d.db.WithContext(ctx).Model(&model.CultureArticle{})
	if len(statuses) > 0 {
		query = query.Where("status IN ?", statuses)
	}
	var count int64
	err := query.Count(&count).Error
	return count, err
}

// ListArticles 分页列出文章；返回 (列表, 总数)。
func (d *CultureDal) ListArticles(ctx context.Context, filter CultureArticleFilter) ([]model.CultureArticle, int64, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 10
	}
	query := d.db.WithContext(ctx).Model(&model.CultureArticle{})
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.ExcludeCategory != "" {
		query = query.Where("category <> ?", filter.ExcludeCategory)
	}
	if len(filter.Statuses) > 0 {
		query = query.Where("status IN ?", filter.Statuses)
	}
	if filter.AuthorID > 0 {
		query = query.Where("author_id = ?", filter.AuthorID)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	order := "created_at DESC, id DESC"
	if filter.OrderByPinned {
		order = "pinned DESC, published_at DESC NULLS LAST, id DESC"
	}
	var articles []model.CultureArticle
	err := query.Order(order).
		Offset(int((filter.Page - 1) * filter.PageSize)).
		Limit(int(filter.PageSize)).
		Find(&articles).Error
	return articles, total, err
}

// CountPublishedPinned 统计已发布置顶文章数（excludeID > 0 时排除该文章，修改时用）。
func (d *CultureDal) CountPublishedPinned(ctx context.Context, excludeID int64) (int64, error) {
	query := d.db.WithContext(ctx).Model(&model.CultureArticle{}).
		Where("pinned = TRUE AND status = ?", model.CultureStatusPublished)
	if excludeID > 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var count int64
	err := query.Count(&count).Error
	return count, err
}

// ListFavoriteArticles 分页列出用户收藏的已发布文章（按收藏时间倒序）。
func (d *CultureDal) ListFavoriteArticles(ctx context.Context, userID int64, page, pageSize int64) ([]model.CultureArticle, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	filter := d.db.WithContext(ctx).Table("culture_favorites AS f").
		Joins("JOIN culture_articles AS a ON a.id = f.article_id").
		Where("f.user_id = ? AND a.status = ?", userID, model.CultureStatusPublished)
	var total int64
	if err := filter.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var articles []model.CultureArticle
	err := d.db.WithContext(ctx).Model(&model.CultureArticle{}).
		Joins("JOIN culture_favorites AS f ON f.article_id = culture_articles.id").
		Where("f.user_id = ? AND culture_articles.status = ?", userID, model.CultureStatusPublished).
		Order("f.created_at DESC, culture_articles.id DESC").
		Offset(int((page - 1) * pageSize)).
		Limit(int(pageSize)).
		Find(&articles).Error
	return articles, total, err
}

// ---------------------------------------------------------------- 点赞 / 收藏

// ToggleLikeTx 在事务内幂等切换点赞：未点赞则插入并 like_count+1，已点赞则删除并 like_count-1。
// 调用方必须先锁文章行（本函数内部也会锁，重复加锁安全）。
func (d *CultureDal) ToggleLikeTx(ctx context.Context, tx *gorm.DB, articleID, userID int64) (liked bool, likeCount int, err error) {
	if tx == nil {
		return false, 0, fmt.Errorf("culture dal: ToggleLikeTx 需要事务")
	}
	var article model.CultureArticle
	if err := tx.WithContext(ctx).Select("id", "like_count").
		Clauses(cultureLockForUpdate()).Where("id = ?", articleID).First(&article).Error; err != nil {
		return false, 0, err
	}
	insert := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&model.CultureLike{ArticleID: articleID, UserID: userID, CreatedAt: time.Now()})
	if insert.Error != nil {
		return false, 0, insert.Error
	}
	liked = insert.RowsAffected > 0
	if liked {
		if updateErr := tx.WithContext(ctx).Model(&model.CultureArticle{}).
			Where("id = ?", articleID).
			UpdateColumn("like_count", gorm.Expr("like_count + 1")).Error; updateErr != nil {
			return false, 0, updateErr
		}
	} else {
		deleted := tx.WithContext(ctx).
			Where("article_id = ? AND user_id = ?", articleID, userID).
			Delete(&model.CultureLike{})
		if deleted.Error != nil {
			return false, 0, deleted.Error
		}
		if deleted.RowsAffected > 0 {
			if updateErr := tx.WithContext(ctx).Model(&model.CultureArticle{}).
				Where("id = ?", articleID).
				UpdateColumn("like_count", gorm.Expr("GREATEST(like_count - 1, 0)")).Error; updateErr != nil {
				return false, 0, updateErr
			}
		}
	}
	var counter struct {
		LikeCount int
	}
	if err := tx.WithContext(ctx).Model(&model.CultureArticle{}).
		Select("like_count").Where("id = ?", articleID).Scan(&counter).Error; err != nil {
		return false, 0, err
	}
	return liked, counter.LikeCount, nil
}

// ToggleFavoriteTx 在事务内幂等切换收藏（口径同 ToggleLikeTx）。
func (d *CultureDal) ToggleFavoriteTx(ctx context.Context, tx *gorm.DB, articleID, userID int64) (favorited bool, favoriteCount int, err error) {
	if tx == nil {
		return false, 0, fmt.Errorf("culture dal: ToggleFavoriteTx 需要事务")
	}
	var article model.CultureArticle
	if err := tx.WithContext(ctx).Select("id", "favorite_count").
		Clauses(cultureLockForUpdate()).Where("id = ?", articleID).First(&article).Error; err != nil {
		return false, 0, err
	}
	insert := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&model.CultureFavorite{ArticleID: articleID, UserID: userID, CreatedAt: time.Now()})
	if insert.Error != nil {
		return false, 0, insert.Error
	}
	favorited = insert.RowsAffected > 0
	if favorited {
		if updateErr := tx.WithContext(ctx).Model(&model.CultureArticle{}).
			Where("id = ?", articleID).
			UpdateColumn("favorite_count", gorm.Expr("favorite_count + 1")).Error; updateErr != nil {
			return false, 0, updateErr
		}
	} else {
		deleted := tx.WithContext(ctx).
			Where("article_id = ? AND user_id = ?", articleID, userID).
			Delete(&model.CultureFavorite{})
		if deleted.Error != nil {
			return false, 0, deleted.Error
		}
		if deleted.RowsAffected > 0 {
			if updateErr := tx.WithContext(ctx).Model(&model.CultureArticle{}).
				Where("id = ?", articleID).
				UpdateColumn("favorite_count", gorm.Expr("GREATEST(favorite_count - 1, 0)")).Error; updateErr != nil {
				return false, 0, updateErr
			}
		}
	}
	var counter struct {
		FavoriteCount int
	}
	if err := tx.WithContext(ctx).Model(&model.CultureArticle{}).
		Select("favorite_count").Where("id = ?", articleID).Scan(&counter).Error; err != nil {
		return false, 0, err
	}
	return favorited, counter.FavoriteCount, nil
}

// LikedArticleIDs 返回 userID 在给定文章集合中已点赞的文章 ID 集合。
func (d *CultureDal) LikedArticleIDs(ctx context.Context, userID int64, articleIDs []int64) (map[int64]bool, error) {
	return d.userInteractionArticleIDs(ctx, (&model.CultureLike{}).TableName(), userID, articleIDs)
}

// FavoritedArticleIDs 返回 userID 在给定文章集合中已收藏的文章 ID 集合。
func (d *CultureDal) FavoritedArticleIDs(ctx context.Context, userID int64, articleIDs []int64) (map[int64]bool, error) {
	return d.userInteractionArticleIDs(ctx, (&model.CultureFavorite{}).TableName(), userID, articleIDs)
}

func (d *CultureDal) userInteractionArticleIDs(ctx context.Context, table string, userID int64, articleIDs []int64) (map[int64]bool, error) {
	result := make(map[int64]bool)
	if userID <= 0 || len(articleIDs) == 0 {
		return result, nil
	}
	var ids []int64
	err := d.db.WithContext(ctx).Table(table).
		Where("user_id = ? AND article_id IN ?", userID, articleIDs).
		Pluck("article_id", &ids).Error
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		result[id] = true
	}
	return result, nil
}

// ---------------------------------------------------------------- 荣誉墙

// CreateHonor 插入荣誉记录并回填 ID。
func (d *CultureDal) CreateHonor(ctx context.Context, honor *model.CultureHonor) error {
	if honor == nil {
		return fmt.Errorf("culture dal: honor 不能为 nil")
	}
	return d.db.WithContext(ctx).Create(honor).Error
}

// GetHonor 按 ID 读取荣誉记录；不存在返回 (nil, nil)。
func (d *CultureDal) GetHonor(ctx context.Context, honorID int64) (*model.CultureHonor, error) {
	if honorID <= 0 {
		return nil, nil
	}
	var honor model.CultureHonor
	err := d.db.WithContext(ctx).Where("id = ?", honorID).First(&honor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &honor, nil
}

// UpdateHonor 全量更新荣誉记录字段（不含 created_by/created_at）。
func (d *CultureDal) UpdateHonor(ctx context.Context, honorID int64, updates map[string]any) error {
	if honorID <= 0 || len(updates) == 0 {
		return fmt.Errorf("culture dal: UpdateHonor 参数非法")
	}
	updates["updated_at"] = time.Now()
	return d.db.WithContext(ctx).Model(&model.CultureHonor{}).Where("id = ?", honorID).Updates(updates).Error
}

// DeleteHonor 删除荣誉记录；返回影响行数。
func (d *CultureDal) DeleteHonor(ctx context.Context, honorID int64) (int64, error) {
	result := d.db.WithContext(ctx).Where("id = ?", honorID).Delete(&model.CultureHonor{})
	return result.RowsAffected, result.Error
}

// ListHonors 分页列出荣誉记录（获奖时间倒序，空日期排最后）。
func (d *CultureDal) ListHonors(ctx context.Context, page, pageSize int64) ([]model.CultureHonor, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	query := d.db.WithContext(ctx).Model(&model.CultureHonor{})
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var honors []model.CultureHonor
	err := query.Order("award_date DESC NULLS LAST, id DESC").
		Offset(int((page - 1) * pageSize)).
		Limit(int(pageSize)).
		Find(&honors).Error
	return honors, total, err
}

// ---------------------------------------------------------------- 图片资源

// CreateAsset 写入图片元数据并回填 ID。
func (d *CultureDal) CreateAsset(ctx context.Context, asset *model.CultureAsset) error {
	if asset == nil {
		return fmt.Errorf("culture dal: asset 不能为 nil")
	}
	return d.db.WithContext(ctx).Create(asset).Error
}

// GetAsset 按 ID 读取图片元数据；不存在返回 (nil, nil)。
func (d *CultureDal) GetAsset(ctx context.Context, assetID int64) (*model.CultureAsset, error) {
	if assetID <= 0 {
		return nil, nil
	}
	var asset model.CultureAsset
	err := d.db.WithContext(ctx).Where("id = ?", assetID).First(&asset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &asset, nil
}
