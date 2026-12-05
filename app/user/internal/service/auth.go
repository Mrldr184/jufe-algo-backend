package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	pb "jufe-algo/api/user/v1/auth"
	"jufe-algo/app/common/permission"
	authutil "jufe-algo/app/common/utils/auth"
	"jufe-algo/app/common/utils/session"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/model"

	"github.com/alexedwards/scs/v2"
	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

const (
	// teacherInviteCodeKey 教师邀请码在 system_configs 中的键（旧学生邀请码 register_invite_code 已作废）。
	teacherInviteCodeKey = "register.invite_code.teacher"
	// teacherInviteCodeEnv 教师邀请码环境变量：仅在 system_configs 无记录时用于初始化落库（只做播种，不做校验回退）。
	teacherInviteCodeEnv = "TEACHER_INVITE_CODE"
	// minRegisterPasswordLength 注册密码最短长度（后端兜底校验，前端按此提示）。
	minRegisterPasswordLength = 8
)

type AuthService struct {
	db *gorm.DB
	sm *scs.SessionManager
	// claimLimiter 认领注册 per-IP 限流（5 次/分钟，内存令牌桶；本轮不改 Nginx）。
	claimLimiter *claimRateLimiter
}

// NewAuthService 构造认证服务。
// 1B 起登录态改为 scs + Redis 的服务端会话（HttpOnly Cookie），不再签发 JWT。
func NewAuthService(d *data.Data, sm *scs.SessionManager) *AuthService {
	s := &AuthService{
		db:           d.DB,
		sm:           sm,
		claimLimiter: newClaimRateLimiter(claimRegisterPerMinute, claimRegisterWindow),
	}
	s.initTeacherInviteCode()
	return s
}

type UserOperationLogItem struct {
	ID           uint            `json:"id"`
	Service      string          `json:"service"`
	OperatorID   int64           `json:"operatorId"`
	OperatorRole int             `json:"operatorRole"`
	Action       string          `json:"action"`
	TargetType   string          `json:"targetType"`
	TargetID     int64           `json:"targetId"`
	Detail       json.RawMessage `json:"detail"`
	CreatedAt    int64           `json:"createdAt"`
}

