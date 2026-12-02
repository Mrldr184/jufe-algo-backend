package service

import (
	"context"
	"cwxu-algo/api/user/v1/profile"
	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/user/internal/biz"
	"cwxu-algo/app/user/internal/data/dal"
	"cwxu-algo/app/user/internal/data/model"
	stderrors "errors"
	"fmt"
	"strconv"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

var (
	UpdateForbidden = errors.Forbidden("禁止访问", "您无权更新该用户资料")
	InternalServer  = errors.InternalServer("内部错误", "内部错误")
)

// maxProfilePageSize 用户列表单页上限（DATA-09 / API-05）。
const maxProfilePageSize = 100

// normalizeProfilePageSize 把用户列表单页大小收敛到 [1, maxProfilePageSize]；
// 非正数回落到默认 10，超限按上限截断。
func normalizeProfilePageSize(pageSize int64) int64 {
	if pageSize < 1 {
		return 10
	}
	if pageSize > maxProfilePageSize {
		return maxProfilePageSize
	}
	return pageSize
}

type ProfileService struct {
	profile.UnimplementedProfileServer
	profileDal     *dal.ProfileDal
	profileUseCase *biz.ProfileUseCase
	// coreBridge 由 core_data 模块注入，进程内直调，替代旧的 coreDataRPC。
	coreBridge contracts.CoreBridge
	db         *gorm.DB
	rdb        *redis.Client
}

type ChangePasswordRequest struct {
	UserId      int64  `json:"userId"`
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

type ChangePasswordReply struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type DeleteUserRequest struct {
	UserId int64 `json:"userId"`
}

type DeleteUserReply struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func (p *ProfileService) GetByName(ctx context.Context, req *profile.GetByNameReq) (*profile.GetByNameRes, error) {
	userList, err := p.profileDal.GetByName(ctx, req.Name)
	if err != nil {
		return nil, errors.InternalServer("内部错误", "查询时出错")
	}
	res := &profile.GetByNameRes{List: make([]*profile.GetByNameRes_UserList, 0)}
	for _, v := range userList {
		t := &profile.GetByNameRes_UserList{
			UserId: int64(v.ID),
			Name:   v.Name,
		}
		res.List = append(res.List, t)
	}
	return res, nil
}

func (p *ProfileService) MoveGroup(ctx context.Context, req *profile.MoveGroupReq) (*profile.MoveGroupRes, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	// 分组管理归教练/管理员（AUTH-03 / 3B.2），禁止用角色数字大小比较。
	if !sess.CanManageGroup() {
		return nil, errors.Forbidden("权限不足", "需要教练或管理员权限操作")
	}
	err = p.profileDal.MoveGroup(ctx, req.UserId, req.GroupId)
	if err != nil {
		return nil, internalError("移动失败", "ProfileService.MoveGroup", err)
	}
	return &profile.MoveGroupRes{
		Code:    0,
		Message: "移动成功",
	}, nil
}

func (p *ProfileService) GetList(ctx context.Context, req *profile.GetListReq) (*profile.GetListRes, error) {
	// DATA-09：pageSize 限定在 [1,100]，避免一次拉全表。
	pageSize := normalizeProfilePageSize(req.PageSize)
	pf, total, err := p.profileUseCase.GetList(ctx, pageSize, req.PageNum)
	if err != nil {
		return nil, InternalServer
	}
	ids := make([]int64, 0)
	for _, v := range pf {
		ids = append(ids, int64(v.ID))
	}
	// 获取最后一次提交时间：进程内直调 core_data 模块，替代旧的 coreDataRPC。
	if p.coreBridge == nil {
		return nil, InternalServer
	}
	timeMap, err := p.coreBridge.GetLastSubmitTimes(ctx, ids)
	if err != nil {
		return nil, InternalServer
	}

	res := &profile.GetListRes{
		List:  make([]*profile.GetListRes_List, 0),
		Total: total,
	}
	for _, v := range pf {
		var t string
		if v, ok := timeMap[int64(v.ID)]; ok {
			t = strconv.Itoa(int(v))
		}
		res.List = append(res.List, &profile.GetListRes_List{
			UserId:     uint64(v.ID),
			Username:   v.Username,
			Name:       v.Name,
			Avatar:     v.Avatar,
			GroupId:    v.GroupId,
			RoleId:     int32(v.RoleID),
			LastSubmit: t,
		})
	}
	return res, nil
}

func (p *ProfileService) Update(ctx context.Context, req *profile.UpdateReq) (*profile.UpdateRes, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	// 资料编辑限本人或管理员（教练不能改其他学生资料）。
	if !sess.CanEditProfile(int64(req.UserId)) {
		return nil, UpdateForbidden
	}
	// 构建 User
	pro := model.User{
		Model:  gorm.Model{ID: uint(req.UserId)},
		Avatar: req.Avatar,
		Name:   req.Name,
		Email:  req.Email,
	}
	if err := p.profileDal.Update(ctx, pro); err != nil {
		return nil, internalError("更新失败", "ProfileService.Update", err)
	}
	return &profile.UpdateRes{
		Code:    0,
		Message: "更新成功",
	}, nil
}

func (p *ProfileService) ChangePassword(ctx context.Context, req *ChangePasswordRequest) (*ChangePasswordReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.UserId == 0 || req.NewPassword == "" {
		return nil, errors.BadRequest("参数错误", "用户ID和新密码不能为空")
	}

	isAdmin := sess.IsAdmin()
	isSelf := sess.UserID == req.UserId
	// 改密目标校验：本人或管理员（CanEditProfile）。
	if !sess.CanEditProfile(req.UserId) {
		return nil, errors.Forbidden("权限不足", "只能修改自己的密码")
	}

	target, err := p.profileDal.GetById(ctx, req.UserId)
	if err != nil {
		return nil, errors.BadRequest("用户不存在", "用户不存在")
	}
	if target.RoleID == permission.RoleAdmin && !isSelf {
		return nil, errors.Forbidden("权限不足", "不能重置其他管理员密码")
	}

	if isSelf {
		if req.OldPassword == "" {
			return nil, errors.BadRequest("参数错误", "请输入旧密码")
		}
		validPassword, _ := verifyPassword(target.Password, req.OldPassword)
		if !validPassword {
			return &ChangePasswordReply{Success: false, Message: "旧密码错误"}, nil
		}
	}

	newPasswordHash, err := hashPassword(req.NewPassword)
	if err != nil {
		return nil, errors.InternalServer("内部错误", "密码加密失败")
	}
	if err := p.profileDal.ChangePassword(ctx, req.UserId, newPasswordHash); err != nil {
		return nil, internalError("修改密码失败", "ProfileService.ChangePassword", err)
	}
	recordUserOperation(ctx, p.profileDal, "profile.change_password", "user", req.UserId, map[string]any{
		"isSelf":  isSelf,
		"isAdmin": isAdmin,
	})
	return &ChangePasswordReply{Success: true, Message: "密码已更新"}, nil
}

func (p *ProfileService) DeleteUser(ctx context.Context, req *DeleteUserRequest) (*DeleteUserReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.UserId == 0 {
		return nil, errors.BadRequest("参数错误", "用户ID不能为空")
	}

	target, err := p.profileDal.GetById(ctx, req.UserId)
	if err != nil {
		return nil, errors.BadRequest("用户不存在", "用户不存在")
	}
	if !canDeleteUser(sess.UserID, sess.RoleID, req.UserId, target.RoleID) {
		return nil, errors.Forbidden("权限不足", "仅管理员可删除非管理员用户，且不能删除当前登录账号")
	}

	if p.coreBridge == nil {
		return nil, errors.InternalServer("内部错误", "core_data 模块未就绪")
	}
	// 0B+1A：users 软删与 core_data 用户数据清理必须在同一事务内完成（100% ACID）。
	// 软删与团队交接逻辑原在 dal.DeleteUser；dal 不在本卡写作用域，这里内联同一套逻辑，
	// 并在事务内调用 coreBridge.PurgeUserDataTx（实现仍强制留在 core_data 模块）。
	err = p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Where("id = ?", req.UserId).First(&user).Error; err != nil {
			if stderrors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("用户不存在")
			}
			return err
		}

		if user.GroupId != 0 {
			var group model.Group
			groupErr := tx.Where("id = ? AND owner_id = ?", user.GroupId, req.UserId).First(&group).Error
			if groupErr != nil && !stderrors.Is(groupErr, gorm.ErrRecordNotFound) {
				return groupErr
			}
			if groupErr == nil {
				var replacement model.User
				replacementErr := tx.Select("id").
					Where("group_id = ? AND id <> ?", user.GroupId, req.UserId).
					Order("id").
					First(&replacement).Error
				newOwnerId := int64(0)
				if replacementErr != nil && !stderrors.Is(replacementErr, gorm.ErrRecordNotFound) {
					return replacementErr
				}
				if replacementErr == nil {
					newOwnerId = int64(replacement.ID)
				}
				if err := tx.Model(&model.Group{}).Where("id = ?", user.GroupId).Update("owner_id", newOwnerId).Error; err != nil {
					return err
				}
			}
		}

		// AUTH-06：删号置 token_version = -1，事务提交后写 Redis 吊销标记，旧 Cookie 秒级失效。
		if err := p.profileDal.MarkUserDeleted(tx, req.UserId); err != nil {
			return err
		}
		if err := tx.Where("inviter_id = ? OR invitee_id = ?", req.UserId, req.UserId).Delete(&model.GroupInvite{}).Error; err != nil {
			return err
		}
		result := tx.Delete(&model.User{}, req.UserId)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("用户不存在")
		}
		return p.coreBridge.PurgeUserDataTx(ctx, tx, req.UserId)
	})
	if err != nil {
		return nil, internalError("删除用户失败", "ProfileService.DeleteUser", err)
	}
	// 事务提交后吊销该用户全部旧会话（AUTH-06）。DB 已提交是事实源：
	// Redis 写失败按「吊销标记降级」处理（dal.RevokeUserSessions 内 ERROR 日志 + 重试一次），
	// 不回滚删除、不向用户返回错误。
	p.profileDal.RevokeUserSessions(ctx, req.UserId, -1)
	// 事务提交后再清缓存，避免回滚时缓存已失效。
	p.coreBridge.InvalidateUserCache(ctx, req.UserId)
	_ = p.rdb.Del(ctx, fmt.Sprintf("user:%d:profile", req.UserId))
	recordUserOperation(ctx, p.profileDal, "profile.delete_user", "user", req.UserId, map[string]any{
		"username": target.Username,
		"roleId":   target.RoleID,
	})
	return &DeleteUserReply{Success: true, Message: "用户已删除"}, nil
}

