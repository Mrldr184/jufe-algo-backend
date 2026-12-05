package service

// 组织信息只读辅助：登录态（me）、认领注册、后台用户管理共用，统一走 users + classes。

import (
	"context"
	"strings"

	"jufe-algo/app/user/internal/data/model"

	"gorm.io/gorm"
)

// systemConfigOrgCurrentTerm 当前学期配置键（R14：不建 terms 表，当前学期存 system_configs）。
const systemConfigOrgCurrentTerm = "org.current_term"

// 账号状态（users.status）：只有 active 允许登录；其余三种都禁止登录，但后台可区分。
const (
	UserStatusActive    = "active"
	UserStatusLeft      = "left"
	UserStatusGraduated = "graduated"
	UserStatusDisabled  = "disabled"
)

// IsUserStatusValid 判断账号状态取值是否合法。
func IsUserStatusValid(status string) bool {
	switch status {
	case UserStatusActive, UserStatusLeft, UserStatusGraduated, UserStatusDisabled:
		return true
	}
	return false
}

// IsUserStatusActive 是否允许登录（空串按历史数据视为 active，避免老库数据把所有人锁死）。
func IsUserStatusActive(status string) bool {
	s := strings.TrimSpace(status)
	return s == "" || s == UserStatusActive
}

// LoginStatusMessage 返回账号不可登录时的用户提示（中文、不泄露内部字段）。
func LoginStatusMessage(status string) string {
	switch strings.TrimSpace(status) {
	case UserStatusLeft:
		return "账号已离校，如需恢复请联系管理员"
	case UserStatusGraduated:
		return "账号已毕业停用，如需恢复请联系管理员"
	case UserStatusDisabled:
		return "账号已被禁用，请联系管理员"
	default:
		return "账号不可用，请联系管理员"
	}
}

// OrgSnapshot 是用户组织信息快照（me 接口与后台用户列表共用）。
type OrgSnapshot struct {
	StudentID7      string
	StudentID10     string
	ClassID         int64
	ClassName       string
	ClassCollege    string
	ClassMajor      string
	ElectiveClassID int64
	ElectiveName    string
	Status          string
	IsTest          bool
}

// loadOrgSnapshot 读取用户的学号/班级/状态信息；班级缺失时对应字段为空（不报错）。
func loadOrgSnapshot(ctx context.Context, db *gorm.DB, user *model.User) (OrgSnapshot, error) {
	snap := OrgSnapshot{
		StudentID7:      user.StudentID7OrEmpty(),
		StudentID10:     user.StudentID10OrEmpty(),
		ClassID:         user.ClassIDOrZero(),
		ElectiveClassID: user.ElectiveClassIDOrZero(),
		Status:          strings.TrimSpace(user.Status),
		IsTest:          user.IsTest,
	}
	if snap.Status == "" {
		snap.Status = UserStatusActive
	}
	ids := make([]int64, 0, 2)
	if snap.ClassID > 0 {
		ids = append(ids, snap.ClassID)
	}
	if snap.ElectiveClassID > 0 {
		ids = append(ids, snap.ElectiveClassID)
	}
	if len(ids) == 0 {
		return snap, nil
	}
	classes, err := loadClassesByIDs(ctx, db, ids)
	if err != nil {
		return snap, err
	}
	if c, ok := classes[snap.ClassID]; ok {
		snap.ClassName = c.Name
		snap.ClassCollege = c.College
		snap.ClassMajor = c.Major
	}
	if c, ok := classes[snap.ElectiveClassID]; ok {
		snap.ElectiveName = c.Name
	}
	return snap, nil
}

// loadClassesByIDs 批量读取班级，返回 id → 班级映射。
func loadClassesByIDs(ctx context.Context, db *gorm.DB, ids []int64) (map[int64]*model.Class, error) {
	result := make(map[int64]*model.Class, len(ids))
	if len(ids) == 0 || db == nil {
		return result, nil
	}
	var rows []model.Class
	if err := db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		result[int64(rows[i].ID)] = &rows[i]
	}
	return result, nil
}

// findClassID 按 (type, term, name) 精确查找班级 ID；找不到返回 0。
func findClassID(ctx context.Context, db *gorm.DB, classType, term, name string) (int64, error) {
	var row model.Class
	err := db.WithContext(ctx).
		Where("type = ? AND term = ? AND name = ?", classType, term, name).
		First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return int64(row.ID), nil
}

// currentOrgTerm 读取当前学期：优先 system_configs(org.current_term)，缺失时回退到最近已提交名单批次
// 的学期；都没有时返回空串（调用方按"该 kind 无当前批次"处理）。
func currentOrgTerm(ctx context.Context, db *gorm.DB) (string, error) {
	var cfg model.SystemConfig
	err := db.WithContext(ctx).Where("key = ?", systemConfigOrgCurrentTerm).First(&cfg).Error
	if err == nil {
		if term := strings.TrimSpace(cfg.Value); term != "" {
			return term, nil
		}
	} else if err != gorm.ErrRecordNotFound {
		return "", err
	}
	var batch model.RosterBatch
	err = db.WithContext(ctx).
		Where("status = ?", model.RosterBatchStatusCommitted).
		Order("committed_at DESC NULLS LAST, id DESC").
		First(&batch).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(batch.Term), nil
}