type UserOperationLogRequest struct {
	Page     int64  `json:"page" form:"page"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
	Action   string `json:"action" form:"action"`
}

type UserOperationLogReply struct {
	Code    int64                  `json:"code"`
	Message string                 `json:"message"`
	Data    []UserOperationLogItem `json:"data"`
	Total   int64                  `json:"total"`
}

type RegisterInviteCodeRequest struct {
	InviteCode string `json:"inviteCode"`
}

type RegisterInviteCodeReply struct {
	Success    bool   `json:"success"`
	Message    string `json:"message"`
	InviteCode string `json:"inviteCode"`
}

// MeData 是 GET /v1/user/auth/me 的登录用户信息（前端登录态闭环依赖该结构）。
// 二期新增学号双格式、行政班/选班班名称与学院专业、账号状态（spec §6.5）。
type MeData struct {
	UserID            int64  `json:"userId"`
	Username          string `json:"username"`
	Name              string `json:"name"`
	Email             string `json:"email"`
	Avatar            string `json:"avatar"`
	RoleID            int    `json:"roleId"`
	EmailEnabled      bool   `json:"emailEnabled"`
	StudentID7        string `json:"studentId7"`
	StudentID10       string `json:"studentId10"`
	ClassID           int64  `json:"classId"`
	ClassName         string `json:"className"`
	ClassCollege      string `json:"classCollege"`
	ClassMajor        string `json:"classMajor"`
	ElectiveClassID   int64  `json:"electiveClassId"`
	ElectiveClassName string `json:"electiveClassName"`
	Status            string `json:"status"`
	IsTest            bool   `json:"isTest"`
}

// MeReply GET /v1/user/auth/me 的响应。
type MeReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	Data    MeData `json:"data"`
}

// LogoutReply POST /v1/user/auth/logout 的响应（幂等，匿名可调用）。
type LogoutReply struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// Login 登录：校验密码后换新会话 ID（防会话固定）并写入服务端会话，不再下发 JWT。
// 账号状态非 active（离校/毕业/禁用）一律拒绝登录（spec §4.4）。
func (s *AuthService) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginRes, error) {
	res := &pb.LoginRes{}
	if s.sm == nil {
		log.Error("登录失败：会话管理器未初始化")
		res.Message = "登录失败，请稍后重试"
		return res, nil
	}
	u := &model.User{}
	r := s.db.Where("username = ?", req.GetUsername()).First(&u)
	if errors.Is(r.Error, gorm.ErrRecordNotFound) {
		res.Success = false
		res.Message = "用户名或密码错误"
		return res, nil
	}
	if r.Error != nil {
		log.Errorf("登录查询用户失败: %v", r.Error)
		res.Success = false
		res.Message = "登录失败，请稍后重试"
		return res, nil
	}
	validPassword, needsRehash := verifyPassword(u.Password, req.GetPassword())
	if !validPassword {
		res.Success = false
		res.Message = "用户名或密码错误"
		return res, nil
	}
	if !IsUserStatusActive(u.Status) {
		res.Success = false
		res.Message = LoginStatusMessage(u.Status)
		return res, nil
	}
	if needsRehash {
		if passwordHash, err := hashPassword(req.GetPassword()); err == nil {
			_ = s.db.Model(&model.User{}).Where("id = ?", u.ID).Update("password", passwordHash).Error
		}
	}
	// 防会话固定：登录成功必须换新会话令牌，再写入登录态。
	if err := s.sm.RenewToken(ctx); err != nil {
		log.Errorf("登录 RenewToken 失败: %v", err)
		res.Success = false
		res.Message = "登录失败，请稍后重试"
		return res, nil
	}
	s.sm.Put(ctx, session.KeyUserID, int64(u.ID))
	s.sm.Put(ctx, session.KeyUsername, u.Username)
	s.sm.Put(ctx, session.KeyName, u.Name)
	s.sm.Put(ctx, session.KeyRoleID, u.RoleID)
	s.sm.Put(ctx, session.KeyTokenVersion, u.TokenVersion)
	res.Success = true
	res.Message = "登录成功"
	// 1B 路线 A：登录态在 HttpOnly Cookie 中，JwtToken 恒为空串（字段仅为兼容旧前端签名保留）。
	res.JwtToken = ""
	return res, nil
}

// Logout 退出登录：销毁服务端会话并清除 Cookie（幂等，未登录调用也返回成功）。
func (s *AuthService) Logout(ctx context.Context) (*LogoutReply, error) {
	if s.sm != nil {
		if err := s.sm.Destroy(ctx); err != nil {
			log.Errorf("退出登录销毁会话失败: %v", err)
		}
	}
	return &LogoutReply{Success: true, Message: "已退出登录"}, nil
}

// Me 返回当前登录用户的最新资料；用户不存在（软删除）或状态不可用时销毁会话并返回 401。
func (s *AuthService) Me(ctx context.Context) (*MeReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	u := &model.User{}
	if err := s.db.First(u, sess.UserID).Error; err != nil {
		if s.sm != nil {
			if destroyErr := s.sm.Destroy(ctx); destroyErr != nil {
				log.Errorf("用户 %d 不存在时销毁会话失败: %v", sess.UserID, destroyErr)
			}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, kerrors.Unauthorized("未登录", "账号不存在或已被注销，请重新登录")
		}
		log.Errorf("查询当前登录用户失败 userID=%d err=%v", sess.UserID, err)
		return nil, kerrors.InternalServer("服务异常", "获取用户信息失败，请稍后重试")
	}
	if !IsUserStatusActive(u.Status) {
		if s.sm != nil {
			if destroyErr := s.sm.Destroy(ctx); destroyErr != nil {
				log.Errorf("账号状态不可用时销毁会话失败: %v", destroyErr)
			}
		}
		return nil, kerrors.Unauthorized("登录已失效", "账号状态已变更，请重新登录")
	}
	org, err := loadOrgSnapshot(ctx, s.db, u)
	if err != nil {
		log.Errorf("查询当前用户组织信息失败 userID=%d err=%v", sess.UserID, err)
		return nil, kerrors.InternalServer("服务异常", "获取用户信息失败，请稍后重试")
	}
	return &MeReply{
		Code:    0,
		Message: "获取当前用户成功",
		Data: MeData{
			UserID:            int64(u.ID),
			Username:          u.Username,
			Name:              u.Name,
			Email:             u.Email,
			Avatar:            u.Avatar,
			RoleID:            u.RoleID,
			EmailEnabled:      u.EmailEnabled,
			StudentID7:        org.StudentID7,
			StudentID10:       org.StudentID10,
			ClassID:           org.ClassID,
			ClassName:         org.ClassName,
			ClassCollege:      org.ClassCollege,
			ClassMajor:        org.ClassMajor,
			ElectiveClassID:   org.ElectiveClassID,
			ElectiveClassName: org.ElectiveName,
			Status:            org.Status,
			IsTest:            org.IsTest,
		},
	}, nil
}

// Register 注册：二期起只用于教师邀请码注册（role3，无学号/班级）；学生走 ClaimRegister 认领。
// 旧学生邀请码（register_invite_code）已作废，旧学生码必然失败。
func (s *AuthService) Register(ctx context.Context, req *pb.RegisterReq) (res *pb.RegisterRes, err error) {
	res = &pb.RegisterRes{
		Success: true,
		Message: "注册成功",
	}
	password := req.GetPassword()
	if len(password) < minRegisterPasswordLength {
		res.Success = false
		res.Message = "密码长度不能少于 8 位"
		return
	}
	// v1 列宽口径：username/name 各 64、email 255；超长在入口给 400，不撞 DB。
	username, usernameErr := validateUsername(req.GetUsername())
	if usernameErr != nil {
		res.Success = false
		res.Message = userFacingMessage(usernameErr)
		return
	}
	name, nameErr := validateUserName(req.GetName())
	if nameErr != nil {
		res.Success = false
		res.Message = userFacingMessage(nameErr)
		return
	}
	email, emailErr := validateUserEmail(req.GetEmail())
	if emailErr != nil {
		res.Success = false
		res.Message = userFacingMessage(emailErr)
		return
	}
	if ok, message := validateRegisterInviteCode(req.GetInviteCode(), s.getTeacherInviteCode()); !ok {
		res.Success = false
		res.Message = message
		return
	}
	var existCount int64
	if countErr := s.db.Model(&model.User{}).Where("LOWER(username) = LOWER(?)", username).Count(&existCount).Error; countErr != nil {
		log.Errorf("注册校验用户名失败: %v", countErr)
		res.Success = false
		res.Message = "注册失败，请稍后重试"
		return
	}
	if existCount > 0 {
		res.Success = false
		res.Message = "用户名已经存在"
		return
	}
	passwordHash, hashErr := hashPassword(password)
	if hashErr != nil {
		log.Errorf("注册密码加密失败: %v", hashErr)
		res.Success = false
		res.Message = "密码加密失败"
		return
	}
	newUser := &model.User{
		Username: username,
		Password: passwordHash,
		Avatar:   "",
		Name:     name,
		Email:    email,
		RoleID:   permission.RoleTeacher,
		Status:   UserStatusActive,
	}
	if r := s.db.Create(newUser); r.Error != nil {
		log.Errorf("注册创建用户失败: %v", r.Error)
		res.Success = false
		res.Message = "注册失败，请稍后重试"
	}
	return
}

// GetRegisterInviteCode 管理员查看教师邀请码（路径沿用旧前端，语义已改为教师码）。
func (s *AuthService) GetRegisterInviteCode(ctx context.Context) (*RegisterInviteCodeReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsAdmin() {
		return nil, kerrors.Forbidden("权限不足", "只有管理员可以查看教师邀请码")
	}
	return &RegisterInviteCodeReply{
		Success:    true,
		Message:    "获取教师邀请码成功",
		InviteCode: s.getTeacherInviteCode(),
	}, nil
}

// UpdateRegisterInviteCode 管理员修改教师邀请码。
func (s *AuthService) UpdateRegisterInviteCode(ctx context.Context, req *RegisterInviteCodeRequest) (*RegisterInviteCodeReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsAdmin() {
		return nil, kerrors.Forbidden("权限不足", "只有管理员可以修改教师邀请码")
	}
	inviteCode := strings.TrimSpace(req.InviteCode)
	if inviteCode == "" {
		return nil, kerrors.BadRequest("参数错误", "邀请码不能为空")
	}
	if err := s.saveTeacherInviteCode(inviteCode); err != nil {
		log.Errorf("保存教师邀请码失败: %v", err)
		return nil, kerrors.InternalServer("保存失败", "保存邀请码失败，请稍后重试")
	}
	return &RegisterInviteCodeReply{
		Success:    true,
		Message:    "教师邀请码已更新",
		InviteCode: inviteCode,
	}, nil
}

func userOperationDetailJSON(detail string) json.RawMessage {
	if strings.TrimSpace(detail) == "" {
		return json.RawMessage("{}")
	}
	if json.Valid([]byte(detail)) {
		return json.RawMessage(detail)
	}
	encoded, _ := json.Marshal(map[string]string{"raw": detail})
	return encoded
}

func (s *AuthService) OperationLogs(ctx context.Context, req *UserOperationLogRequest) (*UserOperationLogReply, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsAdmin() {
		return nil, kerrors.Forbidden("权限不足", "只有管理员可以查看操作日志")
	}
	page := req.Page
	pageSize := req.PageSize
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 30
	}
	// 单库合并后 operation_logs 由 user / core_data 共用，本接口只返回 user 模块的日志。
	query := s.db.Model(&model.OperationLog{}).Where("service = ?", model.OperationLogServiceUser)
	action := strings.TrimSpace(req.Action)
	if action != "" {
		query = query.Where("action = ?", action)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		log.Errorf("查询操作日志总数失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询操作日志失败，请稍后重试")
	}
	var rows []model.OperationLog
	if err := query.Order("created_at DESC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&rows).Error; err != nil {
		log.Errorf("查询操作日志失败: %v", err)
		return nil, kerrors.InternalServer("查询失败", "查询操作日志失败，请稍后重试")
	}
	items := make([]UserOperationLogItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, UserOperationLogItem{
			ID:           row.ID,
			Service:      model.OperationLogServiceUser,
			OperatorID:   row.OperatorID,
			OperatorRole: row.OperatorRole,
			Action:       row.Action,
			TargetType:   row.TargetType,
			TargetID:     row.TargetID,
			Detail:       userOperationDetailJSON(row.Detail),
			CreatedAt:    row.CreatedAt.Unix(),
		})
	}
	return &UserOperationLogReply{
		Code:    0,
		Message: "获取操作日志成功",
		Data:    items,
		Total:   total,
	}, nil
}

// initTeacherInviteCode 启动时用 TEACHER_INVITE_CODE 初始化落库（只播种）；
// system_configs 已有记录时保留管理员在后台设置的值，不覆盖。
func (s *AuthService) initTeacherInviteCode() {
	if s.db == nil {
		return
	}
	envCode := strings.TrimSpace(os.Getenv(teacherInviteCodeEnv))
	if envCode == "" {
		return
	}
	config := &model.SystemConfig{}
	result := s.db.Where("key = ?", teacherInviteCodeKey).First(config)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		if err := s.db.Create(&model.SystemConfig{Key: teacherInviteCodeKey, Value: envCode}).Error; err != nil {
			log.Errorf("初始化教师邀请码失败: %v", err)
		}
		return
	}
	if result.Error != nil {
		log.Errorf("读取教师邀请码配置失败: %v", result.Error)
	}
}

// getTeacherInviteCode 读取当前有效教师邀请码（只认 system_configs，不再回退环境变量，
// 避免旧环境变量残留导致旧学生码继续可用）；未配置返回空串，注册会被拒绝。
func (s *AuthService) getTeacherInviteCode() string {
	if s.db == nil {
		return ""
	}
	config := &model.SystemConfig{}
	result := s.db.Where("key = ?", teacherInviteCodeKey).First(config)
	if result.Error != nil {
		if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			log.Errorf("读取教师邀请码配置失败: %v", result.Error)
		}
		return ""
	}
	return strings.TrimSpace(config.Value)
}

func (s *AuthService) saveTeacherInviteCode(inviteCode string) error {
	// v1 起 system_configs 以 key 为主键（无 id），按 key 更新；不存在则插入。
	var cfg model.SystemConfig
	result := s.db.Where("key = ?", teacherInviteCodeKey).First(&cfg)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return s.db.Create(&model.SystemConfig{
			Key:   teacherInviteCodeKey,
			Value: inviteCode,
		}).Error
	}
	if result.Error != nil {
		return result.Error
	}
	return s.db.Model(&model.SystemConfig{}).
		Where("key = ?", teacherInviteCodeKey).
		Update("value", inviteCode).Error
}