func (p *ProfileService) GetById(ctx context.Context, req *profile.GetByIdReq) (*profile.GetByIdRes, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	pf, err := p.profileDal.GetById(ctx, req.UserId)
	if err != nil {
		return nil, internalError("查询用户失败", "ProfileService.GetById", err)
	}
	// 获取 platform spider 信息：进程内直调 core_data 模块，替代旧的 coreDataRPC。
	if p.coreBridge == nil {
		return nil, errors.InternalServer("内部错误", "core_data 模块未就绪")
	}
	accounts, err := p.coreBridge.GetUserSpiders(ctx, req.UserId)
	if err != nil {
		return nil, internalError("查询用户 OJ 账号失败", "ProfileService.GetById", err)
	}
	spiders := make([]*profile.GetByIdRes_Spiders, 0, len(accounts))
	for _, v := range accounts {
		spiders = append(spiders, &profile.GetByIdRes_Spiders{
			Platform: v.Platform,
			Username: v.Username,
		})
	}
	// PII 脱敏：仅本人或管理员可见 email / emailEnabled
	email := ""
	emailEnabled := false
	if sess.UserID == req.UserId || sess.IsAdmin() {
		email = pf.Email
		emailEnabled = pf.EmailEnabled
	}
	return &profile.GetByIdRes{
		UserId:       uint64(pf.ID),
		Username:     pf.Username,
		Name:         pf.Name,
		Email:        email,
		Avatar:       pf.Avatar,
		GroupId:      pf.GroupId,
		Spiders:      spiders,
		EmailEnabled: emailEnabled,
		RoleId:       int32(pf.RoleID),
	}, nil
}

