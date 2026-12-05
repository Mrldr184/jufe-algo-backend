package service

// 二期文化板块服务（spec §9；迁移 0010；决策 R11、R12、R18、R20、R22）。
//
// 职责：文章列表/详情/投稿/编辑/删除/审核/我的投稿/我的收藏/红点、点赞与收藏 toggle、
// 荣誉墙 CRUD、图片上传与出图。
//
// 关键口径：
//   - 学生投稿 pending；教师/助教/管理员直接 published；审核仅教师/助教/管理员（2026-12-05 补录）；
//   - 学生修改已发布/被驳回文章会重新进入 pending 复核（防止先审后改绕过审核），并清掉置顶；
//   - 置顶仅教师/管理员，最多 3 篇（service 用 PG advisory lock + 计数校验，DB 不强制）；
//   - category='honor' 只作为荣誉长文载体，不出现在普通列表；荣誉墙只读 culture_honors；
//   - 点赞/收藏 toggle 幂等，计数在事务内 ±1；阅读数 +1 best-effort（失败不影响主流程）；
//   - Markdown 只存源不渲染；错误只给中文提示，原始 DB 错误只进日志（SEC-17）。

import (
	"context"
	stderrors "errors"
	"os"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// culturePinAdvisoryLockKey 是置顶计数校验的 PG advisory lock 键：
// 并发创建/修改置顶文章时串行化「数置顶数 → 写入」，保证不会被并发绕过 3 篇上限。
const culturePinAdvisoryLockKey int64 = 0x63756c74757265 // "cultu" 风格常量，仅本模块使用

// CultureService 文化板块服务（HTTP 手写 handler 直接调用）。
type CultureService struct {
	db         *gorm.DB
	dal        *dal.CultureDal
	userBridge contracts.UserBridge
	uploadDir  string
}

// NewCultureService 构造文化板块服务；UPLOAD_DIR 未配置时回退 ./data/uploads。
func NewCultureService(d *data.Data, userBridge contracts.UserBridge) *CultureService {
	uploadDir := strings.TrimSpace(os.Getenv("UPLOAD_DIR"))
	if uploadDir == "" {
		uploadDir = cultureDefaultUploadDir
	}
	return &CultureService{
		db:         d.DB,
		dal:        dal.NewCultureDal(d),
		userBridge: userBridge,
		uploadDir:  uploadDir,
	}
}

// UploadDir 返回当前图片上传目录（自检/测试用）。
func (s *CultureService) UploadDir() string {
	if s == nil {
		return ""
	}
	return s.uploadDir
}

// ---------------------------------------------------------------- 请求 / 响应 DTO

// CultureListRequest GET /v1/core/culture/list 查询参数。
type CultureListRequest struct {
	Category string
	Page     int64
	PageSize int64
}

// CultureDetailRequest GET /v1/core/culture/article 查询参数。
type CultureDetailRequest struct {
	ID int64
}

// CultureCreateRequest POST /v1/core/culture/article/create 请求体。
type CultureCreateRequest struct {
	Category     string   `json:"category"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	ContentMD    string   `json:"contentMd"`
	CoverAssetID int64    `json:"coverAssetId"`
	Tags         []string `json:"tags"`
	Pinned       bool     `json:"pinned"`
}

// CultureUpdateRequest POST /v1/core/culture/article/update 请求体。
// 字段用指针表达「是否提交了该字段」，支持局部更新（未提交 = 保持原值）。
type CultureUpdateRequest struct {
	ID           int64     `json:"id"`
	Category     *string   `json:"category"`
	Title        *string   `json:"title"`
	Summary      *string   `json:"summary"`
	ContentMD    *string   `json:"contentMd"`
	CoverAssetID *int64    `json:"coverAssetId"`
	Tags         *[]string `json:"tags"`
	Pinned       *bool     `json:"pinned"`
}

// CultureIDRequest 是 {id} 形态的通用请求体（删除/点赞/收藏）。
type CultureIDRequest struct {
	ID int64 `json:"id"`
}

// CultureReviewRequest POST /v1/core/culture/article/review 请求体。
type CultureReviewRequest struct {
	ID      int64  `json:"id"`
	Approve bool   `json:"approve"`
	Reason  string `json:"reason"`
}

// CultureArticleItem 文章列表行（列表不返回正文；我的投稿/审核列表填充 contentMd）。
type CultureArticleItem struct {
	ID            int64    `json:"id"`
	Category      string   `json:"category"`
	Title         string   `json:"title"`
	Summary       string   `json:"summary"`
	ContentMD     string   `json:"contentMd"`
	CoverAssetID  int64    `json:"coverAssetId"`
	CoverURL      string   `json:"coverUrl"`
	Tags          []string `json:"tags"`
	Status        string   `json:"status"`
	Pinned        bool     `json:"pinned"`
	AuthorID      int64    `json:"authorId"`
	AuthorName    string   `json:"authorName"`
	AuthorAvatar  string   `json:"authorAvatar"`
	PublishedAt   int64    `json:"publishedAt"`
	CreatedAt     int64    `json:"createdAt"`
	UpdatedAt     int64    `json:"updatedAt"`
	ViewCount     int64    `json:"viewCount"`
	LikeCount     int      `json:"likeCount"`
	FavoriteCount int      `json:"favoriteCount"`
	Liked         bool     `json:"liked"`
	Favorited     bool     `json:"favorited"`
	RejectReason  string   `json:"rejectReason,omitempty"`
}

// CultureArticleDetail GET /v1/core/culture/article 的 data（含权限标记）。
type CultureArticleDetail struct {
	CultureArticleItem
	ReviewerID int64 `json:"reviewerId"`
	CanEdit    bool  `json:"canEdit"`
	CanDelete  bool  `json:"canDelete"`
	CanReview  bool  `json:"canReview"`
	CanPin     bool  `json:"canPin"`
}

// CultureListData GET /v1/core/culture/{list,favorites,my-articles,review/list} 的 data。
type CultureListData struct {
	Page     int64                `json:"page"`
	PageSize int64                `json:"pageSize"`
	Total    int64                `json:"total"`
	List     []CultureArticleItem `json:"list"`
}

// CultureListReply 列表响应。
type CultureListReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    CultureListData `json:"data"`
}

// CultureDetailReply 详情响应。
type CultureDetailReply struct {
	Code    int64                `json:"code"`
	Message string               `json:"message"`
	Data    CultureArticleDetail `json:"data"`
}

// CultureArticleMutationData 是创建/编辑/审核后的最小返回。
type CultureArticleMutationData struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// CultureArticleMutationReply 创建/编辑/审核响应。
type CultureArticleMutationReply struct {
	Code    int64                      `json:"code"`
	Message string                     `json:"message"`
	Data    CultureArticleMutationData `json:"data"`
}

// CultureSimpleReply 无 data 的成功响应（删除）。
type CultureSimpleReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// CultureLikeData 点赞 toggle 结果。
type CultureLikeData struct {
	Liked     bool `json:"liked"`
	LikeCount int  `json:"likeCount"`
}

// CultureLikeReply 点赞 toggle 响应。
type CultureLikeReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    CultureLikeData `json:"data"`
}

// CultureFavoriteData 收藏 toggle 结果。
type CultureFavoriteData struct {
	Favorited     bool `json:"favorited"`
	FavoriteCount int  `json:"favoriteCount"`
}

// CultureFavoriteReply 收藏 toggle 响应。
type CultureFavoriteReply struct {
	Code    int64               `json:"code"`
	Message string              `json:"message"`
	Data    CultureFavoriteData `json:"data"`
}

// CultureBadgeData 待审红点。
type CultureBadgeData struct {
	Count int64 `json:"count"`
}

// CultureBadgeReply 待审红点响应。
type CultureBadgeReply struct {
	Code    int64            `json:"code"`
	Message string           `json:"message"`
	Data    CultureBadgeData `json:"data"`
}

// CultureHonorMember 荣誉成员展示结构（user_id 数组由 user 模块补全展示名）。
type CultureHonorMember struct {
	UserID   int64  `json:"userId"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
}

// CultureHonorItem 荣誉墙记录。
type CultureHonorItem struct {
	ID                 int64                `json:"id"`
	ContestName        string               `json:"contestName"`
	AwardLevel         string               `json:"awardLevel"`
	MemberUserIDs      []int64              `json:"memberUserIds"`
	Members            []CultureHonorMember `json:"members"`
	AwardDate          string               `json:"awardDate"`
	CertificateAssetID int64                `json:"certificateAssetId"`
	CertificateURL     string               `json:"certificateUrl"`
	ArticleID          int64                `json:"articleId"`
	ArticleTitle       string               `json:"articleTitle"`
	Link               string               `json:"link"`
	CreatedBy          int64                `json:"createdBy"`
	CreatedAt          int64                `json:"createdAt"`
	UpdatedAt          int64                `json:"updatedAt"`
}

// CultureHonorListData 荣誉墙列表 data。
type CultureHonorListData struct {
	Page     int64              `json:"page"`
	PageSize int64              `json:"pageSize"`
	Total    int64              `json:"total"`
	List     []CultureHonorItem `json:"list"`
}

// CultureHonorListReply 荣誉墙列表响应。
type CultureHonorListReply struct {
	Code    int64                `json:"code"`
	Message string               `json:"message"`
	Data    CultureHonorListData `json:"data"`
}

// CultureHonorRequest 荣誉记录创建/修改请求体。
// awardDate 使用 "YYYY-MM-DD"（DATE 列）；其它时间字段按统一约定用 unix 秒。
type CultureHonorRequest struct {
	ID                 int64   `json:"id"`
	ContestName        string  `json:"contestName"`
	AwardLevel         string  `json:"awardLevel"`
	MemberUserIDs      []int64 `json:"memberUserIds"`
	AwardDate          string  `json:"awardDate"`
	CertificateAssetID int64   `json:"certificateAssetId"`
	ArticleID          int64   `json:"articleId"`
	Link               string  `json:"link"`
}

// CultureHonorMutationData 荣誉记录创建/修改返回。
type CultureHonorMutationData struct {
	ID int64 `json:"id"`
}

// CultureHonorMutationReply 荣誉记录创建/修改响应。
type CultureHonorMutationReply struct {
	Code    int64                    `json:"code"`
	Message string                   `json:"message"`
	Data    CultureHonorMutationData `json:"data"`
}

// CultureAssetUploadData 图片上传返回（url 为前端可直接使用的 /api/... 地址）。
type CultureAssetUploadData struct {
	AssetID int64  `json:"assetId"`
	URL     string `json:"url"`
}

// CultureAssetUploadReply 图片上传响应。
type CultureAssetUploadReply struct {
	Code    int64                  `json:"code"`
	Message string                 `json:"message"`
	Data    CultureAssetUploadData `json:"data"`
}

// CultureAssetFile 是出图接口要写出的图片内容。
type CultureAssetFile struct {
	Mime    string
	Data    []byte
	ModTime time.Time
}

// ---------------------------------------------------------------- 会话 / 错误

// requireCultureSession 读取登录会话（全局中间件已强制登录，这里兜底单测直接调用）。
func requireCultureSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// cultureMappedError 把内部错误映射为对外安全错误：4xx 原样返回，其余只记日志并返回通用 500。
func cultureMappedError(reason, operation string, err error) error {
	if err == nil {
		return nil
	}
	var kerr *kerrors.Error
	if stderrors.As(err, &kerr) && kerr.Code >= 400 && kerr.Code < 500 {
		return err
	}
	log.Errorf("%s failed: %v", operation, err)
	return kerrors.InternalServer(reason, "服务器内部错误，请稍后重试")
}

// cultureNotFound 文章不存在（不区分「不存在」与「不可见」，避免泄露未发布内容存在性）。
func cultureNotFound() error {
	return kerrors.NotFound("文章不存在", "文章不存在或已删除")
}

// ---------------------------------------------------------------- 列表 / 详情

// List GET /v1/core/culture/list：已发布文章列表（含置顶；category='honor' 请走荣誉墙接口）。
func (s *CultureService) List(ctx context.Context, req *CultureListRequest) (*CultureListReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &CultureListRequest{}
	}
	category := strings.TrimSpace(req.Category)
	if category == "all" {
		category = ""
	}
	if category != "" {
		if !model.IsCultureCategory(category) {
			return nil, kerrors.BadRequest("参数错误", "栏目非法")
		}
		if category == model.CultureCategoryHonor {
			return nil, kerrors.BadRequest("参数错误", "荣誉墙请使用荣誉列表接口")
		}
	}
	page, pageSize := normalizeCulturePagination(req.Page, req.PageSize)
	articles, total, err := s.dal.ListArticles(ctx, dal.CultureArticleFilter{
		Category:        category,
		ExcludeCategory: model.CultureCategoryHonor,
		Statuses:        []string{model.CultureStatusPublished},
		Page:            page,
		PageSize:        pageSize,
		OrderByPinned:   true,
	})
	if err != nil {
		return nil, cultureMappedError("获取文章列表失败", "CultureService.List", err)
	}
	items, err := s.buildArticleItems(ctx, sess, articles, false)
	if err != nil {
		return nil, err
	}
	return &CultureListReply{
		Code:    0,
		Message: "获取文章列表成功",
		Data:    CultureListData{Page: page, PageSize: pageSize, Total: total, List: items},
	}, nil
}

