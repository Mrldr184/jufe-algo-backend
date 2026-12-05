package service

import (
	"context"
	"jufe-algo/api/core/v1/bulletin"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/microcosm-cc/bluemonday"
	"gorm.io/gorm"
)

// 公告正文/标题 XSS 清洗策略：正文允许 UGC 常见标签，标题按纯文本处理
var (
	bulletinSanitizer      = bluemonday.UGCPolicy()
	bulletinTitleSanitizer = bluemonday.StrictPolicy()
)

type BulletinService struct {
	bulletin.UnimplementedBulletinServer
	bulletinDal *dal.BulletinDal
}

func NewBulletinService(bulletinDal *dal.BulletinDal) *BulletinService {
	return &BulletinService{bulletinDal: bulletinDal}
}

// bulletinSession 读取当前登录会话；缺失时返回 nil（接口按既有 Code 语义返回权限不足）。
func bulletinSession(ctx context.Context) *auth.Session {
	sess, err := auth.FromContext(ctx)
	if err != nil {
		return nil
	}
	return sess
}

// bulletinError 内部记录原始错误，对外仅返回通用中文提示（SEC-17）。
func bulletinError(reason, operation string, cause error) error {
	log.Errorf("%s failed: %v", operation, cause)
	return errors.InternalServer(reason, "服务器内部错误，请稍后重试")
}

// modelToProto 将 GORM 模型转换为 proto 消息
func (s *BulletinService) modelToProto(m *model.Bulletin) *bulletin.BulletinInfo {
	return &bulletin.BulletinInfo{
		Id:         m.ID,
		Title:      m.Title,
		Content:    m.Content,
		AuthorId:   m.AuthorID,
		AuthorName: m.AuthorName,
		IsPinned:   m.IsPinned,
		CreatedAt:  m.CreatedAt.Unix(),
		UpdatedAt:  m.UpdatedAt.Unix(),
	}
}

// Create 创建公告（教练/管理员）
func (s *BulletinService) Create(ctx context.Context, req *bulletin.CreateBulletinReq) (*bulletin.CreateBulletinRes, error) {
	// 权限校验：公告管理归教练/管理员（CanManageBulletin，强类型能力方法，避免按角色数字比较漏掉教练或管理员）。
	sess := bulletinSession(ctx)
	if sess == nil || !sess.CanManageBulletin() {
		return &bulletin.CreateBulletinRes{
			Code:    1,
			Message: "权限不足，仅教练和管理员可发布公告",
		}, nil
	}

	// 参数校验
	if req.Title == "" {
		return &bulletin.CreateBulletinRes{
			Code:    2,
			Message: "标题不能为空",
		}, nil
	}
	if req.Content == "" {
		return &bulletin.CreateBulletinRes{
			Code:    3,
			Message: "内容不能为空",
		}, nil
	}

	// XSS 清洗：标题按纯文本（去标签），正文按 UGC 白名单
	title := bulletinTitleSanitizer.Sanitize(req.Title)
	content := bulletinSanitizer.Sanitize(req.Content)
	if title == "" {
		return &bulletin.CreateBulletinRes{
			Code:    2,
			Message: "标题不能为空",
		}, nil
	}
	if content == "" {
		return &bulletin.CreateBulletinRes{
			Code:    3,
			Message: "内容不能为空",
		}, nil
	}

	m := &model.Bulletin{
		Title:      title,
		Content:    content,
		AuthorID:   sess.UserID,
		AuthorName: sess.Name,
		IsPinned:   req.IsPinned,
	}
	if err := s.bulletinDal.Create(m); err != nil {
		return nil, bulletinError("创建失败", "BulletinService.Create", err)
	}

	return &bulletin.CreateBulletinRes{
		Code:    0,
		Message: "success",
		Data:    s.modelToProto(m),
	}, nil
}