func NewProfileService(
	profileDal *dal.ProfileDal,
	coreBridge contracts.CoreBridge,
	profileUseCase *biz.ProfileUseCase,
	db *gorm.DB,
	rdb *redis.Client,
) *ProfileService {
	return &ProfileService{
		profileDal:     profileDal,
		coreBridge:     coreBridge,
		profileUseCase: profileUseCase,
		db:             db,
		rdb:            rdb,
	}
}

// GetUserIdsByGroup 根据组ID获取用户ID列表
func (p *ProfileService) GetUserIdsByGroup(ctx context.Context, req *profile.GetUserIdsByGroupReq) (*profile.GetUserIdsByGroupRes, error) {
	ids, err := p.profileUseCase.GetUserIdsByGroup(ctx, req.GroupId)
	if err != nil {
		return nil, internalError("查询分组用户失败", "ProfileService.GetUserIdsByGroup", err)
	}
	return &profile.GetUserIdsByGroupRes{
		UserIds: ids,
	}, nil
}

// GetByIds 批量获取用户简要信息（供排行榜等场景使用）
func (p *ProfileService) GetByIds(ctx context.Context, req *profile.GetByIdsReq) (*profile.GetByIdsRes, error) {
	profiles, err := p.profileUseCase.GetByIds(ctx, req.UserIds)
	if err != nil {
		return nil, internalError("批量查询用户失败", "ProfileService.GetByIds", err)
	}
	list := make([]*profile.GetByIdsRes_UserProfile, 0, len(profiles))
	for _, v := range profiles {
		list = append(list, &profile.GetByIdsRes_UserProfile{
			UserId:   int64(v.ID),
			Username: v.Username,
			Name:     v.Name,
			Avatar:   v.Avatar,
			GroupId:  v.GroupId,
		})
	}
	return &profile.GetByIdsRes{Profiles: list}, nil
}

// SetEmailEnabled 设置用户邮件发送开关
func (p *ProfileService) SetEmailEnabled(ctx context.Context, req *profile.SetEmailEnabledReq) (*profile.SetEmailEnabledRes, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	// 邮件开关属于个人资料设置：本人或管理员。
	if !sess.CanEditProfile(req.UserId) {
		return nil, UpdateForbidden
	}
	err = p.profileDal.SetEmailEnabled(ctx, req.UserId, req.Enabled)
	if err != nil {
		return nil, internalError("设置邮件开关失败", "ProfileService.SetEmailEnabled", err)
	}
	return &profile.SetEmailEnabledRes{
		Code:    0,
		Message: "设置成功",
	}, nil
}
