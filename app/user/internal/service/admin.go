package service

// 后台用户管理（spec §6.4 / §12.2.1）：仅管理员可用。
//   - GET  /v1/user/admin/user/list：学号/班级/角色/状态列表（邮箱仅管理员可见）
//   - POST /v1/user/admin/user/update-org：改学号/班级/角色/状态/is_test（角色或状态变化强制重登）
//   - POST /v1/user/admin/user/reset-password：重置为一次性临时密码（token_version+1 强制重登）

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

const (
	adminUserDefaultPageSize = 20
	adminUserMaxPageSize     = 100
	adminTempPasswordBytes   = 9 // base64url(9 bytes) = 12 字符临时密码
)

// AdminService 后台用户管理服务。
type AdminService struct {
	db         *gorm.DB
	profileDal *dal.ProfileDal
}

// NewAdminService 构造后台用户管理服务。
func NewAdminService(d *data.Data, profileDal *dal.ProfileDal) *AdminService {
	return &AdminService{db: d.DB, profileDal: profileDal}
}

// AdminUserListRequest GET /v1/user/admin/user/list 查询参数。
// RoleID / ClassID 用字符串接收，避免 form 解析区分「未传」与「传 0」的歧义（0 是学生角色/未分班）。
type AdminUserListRequest struct {
	Page     int64  `json:"page" form:"page"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
	Keyword  string `json:"keyword" form:"keyword"`
	ClassID  int64  `json:"classId" form:"classId"`
	RoleID   string `json:"roleId" form:"roleId"`
	Status   string `json:"status" form:"status"`
}

// AdminUserItem 后台用户列表行（邮箱仅管理员可见，因此这里总是返回）。
type AdminUserItem struct {
	UserID            int64  `json:"userId"`
	Username          string `json:"username"`
	Name              string `json:"name"`
	Email             string `json:"email"`
	Avatar            string `json:"avatar"`
	RoleID            int    `json:"roleId"`
	RoleName          string `json:"roleName"`
	StudentID7        string `json:"studentId7"`
	StudentID10       string `json:"studentId10"`
	ClassID           int64  `json:"classId"`
	ClassName         string `json:"className"`
	ElectiveClassID   int64  `json:"electiveClassId"`
	ElectiveClassName string `json:"electiveClassName"`
	Status            string `json:"status"`
	IsTest            bool   `json:"isTest"`
	CreatedAt         int64  `json:"createdAt"`
}

// AdminUserListReply GET /v1/user/admin/user/list 响应。
type AdminUserListReply struct {
	Code     int64           `json:"code"`
	Message  string          `json:"message"`
	Page     int64           `json:"page"`
	PageSize int64           `json:"pageSize"`
	Total    int64           `json:"total"`
	List     []AdminUserItem `json:"list"`
}

// ListUsers 后台用户列表（含学号/班级/角色/状态）。
func (a *AdminService) ListUsers(ctx context.Context, req *AdminUserListRequest) (*AdminUserListReply, error) {
	if err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		req = &AdminUserListRequest{}
	}
	page := req.Page
	if page < 1 {
		page = 1
	}
	pageSize := req.PageSize
	if pageSize < 1 {
		pageSize = adminUserDefaultPageSize
	}
	if pageSize > adminUserMaxPageSize {
		pageSize = adminUserMaxPageSize
	}
	query := a.db.WithContext(ctx).Model(&model.User{})
	if keyword := strings.TrimSpace(req.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		// v1 单学号列：keyword 同时按 10 位原值 student_id 与 7 位派生列 student_id_7 精确匹配。
		query = query.Where("username ILIKE ? OR name ILIKE ? OR student_id = ? OR student_id_7 = ?",
			like, like, keyword, keyword)
	}
	if req.ClassID > 0 {
		query = query.Where("(class_id = ? OR elective_class_id = ?)", req.ClassID, req.ClassID)
	}
	if roleText := strings.TrimSpace(req.RoleID); roleText != "" {
		roleID, convErr := strconv.Atoi(roleText)
		if convErr != nil || !permission.IsValid(roleID) {
			return nil, kerrors.BadRequest("参数错误", "roleId 无效")
		}
		query = query.Where("role_id = ?", roleID)
	}
	if status := strings.TrimSpace(req.Status); status != "" {
		if !IsUserStatusValid(status) {
			return nil, kerrors.BadRequest("参数错误", "status 无效")
		}
		query = query.Where("status = ?", status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		log.Errorf("admin user list: 统计用户失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询用户失败，请稍后重试")
	}
	var users []model.User
	if err := query.Order("id ASC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&users).Error; err != nil {
		log.Errorf("admin user list: 查询用户失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询用户失败，请稍后重试")
	}
	classIDs := make([]int64, 0, len(users)*2)
	for i := range users {
		if id := users[i].ClassIDOrZero(); id > 0 {
			classIDs = append(classIDs, id)
		}
		if id := users[i].ElectiveClassIDOrZero(); id > 0 {
			classIDs = append(classIDs, id)
		}
	}
	classes, err := loadClassesByIDs(ctx, a.db, classIDs)
	if err != nil {
		log.Errorf("admin user list: 查询班级失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询用户失败，请稍后重试")
	}
	list := make([]AdminUserItem, 0, len(users))
	for i := range users {
		u := &users[i]
		status := strings.TrimSpace(u.Status)
		if status == "" {
			status = UserStatusActive
		}
		item := AdminUserItem{
			UserID:          int64(u.ID),
			Username:        u.Username,
			Name:            u.Name,
			Email:           u.Email,
			Avatar:          u.Avatar,
			RoleID:          u.RoleID,
			RoleName:        permission.String(u.RoleID),
			StudentID7:      u.StudentID7OrEmpty(), // DB 生成列派生，只读
			StudentID10:     u.StudentIDOrEmpty(),  // student_id 原始 10 位，只读
			ClassID:         u.ClassIDOrZero(),
			ElectiveClassID: u.ElectiveClassIDOrZero(),
			Status:          status,
			IsTest:          u.IsTest,
			CreatedAt:       u.CreatedAt.Unix(),
		}
		if c, ok := classes[item.ClassID]; ok {
			item.ClassName = c.Name
		}
		if c, ok := classes[item.ElectiveClassID]; ok {
			item.ElectiveClassName = c.Name
		}
		list = append(list, item)
	}
	return &AdminUserListReply{
		Code:     0,
		Message:  "获取用户列表成功",
		Page:     page,
		PageSize: pageSize,
		Total:    total,
		List:     list,
	}, nil
}

// AdminUpdateOrgRequest POST /v1/user/admin/user/update-org 请求体。
// 指针字段用于区分「未传」（不改）与「传空」（清空学号/班级）。
type AdminUpdateOrgRequest struct {
	UserID          int64   `json:"userId"`
	StudentID7      *string `json:"studentId7"`
	StudentID10     *string `json:"studentId10"`
	ClassID         *int64  `json:"classId"`
	ElectiveClassID *int64  `json:"electiveClassId"`
	Status          string  `json:"status"`
	RoleID          *int    `json:"roleId"`
	IsTest          *bool   `json:"isTest"`
}

// AdminUpdateOrgReply POST /v1/user/admin/user/update-org 响应。
type AdminUpdateOrgReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// UpdateOrg 管理员修改用户组织信息（学号/班级/角色/状态/is_test）。
func (a *AdminService) UpdateOrg(ctx context.Context, req *AdminUpdateOrgRequest) (*AdminUpdateOrgReply, error) {
	sess, err := requireAdminSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "userId 不能为空")
	}
	target, err := a.profileDal.GetById(ctx, req.UserID)
	if err != nil {
		return nil, kerrors.BadRequest("用户不存在", "用户不存在")
	}
	if sess.UserID == req.UserID && (req.RoleID != nil || req.Status != "") {
		return nil, kerrors.Forbidden("权限不足", "不能修改自己的角色或状态")
	}
	if target.RoleID == permission.RoleAdmin && (req.RoleID != nil || req.Status != "") {
		return nil, kerrors.Forbidden("权限不足", "不能修改其他管理员的角色或状态")
	}

	updates := map[string]any{}
	// 1. 学号：接受 7 位或 10 位输入，service 层归一成 10 位后只写单列 student_id；
	//    两个兼容字段都传空表示清空。student_id_7 是 DB 生成列，禁止写。
	if req.StudentID7 != nil || req.StudentID10 != nil {
		raw := ""
		if req.StudentID10 != nil && strings.TrimSpace(*req.StudentID10) != "" {
			raw = *req.StudentID10
		} else if req.StudentID7 != nil {
			raw = *req.StudentID7
		}
		if strings.TrimSpace(raw) == "" {
			updates["student_id"] = nil
		} else {
			studentNo, normalizeErr := NormalizeStudentNo(raw)
			if normalizeErr != nil {
				return nil, kerrors.BadRequest("学号格式错误", normalizeErr.Error())
			}
			var conflict int64
			if convErr := a.db.WithContext(ctx).Model(&model.User{}).
				Where("id <> ? AND student_id = ?", req.UserID, studentNo.ID10).
				Count(&conflict).Error; convErr != nil {
				log.Errorf("admin update org: 校验学号冲突失败: %v", convErr)
				return nil, kerrors.InternalServer("保存失败", "保存失败，请稍后重试")
			}
			if conflict > 0 {
				return nil, kerrors.New(409, "学号已被占用", "该学号已被其他用户占用")
			}
			updates["student_id"] = studentNo.ID10
		}
	}
	// 2. 班级：0 表示清空；非 0 必须存在且类型匹配。
	if req.ClassID != nil {
		if err := a.validateClassForType(ctx, *req.ClassID, model.ClassTypeAdmin); err != nil {
			return nil, err
		}
		if *req.ClassID == 0 {
			updates["class_id"] = nil
		} else {
			updates["class_id"] = *req.ClassID
		}
	}
	if req.ElectiveClassID != nil {
		if err := a.validateClassForType(ctx, *req.ElectiveClassID, model.ClassTypeElective); err != nil {
			return nil, err
		}
		if *req.ElectiveClassID == 0 {
			updates["elective_class_id"] = nil
		} else {
			updates["elective_class_id"] = *req.ElectiveClassID
		}
	}
	// 3. 状态 / 角色 / 测试号：变化时强制重登（token_version+1）。
	statusChanged := false
	if status := strings.TrimSpace(req.Status); status != "" {
		if !IsUserStatusValid(status) {
			return nil, kerrors.BadRequest("参数错误", "status 只能是 active/left/graduated/disabled")
		}
		if status != target.Status {
			statusChanged = true
			updates["status"] = status
		}
	}
	roleChanged := false
	if req.RoleID != nil {
		if !permission.IsValid(*req.RoleID) {
			return nil, kerrors.BadRequest("参数错误", "无效的角色 ID")
		}
		if *req.RoleID != target.RoleID {
			roleChanged = true
			updates["role_id"] = *req.RoleID
		}
	}
	if req.IsTest != nil {
		updates["is_test"] = *req.IsTest
	}
	if len(updates) == 0 {
		return &AdminUpdateOrgReply{Code: 0, Message: "没有需要更新的字段"}, nil
	}

	newTokenVersion := 0
	updateErr := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if statusChanged || roleChanged {
			updates["token_version"] = gorm.Expr("token_version + 1")
		}
		result := tx.Model(&model.User{}).Where("id = ?", req.UserID).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if statusChanged || roleChanged {
			return tx.Model(&model.User{}).Where("id = ?", req.UserID).Pluck("token_version", &newTokenVersion).Error
		}
		return nil
	})
	if updateErr != nil {
		log.Errorf("admin update org: 更新失败 userID=%d err=%v", req.UserID, updateErr)
		return nil, kerrors.InternalServer("保存失败", "保存失败，请稍后重试")
	}
	if statusChanged || roleChanged {
		a.profileDal.RevokeUserSessions(ctx, req.UserID, newTokenVersion)
	}
	detail := map[string]any{"statusChanged": statusChanged, "roleChanged": roleChanged}
	if req.RoleID != nil {
		detail["newRoleId"] = *req.RoleID
	}
	if status := strings.TrimSpace(req.Status); status != "" {
		detail["newStatus"] = status
	}
	a.recordAdminOperation(ctx, "admin.user.update_org", req.UserID, detail)
	// 学号变更后同步名单占用：把新学号匹配的待认领条目挂到该用户并标记 claimed。
	if value, ok := updates["student_id"]; ok {
		if newID10, isString := value.(string); isString && newID10 != "" {
			if err := a.syncRosterClaim(ctx, req.UserID, newID10); err != nil {
				log.Errorf("admin update org: 同步名单占用失败 userID=%d err=%v", req.UserID, err)
			}
		}
	}
	return &AdminUpdateOrgReply{Code: 0, Message: "更新成功"}, nil
}

// AdminResetPasswordRequest POST /v1/user/admin/user/reset-password 请求体。
type AdminResetPasswordRequest struct {
	UserID int64 `json:"userId"`
}

// AdminResetPasswordReply 重置密码响应：临时密码仅本次返回，后台要求二次展示。
type AdminResetPasswordReply struct {
	Code         int64  `json:"code"`
	Message      string `json:"message"`
	TempPassword string `json:"tempPassword"`
}

// ResetPassword 管理员重置密码：生成一次性临时密码，token_version+1 强制重登。
func (a *AdminService) ResetPassword(ctx context.Context, req *AdminResetPasswordRequest) (*AdminResetPasswordReply, error) {
	sess, err := requireAdminSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "userId 不能为空")
	}
	target, err := a.profileDal.GetById(ctx, req.UserID)
	if err != nil {
		return nil, kerrors.BadRequest("用户不存在", "用户不存在")
	}
	if target.RoleID == permission.RoleAdmin && target.ID != uint(sess.UserID) {
		return nil, kerrors.Forbidden("权限不足", "不能重置其他管理员密码")
	}
	tempPassword, err := randomTempPassword()
	if err != nil {
		log.Errorf("admin reset password: 生成临时密码失败: %v", err)
		return nil, kerrors.InternalServer("重置失败", "重置密码失败，请稍后重试")
	}
	passwordHash, err := hashPassword(tempPassword)
	if err != nil {
		log.Errorf("admin reset password: 密码加密失败: %v", err)
		return nil, kerrors.InternalServer("重置失败", "重置密码失败，请稍后重试")
	}
	if err := a.profileDal.ResetPassword(ctx, req.UserID, passwordHash); err != nil {
		log.Errorf("admin reset password: 更新失败 userID=%d err=%v", req.UserID, err)
		return nil, kerrors.InternalServer("重置失败", "重置密码失败，请稍后重试")
	}
	a.recordAdminOperation(ctx, "admin.user.reset_password", req.UserID, map[string]any{"targetRole": target.RoleID})
	return &AdminResetPasswordReply{Code: 0, Message: "密码已重置", TempPassword: tempPassword}, nil
}

// requireAdminSession 要求管理员登录态；未登录 401，非管理员 403。
func requireAdminSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	if !sess.CanAccessAdmin() {
		return nil, kerrors.Forbidden("权限不足", "仅管理员可访问后台用户管理")
	}
	return sess, nil
}

func requireAdmin(ctx context.Context) error {
	_, err := requireAdminSession(ctx)
	return err
}

// validateClassForType 校验班级存在且类型匹配；0 表示清空（合法）。
func (a *AdminService) validateClassForType(ctx context.Context, classID int64, wantType string) error {
	if classID <= 0 {
		return nil
	}
	var row model.Class
	if err := a.db.WithContext(ctx).Where("id = ?", classID).First(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return kerrors.BadRequest("班级不存在", "班级不存在")
		}
		return kerrors.InternalServer("查询失败", "查询班级失败，请稍后重试")
	}
	if row.Status == model.ClassStatusArchived {
		return kerrors.BadRequest("班级已归档", "班级已归档，不能分配")
	}
	if row.Type != wantType {
		return kerrors.BadRequest("班级类型不匹配", "行政班/选班班外键类型不匹配")
	}
	return nil
}

// syncRosterClaim 把新学号匹配的历史名单条目挂到用户并标记 claimed（忽略错误，仅记日志）。
func (a *AdminService) syncRosterClaim(ctx context.Context, userID int64, studentID10 string) error {
	return a.db.WithContext(ctx).Model(&model.RosterEntry{}).
		Where("student_id = ? AND claim_status = ?", studentID10, model.RosterClaimPending).
		Updates(map[string]any{
			"user_id":      userID,
			"claim_status": model.RosterClaimClaimed,
		}).Error
}

// randomTempPassword 生成 12 字符一次性临时密码（base64url，无 +/ 便于口头转达）。
func randomTempPassword() (string, error) {
	buf := make([]byte, adminTempPasswordBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// recordAdminOperation 记录后台操作日志（绝不写密码明文）。
func (a *AdminService) recordAdminOperation(ctx context.Context, action string, targetID int64, detail map[string]any) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return
	}
	payload := "{}"
	if len(detail) > 0 {
		if encoded, marshalErr := jsonMarshal(detail); marshalErr == nil {
			payload = encoded
		}
	}
	if err := a.db.WithContext(ctx).Create(&model.OperationLog{
		Service:      model.OperationLogServiceUser,
		OperatorID:   sess.UserID,
		OperatorRole: sess.RoleID,
		Action:       action,
		TargetType:   "user",
		TargetID:     targetID,
		Detail:       payload,
	}).Error; err != nil {
		log.Errorf("admin user: 写操作日志失败 action=%s err=%v", action, err)
	}
}

// jsonMarshal 序列化审计 detail；失败返回错误由调用方降级为 "{}"。
func jsonMarshal(v any) (string, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