// Update 更新公告（教练/管理员）
func (s *BulletinService) Update(ctx context.Context, req *bulletin.UpdateBulletinReq) (*bulletin.UpdateBulletinRes, error) {
	// 权限校验
	if sess := bulletinSession(ctx); sess == nil || !sess.CanManageBulletin() {
		return &bulletin.UpdateBulletinRes{
			Code:    1,
			Message: "权限不足",
		}, nil
	}

	// 验证存在性
	_, err := s.bulletinDal.GetById(req.Id)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return &bulletin.UpdateBulletinRes{
				Code:    2,
				Message: "公告不存在",
			}, nil
		}
		return nil, bulletinError("查询失败", "BulletinService.Update.GetById", err)
	}

	// 构建更新字段（落库前做 XSS 清洗）
	updates := make(map[string]interface{})
	if req.Title != "" {
		title := bulletinTitleSanitizer.Sanitize(req.Title)
		if title == "" {
			return &bulletin.UpdateBulletinRes{
				Code:    3,
				Message: "标题不能为空",
			}, nil
		}
		updates["title"] = title
	}
	if req.Content != "" {
		content := bulletinSanitizer.Sanitize(req.Content)
		if content == "" {
			return &bulletin.UpdateBulletinRes{
				Code:    3,
				Message: "内容不能为空",
			}, nil
		}
		updates["content"] = content
	}
	updates["is_pinned"] = req.IsPinned

	if len(updates) == 0 {
		return &bulletin.UpdateBulletinRes{
			Code:    3,
			Message: "无需更新的字段",
		}, nil
	}

	if err := s.bulletinDal.Update(req.Id, updates); err != nil {
		return nil, bulletinError("更新失败", "BulletinService.Update", err)
	}

	// 重新查询获取最新数据
	updated, err := s.bulletinDal.GetById(req.Id)
	if err != nil {
		return nil, bulletinError("查询失败", "BulletinService.Update.Reload", err)
	}

	return &bulletin.UpdateBulletinRes{
		Code:    0,
		Message: "success",
		Data:    s.modelToProto(updated),
	}, nil
}

// Delete 删除公告（教练/管理员）
func (s *BulletinService) Delete(ctx context.Context, req *bulletin.DeleteBulletinReq) (*bulletin.DeleteBulletinRes, error) {
	// 权限校验
	if sess := bulletinSession(ctx); sess == nil || !sess.CanManageBulletin() {
		return &bulletin.DeleteBulletinRes{
			Code:    1,
			Message: "权限不足",
		}, nil
	}

	// 验证存在性
	_, err := s.bulletinDal.GetById(req.Id)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return &bulletin.DeleteBulletinRes{
				Code:    2,
				Message: "公告不存在",
			}, nil
		}
		return nil, bulletinError("查询失败", "BulletinService.Delete.GetById", err)
	}

	if err := s.bulletinDal.Delete(req.Id); err != nil {
		return nil, bulletinError("删除失败", "BulletinService.Delete", err)
	}

	return &bulletin.DeleteBulletinRes{
		Code:    0,
		Message: "success",
	}, nil
}

// Get 获取公告详情（公开）
func (s *BulletinService) Get(ctx context.Context, req *bulletin.GetBulletinReq) (*bulletin.GetBulletinRes, error) {
	m, err := s.bulletinDal.GetById(req.Id)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return &bulletin.GetBulletinRes{
				Code:    2,
				Message: "公告不存在",
			}, nil
		}
		return nil, bulletinError("查询失败", "BulletinService.Get", err)
	}

	return &bulletin.GetBulletinRes{
		Code:    0,
		Message: "success",
		Data:    s.modelToProto(m),
	}, nil
}

// List 分页获取公告列表（公开）
func (s *BulletinService) List(ctx context.Context, req *bulletin.ListBulletinReq) (*bulletin.ListBulletinRes, error) {
	page := req.Page
	if page < 1 {
		page = 1
	}
	pageSize := req.PageSize
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}

	bulletins, total, err := s.bulletinDal.List(page, pageSize)
	if err != nil {
		return nil, bulletinError("查询失败", "BulletinService.List", err)
	}

	data := make([]*bulletin.BulletinInfo, 0, len(bulletins))
	for i := range bulletins {
		data = append(data, s.modelToProto(&bulletins[i]))
	}

	return &bulletin.ListBulletinRes{
		Code:     0,
		Message:  "success",
		Data:     data,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}