// Favorites GET /v1/core/culture/favorites：我的收藏（仅已发布文章）。
func (s *CultureService) Favorites(ctx context.Context, page, pageSize int64) (*CultureListReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize = normalizeCulturePagination(page, pageSize)
	articles, total, err := s.dal.ListFavoriteArticles(ctx, sess.UserID, page, pageSize)
	if err != nil {
		return nil, cultureMappedError("获取我的收藏失败", "CultureService.Favorites", err)
	}
	items, err := s.buildArticleItems(ctx, sess, articles, false)
	if err != nil {
		return nil, err
	}
	return &CultureListReply{
		Code:    0,
		Message: "获取我的收藏成功",
		Data:    CultureListData{Page: page, PageSize: pageSize, Total: total, List: items},
	}, nil
}

// MyArticles GET /v1/core/culture/my-articles：我的投稿（含待审/驳回，返回正文供编辑页回填）。
func (s *CultureService) MyArticles(ctx context.Context, status string, page, pageSize int64) (*CultureListReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	status = strings.TrimSpace(status)
	statuses, err := cultureStatusFilter(status, true)
	if err != nil {
		return nil, err
	}
	page, pageSize = normalizeCulturePagination(page, pageSize)
	articles, total, err := s.dal.ListArticles(ctx, dal.CultureArticleFilter{
		Statuses: statuses,
		AuthorID: sess.UserID,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, cultureMappedError("获取我的投稿失败", "CultureService.MyArticles", err)
	}
	items, err := s.buildArticleItems(ctx, sess, articles, true)
	if err != nil {
		return nil, err
	}
	return &CultureListReply{
		Code:    0,
		Message: "获取我的投稿成功",
		Data:    CultureListData{Page: page, PageSize: pageSize, Total: total, List: items},
	}, nil
}

// ReviewList GET /v1/core/culture/review/list：待审列表（教师/助教/管理员）。
func (s *CultureService) ReviewList(ctx context.Context, status string, page, pageSize int64) (*CultureListReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if !canReviewCulture(sess) {
		return nil, kerrors.Forbidden("权限不足", "仅教师/助教/管理员可审核文化投稿")
	}
	status = strings.TrimSpace(status)
	if status == "" {
		status = model.CultureStatusPending
	}
	statuses, err := cultureStatusFilter(status, false)
	if err != nil {
		return nil, err
	}
	page, pageSize = normalizeCulturePagination(page, pageSize)
	articles, total, err := s.dal.ListArticles(ctx, dal.CultureArticleFilter{
		Statuses: statuses,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, cultureMappedError("获取待审列表失败", "CultureService.ReviewList", err)
	}
	items, err := s.buildArticleItems(ctx, sess, articles, true)
	if err != nil {
		return nil, err
	}
	return &CultureListReply{
		Code:    0,
		Message: "获取审核列表成功",
		Data:    CultureListData{Page: page, PageSize: pageSize, Total: total, List: items},
	}, nil
}

// cultureStatusFilter 解析状态过滤：status="" 且 allowAllDefault=true 表示全部；
// 显式 "all" 在任何场景都表示全部；其余必须是合法状态值。
func cultureStatusFilter(status string, allowAllDefault bool) ([]string, error) {
	if status == "all" {
		return nil, nil
	}
	if status == "" {
		if allowAllDefault {
			return nil, nil
		}
		return nil, kerrors.BadRequest("参数错误", "status 参数错误")
	}
	if !model.IsCultureStatus(status) {
		return nil, kerrors.BadRequest("参数错误", "status 参数错误")
	}
	return []string{status}, nil
}

// Detail GET /v1/core/culture/article：文章详情（已发布对登录用户可见；未发布仅作者/审核角色可见）。
func (s *CultureService) Detail(ctx context.Context, id int64) (*CultureDetailReply, error) {
	sess, err := requireCultureSession(ctx)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, kerrors.BadRequest("参数错误", "文章 ID 不能为空")
	}
	article, err := s.dal.GetArticle(ctx, id)
	if err != nil {
		return nil, cultureMappedError("获取文章详情失败", "CultureService.Detail", err)
	}
	if article == nil {
		return nil, cultureNotFound()
	}
	if !cultureArticleVisible(sess, article) {
		return nil, cultureNotFound()
	}
	// 阅读数 +1 best-effort：失败只记日志，不影响详情返回（spec §9.4）。
	if article.IsPublished() {
		if incErr := s.db.WithContext(ctx).Model(&model.CultureArticle{}).
			Where("id = ?", article.ID).
			UpdateColumn("view_count", gorm.Expr("view_count + 1")).Error; incErr != nil {
			log.Warnf("culture: 阅读数自增失败 article=%d: %v", article.ID, incErr)
		} else {
			article.ViewCount++
		}
	}
	items, err := s.buildArticleItems(ctx, sess, []model.CultureArticle{*article}, true)
	if err != nil {
		return nil, err
	}
	item := items[0]
	return &CultureDetailReply{
		Code:    0,
		Message: "获取文章详情成功",
		Data: CultureArticleDetail{
			CultureArticleItem: item,
			ReviewerID:         article.ReviewerID,
			CanEdit:            canEditCultureArticle(sess, article),
			CanDelete:          canDeleteCultureArticle(sess, article),
			CanReview:          canReviewCulture(sess) && article.Status == model.CultureStatusPending,
			CanPin:             canPinCulture(sess),
		},
	}, nil
}

// cultureArticleVisible 判断当前用户是否可见该文章：已发布所有人可见；否则仅作者与审核角色。
func cultureArticleVisible(sess *auth.Session, article *model.CultureArticle) bool {
	if sess == nil || article == nil {
		return false
	}
	if article.IsPublished() {
		return true
	}
	return sess.UserID == article.AuthorID || canReviewCulture(sess)
}

// buildArticleItems 批量装配文章列表行（作者名/点赞/收藏状态一次批量查询，避免 N+1）。
func (s *CultureService) buildArticleItems(ctx context.Context, sess *auth.Session, articles []model.CultureArticle, includeContent bool) ([]CultureArticleItem, error) {
	items := make([]CultureArticleItem, 0, len(articles))
	if len(articles) == 0 {
		return items, nil
	}
	articleIDs := make([]int64, 0, len(articles))
	authorIDs := make([]int64, 0, len(articles))
	for i := range articles {
		articleIDs = append(articleIDs, int64(articles[i].ID))
		authorIDs = append(authorIDs, articles[i].AuthorID)
	}
	authorBriefs := s.cultureUserBriefs(ctx, authorIDs)
	liked, err := s.dal.LikedArticleIDs(ctx, sess.UserID, articleIDs)
	if err != nil {
		return nil, cultureMappedError("获取点赞状态失败", "CultureService.buildArticleItems.Liked", err)
	}
	favorited, err := s.dal.FavoritedArticleIDs(ctx, sess.UserID, articleIDs)
	if err != nil {
		return nil, cultureMappedError("获取收藏状态失败", "CultureService.buildArticleItems.Favorited", err)
	}
	for i := range articles {
		article := &articles[i]
		item := CultureArticleItem{
			ID:            int64(article.ID),
			Category:      article.Category,
			Title:         article.Title,
			Summary:       article.Summary,
			CoverAssetID:  article.CoverAssetID,
			CoverURL:      cultureCoverURL(article.CoverAssetID),
			Tags:          cultureTagsOrEmpty(article.Tags),
			Status:        article.Status,
			Pinned:        article.Pinned,
			AuthorID:      article.AuthorID,
			PublishedAt:   cultureUnix(article.PublishedAt),
			CreatedAt:     article.CreatedAt.Unix(),
			UpdatedAt:     article.UpdatedAt.Unix(),
			ViewCount:     article.ViewCount,
			LikeCount:     article.LikeCount,
			FavoriteCount: article.FavoriteCount,
			Liked:         liked[int64(article.ID)],
			Favorited:     favorited[int64(article.ID)],
		}
		if brief, ok := authorBriefs[article.AuthorID]; ok {
			item.AuthorName = brief.Name
			item.AuthorAvatar = brief.Avatar
		}
		if includeContent {
			item.ContentMD = article.ContentMD
			item.RejectReason = article.RejectReason
		}
		items = append(items, item)
	}
	return items, nil
}

// cultureCoverURL 封面图相对地址（0 表示无封面）。
func cultureCoverURL(coverAssetID int64) string {
	if coverAssetID <= 0 {
		return ""
	}
	return cultureAssetFileURL(coverAssetID)
}

// cultureTagsOrEmpty 保证 JSON 数组不返回 null。
func cultureTagsOrEmpty(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	return tags
}

// cultureUnix 把可空时间转为 unix 秒（0=空）。
func cultureUnix(value *time.Time) int64 {
	if value == nil || value.IsZero() {
		return 0
	}
	return value.Unix()
}

// cultureUserBriefs 批量取用户展示信息；失败降级为空 map（作者名是展示字段，不阻塞读列表）。
func (s *CultureService) cultureUserBriefs(ctx context.Context, userIDs []int64) map[int64]contracts.UserBrief {
	result := make(map[int64]contracts.UserBrief)
	if len(userIDs) == 0 || s.userBridge == nil {
		return result
	}
	briefs, err := s.userBridge.GetUsersByIDs(ctx, dedupePositiveIDs(userIDs))
	if err != nil {
		log.Warnf("culture: 批量获取用户信息失败（降级为不显示作者名）: %v", err)
		return result
	}
	for id, brief := range briefs {
		result[id] = brief
	}
	return result
}

// dedupePositiveIDs 去重并过滤非正 ID。
func dedupePositiveIDs(ids []int64) []int64 {
	result := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}
