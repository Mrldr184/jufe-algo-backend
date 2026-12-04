package service

// 学生认领注册（spec §6.1 / 决策 R21、R23）：名单内学号 + 姓名精确匹配 → 创建 role0 账号 →
// 批次条目标记 claimed。只走手写路由（/v1/user/auth/claim-register），同时登记进登录白名单。
// 限流：per-IP 5 次/分钟（内存滑动窗口），失败写 operation_logs；本轮不改 Nginx。

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

const (
	// claimRegisterPerMinute 认领注册 per-IP 每分钟上限（bcrypt cost=12 必须限制尝试次数）。
	claimRegisterPerMinute = 5
	claimRegisterWindow    = time.Minute
)

// ClaimRegisterRequest POST /v1/user/auth/claim-register 请求体。
type ClaimRegisterRequest struct {
	StudentNo       string `json:"studentNo"`
	Name            string `json:"name"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	PasswordConfirm string `json:"passwordConfirm"`
}

// ClaimRegisterReply 统一结构 {code,message,data?} 的兼容形态：code=0 成功。
type ClaimRegisterReply struct {
	Code             int64  `json:"code"`
	Message          string `json:"message"`
	Success          bool   `json:"success"`
	UserID           int64  `json:"userId"`
	ClassAssigned    bool   `json:"classAssigned"`
	ElectiveAssigned bool   `json:"electiveAssigned"`
}

// claimRateLimiter 进程内 per-key 滑动窗口限流器（单进程单体足够；多实例部署时由 Nginx/网关再兜底）。
type claimRateLimiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	limit  int
	window time.Duration
	now    func() time.Time
}

func newClaimRateLimiter(limit int, window time.Duration) *claimRateLimiter {
	return &claimRateLimiter{
		hits:   make(map[string][]time.Time),
		limit:  limit,
		window: window,
		now:    time.Now,
	}
}

// Allow 记录一次请求并返回是否放行；窗口外的历史记录顺带清理，避免 map 无限增长。
func (l *claimRateLimiter) Allow(key string) bool {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true
	}
	now := l.now()
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.hits[key][:0]
	for _, at := range l.hits[key] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	// 顺手清理过期 key，防止大量随机 IP 打爆内存（上限 10 万键）。
	if len(l.hits) > 100000 {
		for k, times := range l.hits {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	return true
}

// ClaimRegister 学生认领注册：格式 → 换算补全 → 名单匹配 → 姓名精确 → 唯一性 → 建号 → 条目标记 claimed。
// clientIP 仅用于限流与失败审计，不参与鉴权。
func (s *AuthService) ClaimRegister(ctx context.Context, req *ClaimRegisterRequest, clientIP string) (*ClaimRegisterReply, error) {
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求不能为空")
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	if s.claimLimiter != nil && !s.claimLimiter.Allow(clientIP) {
		s.recordClaimFailure(ctx, "rate_limited")
		return nil, kerrors.New(429, "请求过于频繁", "认领尝试过于频繁，请 1 分钟后再试")
	}
	// 1. 学号格式与换算补全（7/10 位都接受，入库双写）。
	studentNo, err := NormalizeStudentNo(req.StudentNo)
	if err != nil {
		s.recordClaimFailure(ctx, "invalid_student_no")
		return nil, kerrors.BadRequest("学号格式错误", err.Error())
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		s.recordClaimFailure(ctx, "empty_name")
		return nil, kerrors.BadRequest("参数错误", "请输入姓名")
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		s.recordClaimFailure(ctx, "empty_username")
		return nil, kerrors.BadRequest("参数错误", "请输入用户名")
	}
	if len(req.Password) < minRegisterPasswordLength {
		s.recordClaimFailure(ctx, "password_too_short")
		return nil, kerrors.BadRequest("密码太短", "密码长度不能少于 8 位")
	}
	if req.Password != req.PasswordConfirm {
		s.recordClaimFailure(ctx, "password_mismatch")
		return nil, kerrors.BadRequest("密码不一致", "两次输入的密码不一致")
	}

	// 2. 唯一性预检：学号已被注册 / 用户名被占用都直接 409（不进入建号事务）。
	if user, lookupErr := findUserByStudentNo(ctx, s.db, studentNo); lookupErr != nil {
		log.Errorf("claim register: 校验学号唯一性失败: %v", lookupErr)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	} else if user != nil {
		s.recordClaimFailure(ctx, "student_no_taken")
		return nil, kerrors.New(409, "学号已被注册", "该学号已被注册，如需重置密码请联系管理员")
	}
	var usernameCount int64
	if countErr := s.db.WithContext(ctx).Model(&model.User{}).Where("LOWER(username) = LOWER(?)", username).Count(&usernameCount).Error; countErr != nil {
		log.Errorf("claim register: 校验用户名唯一性失败: %v", countErr)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	} else if usernameCount > 0 {
		s.recordClaimFailure(ctx, "username_taken")
		return nil, kerrors.New(409, "用户名已被占用", "用户名已被占用，请更换用户名")
	}

	// 3. 名单匹配：按 admin / elective 两类分别取当前学期最近已提交批次的 1 条。
	term, err := currentOrgTerm(ctx, s.db)
	if err != nil {
		log.Errorf("claim register: 读取当前学期失败: %v", err)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	adminEntry, claimed, err := matchRosterEntry(ctx, s.db, model.RosterKindAdmin, term, studentNo)
	if err != nil {
		log.Errorf("claim register: 匹配行政班名单失败: %v", err)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	electiveEntry, electiveClaimed, err := matchRosterEntry(ctx, s.db, model.RosterKindElective, term, studentNo)
	if err != nil {
		log.Errorf("claim register: 匹配选班名单失败: %v", err)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	if claimed || electiveClaimed {
		s.recordClaimFailure(ctx, "already_claimed")
		return nil, kerrors.New(409, "该学号已被认领", "该学号已被认领，如需重置密码请联系管理员")
	}
	if adminEntry == nil && electiveEntry == nil {
		s.recordClaimFailure(ctx, "not_in_roster")
		return nil, kerrors.BadRequest("名单中未找到该学号", "名单中未找到该学号，请联系管理员")
	}
	// 姓名 trim 后精确匹配（admin/elective 两个条目都必须与填写姓名一致）。
	for _, entry := range []*model.RosterEntry{adminEntry, electiveEntry} {
		if entry == nil {
			continue
		}
		if strings.TrimSpace(entry.Name) != name {
			s.recordClaimFailure(ctx, "name_mismatch")
			return nil, kerrors.BadRequest("姓名与名单不符", "姓名与名单不符，请联系管理员")
		}
	}

	// 4. 解析班级外键（名单提交时应已建班；缺失时留空并在响应中提示待补录）。
	adminClassID, err := resolveEntryClassID(ctx, s.db, model.ClassTypeAdmin, term, adminEntry)
	if err != nil {
		log.Errorf("claim register: 查询行政班失败: %v", err)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	electiveClassID, err := resolveEntryClassID(ctx, s.db, model.ClassTypeElective, term, electiveEntry)
	if err != nil {
		log.Errorf("claim register: 查询选班班失败: %v", err)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}

	passwordHash, hashErr := hashPassword(req.Password)
	if hashErr != nil {
		log.Errorf("claim register: 密码加密失败: %v", hashErr)
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	now := time.Now()
	newUser := &model.User{
		Username:    username,
		Password:    passwordHash,
		Name:        name,
		RoleID:      permission.RoleUser,
		Status:      UserStatusActive,
		StudentID7:  stringPtr(studentNo.ID7),
		StudentID10: stringPtr(studentNo.ID10),
	}
	if adminClassID > 0 {
		newUser.ClassID = int64Ptr(adminClassID)
	}
	if electiveClassID > 0 {
		newUser.ElectiveClassID = int64Ptr(electiveClassID)
	}

	// 5. 同一事务：建号 + 标记条目标记 claimed + 写审计日志。
	createErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(newUser).Error; err != nil {
			return err
		}
		ids := make([]uint, 0, 2)
		if adminEntry != nil {
			ids = append(ids, adminEntry.ID)
		}
		if electiveEntry != nil {
			ids = append(ids, electiveEntry.ID)
		}
		if len(ids) > 0 {
			if err := tx.Model(&model.RosterEntry{}).Where("id IN ?", ids).Updates(map[string]any{
				"claim_status": model.RosterClaimClaimed,
				"user_id":      int64(newUser.ID),
				"claimed_at":   now,
			}).Error; err != nil {
				return err
			}
		}
		// 同一学号在其它历史批次的 pending 条目也一并标记，避免重复认领。
		if err := tx.Model(&model.RosterEntry{}).
			Where("claim_status = ? AND student_id_10 = ?", model.RosterClaimPending, studentNo.ID10).
			Updates(map[string]any{"claim_status": model.RosterClaimClaimed, "user_id": int64(newUser.ID), "claimed_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(&model.OperationLog{
			Service:      model.OperationLogServiceUser,
			OperatorID:   int64(newUser.ID),
			OperatorRole: permission.RoleUser,
			Action:       "auth.claim_register",
			TargetType:   "user",
			TargetID:     int64(newUser.ID),
			Detail:       claimAuditDetail(map[string]any{"studentId7": studentNo.ID7, "adminClass": adminClassID > 0, "electiveClass": electiveClassID > 0}),
		}).Error
	})
	if createErr != nil {
		log.Errorf("claim register: 创建用户失败: %v", createErr)
		if isDuplicateUserError(createErr) {
			s.recordClaimFailure(ctx, "duplicate")
			return nil, kerrors.New(409, "学号或用户名已被占用", "该学号或用户名已被占用，请检查后重试")
		}
		return nil, kerrors.InternalServer("服务异常", "认领失败，请稍后重试")
	}
	return &ClaimRegisterReply{
		Code:             0,
		Message:          "认领成功",
		Success:          true,
		UserID:           int64(newUser.ID),
		ClassAssigned:    adminClassID > 0,
		ElectiveAssigned: electiveClassID > 0,
	}, nil
}

// matchRosterEntry 在指定 kind 的当前学期最近已提交批次中查找该学号条目。
// 返回 (entry, claimed, error)：claimed=true 表示该学号在名单中已被认领（用于 409 提示）。
func matchRosterEntry(ctx context.Context, db *gorm.DB, kind, term string, studentNo StudentNo) (*model.RosterEntry, bool, error) {
	if strings.TrimSpace(term) == "" {
		return nil, false, nil
	}
	var batch model.RosterBatch
	err := db.WithContext(ctx).
		Where("kind = ? AND term = ? AND status = ?", kind, term, model.RosterBatchStatusCommitted).
		Order("committed_at DESC NULLS LAST, id DESC").
		First(&batch).Error
	if err == gorm.ErrRecordNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var entries []model.RosterEntry
	if err := db.WithContext(ctx).
		Where("batch_id = ? AND (student_id_10 = ? OR student_id_7 = ?)", batch.ID, studentNo.ID10, studentNo.ID7).
		Order("id DESC").Limit(1).Find(&entries).Error; err != nil {
		return nil, false, err
	}
	if len(entries) == 0 {
		return nil, false, nil
	}
	entry := &entries[0]
	if entry.ClaimStatus != model.RosterClaimPending {
		return nil, true, nil
	}
	return entry, false, nil
}

// resolveEntryClassID 按条目班级名解析 classes.id；条目缺失或班级未建时返回 0（不阻塞注册）。
func resolveEntryClassID(ctx context.Context, db *gorm.DB, classType, term string, entry *model.RosterEntry) (int64, error) {
	if entry == nil || strings.TrimSpace(entry.ClassName) == "" || strings.TrimSpace(term) == "" {
		return 0, nil
	}
	return findClassID(ctx, db, classType, term, strings.TrimSpace(entry.ClassName))
}

// findUserByStudentNo 按学号（任一格式）查找未删除用户；未找到返回 (nil, nil)。
func findUserByStudentNo(ctx context.Context, db *gorm.DB, studentNo StudentNo) (*model.User, error) {
	var users []model.User
	if err := db.WithContext(ctx).
		Where("student_id_7 = ? OR student_id_10 = ?", studentNo.ID7, studentNo.ID10).
		Limit(1).Find(&users).Error; err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, nil
	}
	return &users[0], nil
}

// recordClaimFailure 记录认领失败审计（不含密码/明文 token；IP 不落库）。
func (s *AuthService) recordClaimFailure(ctx context.Context, reason string) {
	if s == nil || s.db == nil {
		return
	}
	item := model.OperationLog{
		Service:    model.OperationLogServiceUser,
		Action:     "auth.claim_register_failed",
		TargetType: "roster",
		Detail:     claimAuditDetail(map[string]any{"reason": reason}),
	}
	if err := s.db.WithContext(ctx).Create(&item).Error; err != nil {
		log.Errorf("claim register: 写失败审计日志失败: %v", err)
	}
}

func claimAuditDetail(detail map[string]any) string {
	if len(detail) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func stringPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func int64Ptr(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

// isDuplicateUserError 判断是否是唯一索引冲突（学号/用户名并发认领的兜底）。
func isDuplicateUserError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") || strings.Contains(msg, "unique constraint")
}
