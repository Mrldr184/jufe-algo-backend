package service

// 班级管理（spec §4.3 / §6.4 / §11.2 / R13、R14）。
//
// 接口：
//   - GET  /v1/user/classes                 登录态 staff（教师/助教/管理员）可读，给任务 targets 下拉与后台班级页用；
//     term/type 过滤，term 缺省取 system_configs(org.current_term)（缺失时回退最近已提交名单批次学期），
//     只返回 status=active；members=当前引用该班的未删除用户数（含离校/毕业，用于「有学生禁删」保护）。
//   - POST /v1/user/admin/classes/create    管理员新建班级（同名已归档班级会被恢复为 active，避免唯一约束死锁）。
//   - POST /v1/user/admin/classes/update    管理员改名/更新学院/专业/年级/班主任；class_id 不变，用户自动跟随。
//   - POST /v1/user/admin/classes/delete    管理员软删（status=archived）；有成员引用时 409，需先转班或合并。
//   - POST /v1/user/admin/classes/merge     管理员合并：把 users 对应班级外键迁到目标班后归档源班（仅同类型）。
//   - POST /v1/user/admin/org/term          管理员设置当前学期（写 system_configs org.current_term）。
//
// 红线（spec §4.3）：班级只能软删（archived），有学生引用时禁止删除；学期/类型不随改名变化。
// 权限一律用 auth.Session 能力方法判断（IsStaff / CanManageUsers），禁止数字比较。

import (
	"context"
	stderrors "errors"
	"regexp"
	"strings"

	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

const (
	classTermMaxLen  = 16
	classNameMaxLen  = 128
	classCollegeLen  = 128
	classMajorLen    = 128
	classGradeMaxLen = 16
)

// classTermPattern 学期格式：2026-1 / 2026-2（R14 不建 terms 表，允许 1~2 位序号，避免过度限制）。
var classTermPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{1,2}$`)

// ClassService 班级管理服务（HTTP 手写 handler 直接调用）。
type ClassService struct {
	db         *gorm.DB
	profileDal *dal.ProfileDal
}

// NewClassService 构造班级管理服务。
func NewClassService(d *data.Data, profileDal *dal.ProfileDal) *ClassService {
	return &ClassService{db: d.DB, profileDal: profileDal}
}

// ---------------------------------------------------------------- DTO

// ClassListRequest GET /v1/user/classes 查询参数。
type ClassListRequest struct {
	Term string `json:"term" form:"term"`
	Type string `json:"type" form:"type"`
}

// ClassListItem 班级列表行（供任务 targets 下拉与后台班级页）。
type ClassListItem struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Term    string `json:"term"`
	College string `json:"college"`
	Major   string `json:"major"`
	Grade   string `json:"grade"`
	Members int64  `json:"members"`
}

// ClassListReply GET /v1/user/classes 响应；term 为实际生效的学期（缺省当前学期）。
type ClassListReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Term    string          `json:"term"`
	List    []ClassListItem `json:"list"`
}

// AdminClassCreateRequest POST /v1/user/admin/classes/create 请求体。
type AdminClassCreateRequest struct {
	Type          string `json:"type"`
	Term          string `json:"term"`
	Name          string `json:"name"`
	College       string `json:"college"`
	Major         string `json:"major"`
	Grade         string `json:"grade"`
	HeadTeacherID int64  `json:"headTeacherId"`
}

// AdminClassUpdateRequest POST /v1/user/admin/classes/update 请求体。
// 指针字段区分「未传」（不改）与「传空」（清空学院/专业/年级/班主任）。
type AdminClassUpdateRequest struct {
	ClassID       int64   `json:"classId"`
	Name          *string `json:"name"`
	College       *string `json:"college"`
	Major         *string `json:"major"`
	Grade         *string `json:"grade"`
	HeadTeacherID *int64  `json:"headTeacherId"`
}

// AdminClassDeleteRequest POST /v1/user/admin/classes/delete 请求体。
type AdminClassDeleteRequest struct {
	ClassID int64 `json:"classId"`
}

// AdminClassMergeRequest POST /v1/user/admin/classes/merge 请求体。
type AdminClassMergeRequest struct {
	SourceClassID int64 `json:"sourceClassId"`
	TargetClassID int64 `json:"targetClassId"`
}

// AdminClassActionReply 班级管理写操作响应（create 返回 classId；merge 返回迁移人数）。
type AdminClassActionReply struct {
	Code       int64  `json:"code"`
	Message    string `json:"message"`
	ClassID    int64  `json:"classId,omitempty"`
	MovedUsers int64  `json:"movedUsers,omitempty"`
}

// AdminOrgTermRequest POST /v1/user/admin/org/term 请求体。
type AdminOrgTermRequest struct {
	Term string `json:"term"`
}

// AdminOrgTermReply POST /v1/user/admin/org/term 响应。
type AdminOrgTermReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	Term    string `json:"term"`
	OldTerm string `json:"oldTerm"`
}

// ---------------------------------------------------------------- 读：班级列表（staff）

// List GET /v1/user/classes：staff 可读的 active 班级列表（term/type 过滤，缺省当前学期）。
func (s *ClassService) List(ctx context.Context, req *ClassListRequest) (*ClassListReply, error) {
	if _, err := requireClassReadSession(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		req = &ClassListRequest{}
	}
	classType, err := normalizeClassType(req.Type)
	if err != nil {
		return nil, err
	}
	term := strings.TrimSpace(req.Term)
	if term != "" {
		if term, err = validateClassTerm(term); err != nil {
			return nil, err
		}
	} else {
		term, err = currentOrgTerm(ctx, s.db)
		if err != nil {
			return nil, internalError("获取班级列表失败", "ClassService.List.currentOrgTerm", err)
		}
	}

	query := s.db.WithContext(ctx).Model(&model.Class{}).Where("status = ?", model.ClassStatusActive)
	if term != "" {
		query = query.Where("term = ?", term)
	}
	if classType != "" {
		query = query.Where("type = ?", classType)
	}
	var classes []model.Class
	if err := query.Order("type ASC, term ASC, name ASC").Find(&classes).Error; err != nil {
		return nil, internalError("获取班级列表失败", "ClassService.List.classes", err)
	}
	memberCounts, err := loadClassMemberCounts(ctx, s.db, classes)
	if err != nil {
		return nil, internalError("获取班级列表失败", "ClassService.List.memberCounts", err)
	}
	list := make([]ClassListItem, 0, len(classes))
	for i := range classes {
		class := &classes[i]
		list = append(list, ClassListItem{
			ID:      int64(class.ID),
			Type:    class.Type,
			Name:    class.Name,
			Term:    class.Term,
			College: class.College,
			Major:   class.Major,
			Grade:   class.Grade,
			Members: memberCounts[int64(class.ID)],
		})
	}
	return &ClassListReply{Code: 0, Message: "获取班级列表成功", Term: term, List: list}, nil
}

// ---------------------------------------------------------------- 写：班级 CRUD / 合并（管理员）

// Create POST /v1/user/admin/classes/create：管理员新建班级；同名已归档班级会被恢复为 active。
func (s *ClassService) Create(ctx context.Context, req *AdminClassCreateRequest) (*AdminClassActionReply, error) {
	if _, err := requireClassAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求参数不能为空")
	}
	classType, err := normalizeClassType(req.Type)
	if err != nil {
		return nil, err
	}
	if classType == "" {
		return nil, kerrors.BadRequest("参数错误", "type 不能为空（admin 或 elective）")
	}
	term, err := validateClassTerm(req.Term)
	if err != nil {
		return nil, err
	}
	name, err := validateClassName(req.Name)
	if err != nil {
		return nil, err
	}
	college, err := trimClassField(req.College, classCollegeLen, "college")
	if err != nil {
		return nil, err
	}
	major, err := trimClassField(req.Major, classMajorLen, "major")
	if err != nil {
		return nil, err
	}
	grade, err := trimClassField(req.Grade, classGradeMaxLen, "grade")
	if err != nil {
		return nil, err
	}
	if req.HeadTeacherID < 0 {
		return nil, kerrors.BadRequest("参数错误", "headTeacherId 不能为负数")
	}

	var existing model.Class
	err = s.db.WithContext(ctx).Where("type = ? AND term = ? AND name = ?", classType, term, name).First(&existing).Error
	switch {
	case err == nil:
		if existing.Status == model.ClassStatusActive {
			return nil, kerrors.New(409, "班级已存在", "同学期同类型下已存在同名班级")
		}
		// 已归档同名班级：恢复为 active 并更新字段（避免唯一约束冲突导致无法重建）。
		updates := map[string]any{
			"status":          model.ClassStatusActive,
			"college":         college,
			"major":           major,
			"grade":           grade,
			"head_teacher_id": req.HeadTeacherID,
		}
		if err := s.db.WithContext(ctx).Model(&model.Class{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			return nil, classWriteError("恢复班级失败", "ClassService.Create.restore", err)
		}
		classID := int64(existing.ID)
		s.recordClassOperation(ctx, "admin.class.restore", classID, map[string]any{"type": classType, "term": term, "name": name})
		return &AdminClassActionReply{Code: 0, Message: "已恢复归档班级", ClassID: classID}, nil
	case !stderrors.Is(err, gorm.ErrRecordNotFound):
		return nil, internalError("创建班级失败", "ClassService.Create.existing", err)
	}

	class := &model.Class{
		Type:          classType,
		Term:          term,
		Name:          name,
		College:       college,
		Major:         major,
		Grade:         grade,
		HeadTeacherID: req.HeadTeacherID,
		Status:        model.ClassStatusActive,
	}
	if err := s.db.WithContext(ctx).Create(class).Error; err != nil {
		return nil, classWriteError("创建班级失败", "ClassService.Create", err)
	}
	classID := int64(class.ID)
	s.recordClassOperation(ctx, "admin.class.create", classID, map[string]any{
		"type": classType, "term": term, "name": name, "headTeacherId": req.HeadTeacherID,
	})
	return &AdminClassActionReply{Code: 0, Message: "创建班级成功", ClassID: classID}, nil
}

// Update POST /v1/user/admin/classes/update：改名/更新字段；class_id 不变，用户自动跟随。
// 类型与学期不允许修改（避免把学生外键指向语义不同的班级；需要时新建后用 merge 迁移）。
func (s *ClassService) Update(ctx context.Context, req *AdminClassUpdateRequest) (*AdminClassActionReply, error) {
	if _, err := requireClassAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.ClassID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "classId 不能为空")
	}
	class, err := s.getClass(ctx, req.ClassID)
	if err != nil {
		return nil, err
	}
	if class == nil {
		return nil, kerrors.NotFound("班级不存在", "班级不存在")
	}
	updates := make(map[string]any)
	if req.Name != nil {
		name, validateErr := validateClassName(*req.Name)
		if validateErr != nil {
			return nil, validateErr
		}
		if name != class.Name {
			var conflict int64
			if convErr := s.db.WithContext(ctx).Model(&model.Class{}).
				Where("id <> ? AND type = ? AND term = ? AND name = ?", class.ID, class.Type, class.Term, name).
				Count(&conflict).Error; convErr != nil {
				return nil, internalError("更新班级失败", "ClassService.Update.conflict", convErr)
			}
			if conflict > 0 {
				return nil, kerrors.New(409, "班级名已存在", "同学期同类型下已存在同名班级")
			}
		}
		updates["name"] = name
	}
	if req.College != nil {
		value, validateErr := trimClassField(*req.College, classCollegeLen, "college")
		if validateErr != nil {
			return nil, validateErr
		}
		updates["college"] = value
	}
	if req.Major != nil {
		value, validateErr := trimClassField(*req.Major, classMajorLen, "major")
		if validateErr != nil {
			return nil, validateErr
		}
		updates["major"] = value
	}
	if req.Grade != nil {
		value, validateErr := trimClassField(*req.Grade, classGradeMaxLen, "grade")
		if validateErr != nil {
			return nil, validateErr
		}
		updates["grade"] = value
	}
	if req.HeadTeacherID != nil {
		if *req.HeadTeacherID < 0 {
			return nil, kerrors.BadRequest("参数错误", "headTeacherId 不能为负数")
		}
		updates["head_teacher_id"] = *req.HeadTeacherID
	}
	if len(updates) == 0 {
		return &AdminClassActionReply{Code: 0, Message: "没有需要更新的字段", ClassID: req.ClassID}, nil
	}
	if err := s.db.WithContext(ctx).Model(&model.Class{}).Where("id = ?", req.ClassID).Updates(updates).Error; err != nil {
		return nil, classWriteError("更新班级失败", "ClassService.Update", err)
	}
	detail := map[string]any{"fields": len(updates)}
	if name, ok := updates["name"]; ok {
		detail["name"] = name
	}
	s.recordClassOperation(ctx, "admin.class.update", req.ClassID, detail)
	return &AdminClassActionReply{Code: 0, Message: "更新班级成功", ClassID: req.ClassID}, nil
}

// Delete POST /v1/user/admin/classes/delete：软删（status=archived）；有成员引用时 409。
func (s *ClassService) Delete(ctx context.Context, req *AdminClassDeleteRequest) (*AdminClassActionReply, error) {
	if _, err := requireClassAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.ClassID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "classId 不能为空")
	}
	class, err := s.getClass(ctx, req.ClassID)
	if err != nil {
		return nil, err
	}
	if class == nil {
		return nil, kerrors.NotFound("班级不存在", "班级不存在")
	}
	if class.Status == model.ClassStatusArchived {
		return nil, kerrors.New(409, "班级已归档", "该班级已归档，无需重复删除")
	}
	count, err := countClassReferencedUsers(ctx, s.db, int64(class.ID), class.Type)
	if err != nil {
		return nil, internalError("删除班级失败", "ClassService.Delete.count", err)
	}
	if count > 0 {
		return nil, kerrors.New(409, "班级仍有成员", "班级仍有成员引用，请先把学生转到其他班级或使用合并后再删除")
	}
	if err := s.db.WithContext(ctx).Model(&model.Class{}).Where("id = ?", req.ClassID).
		Update("status", model.ClassStatusArchived).Error; err != nil {
		return nil, classWriteError("删除班级失败", "ClassService.Delete", err)
	}
	s.recordClassOperation(ctx, "admin.class.delete", req.ClassID, map[string]any{"type": class.Type, "term": class.Term, "name": class.Name})
	return &AdminClassActionReply{Code: 0, Message: "班级已归档", ClassID: req.ClassID}, nil
}

// Merge POST /v1/user/admin/classes/merge：把源班成员外键迁到目标班后归档源班（仅同类型）。
func (s *ClassService) Merge(ctx context.Context, req *AdminClassMergeRequest) (*AdminClassActionReply, error) {
	if _, err := requireClassAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.SourceClassID <= 0 || req.TargetClassID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "sourceClassId / targetClassId 不能为空")
	}
	if req.SourceClassID == req.TargetClassID {
		return nil, kerrors.BadRequest("参数错误", "源班级与目标班级不能相同")
	}
	source, err := s.getClass(ctx, req.SourceClassID)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, kerrors.NotFound("源班级不存在", "源班级不存在")
	}
	target, err := s.getClass(ctx, req.TargetClassID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, kerrors.NotFound("目标班级不存在", "目标班级不存在")
	}
	if source.Status == model.ClassStatusArchived {
		return nil, kerrors.New(409, "源班级已归档", "源班级已归档，不能作为合并来源")
	}
	if target.Status == model.ClassStatusArchived {
		return nil, kerrors.BadRequest("目标班级已归档", "目标班级已归档，不能作为合并目标")
	}
	if source.Type != target.Type {
		return nil, kerrors.BadRequest("班级类型不一致", "只能合并同类型班级（行政班/选班班不能互并）")
	}
	column := classMemberColumn(source.Type)
	moved := int64(0)
	mergeErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&model.User{}).Where(column+" = ?", source.ID).Update(column, target.ID)
		if result.Error != nil {
			return result.Error
		}
		moved = result.RowsAffected
		return tx.Model(&model.Class{}).Where("id = ?", source.ID).
			Update("status", model.ClassStatusArchived).Error
	})
	if mergeErr != nil {
		return nil, classWriteError("合并班级失败", "ClassService.Merge", mergeErr)
	}
	s.recordClassOperation(ctx, "admin.class.merge", int64(source.ID), map[string]any{
		"sourceClassId": int64(source.ID), "targetClassId": int64(target.ID),
		"type": source.Type, "movedUsers": moved,
	})
	return &AdminClassActionReply{
		Code: 0, Message: "合并班级成功", ClassID: int64(target.ID), MovedUsers: moved,
	}, nil
}

// SetOrgTerm POST /v1/user/admin/org/term：管理员设置当前学期（system_configs org.current_term）。
func (s *ClassService) SetOrgTerm(ctx context.Context, req *AdminOrgTermRequest) (*AdminOrgTermReply, error) {
	if _, err := requireClassAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求参数不能为空")
	}
	term, err := validateClassTerm(req.Term)
	if err != nil {
		return nil, err
	}
	oldTerm, err := currentOrgTerm(ctx, s.db)
	if err != nil {
		return nil, internalError("设置当前学期失败", "ClassService.SetOrgTerm.current", err)
	}
	var cfg model.SystemConfig
	queryErr := s.db.WithContext(ctx).Where("key = ?", systemConfigOrgCurrentTerm).First(&cfg).Error
	switch {
	case queryErr == nil:
		if err := s.db.WithContext(ctx).Model(&model.SystemConfig{}).Where("id = ?", cfg.ID).
			Update("value", term).Error; err != nil {
			return nil, classWriteError("设置当前学期失败", "ClassService.SetOrgTerm.update", err)
		}
	case stderrors.Is(queryErr, gorm.ErrRecordNotFound):
		if err := s.db.WithContext(ctx).Create(&model.SystemConfig{
			Key:   systemConfigOrgCurrentTerm,
			Value: term,
		}).Error; err != nil {
			return nil, classWriteError("设置当前学期失败", "ClassService.SetOrgTerm.create", err)
		}
	default:
		return nil, internalError("设置当前学期失败", "ClassService.SetOrgTerm.query", queryErr)
	}
	s.recordClassOperation(ctx, "admin.org.set_term", 0, map[string]any{"oldTerm": oldTerm, "newTerm": term})
	return &AdminOrgTermReply{Code: 0, Message: "当前学期已更新", Term: term, OldTerm: oldTerm}, nil
}

// ---------------------------------------------------------------- 内部辅助

// getClass 读取班级（含 archived）；不存在返回 (nil, nil)，DB 错误返回内部错误。
func (s *ClassService) getClass(ctx context.Context, classID int64) (*model.Class, error) {
	if classID <= 0 {
		return nil, nil
	}
	var class model.Class
	err := s.db.WithContext(ctx).Where("id = ?", classID).First(&class).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, internalError("查询班级失败", "ClassService.getClass", err)
	}
	return &class, nil
}

// recordClassOperation 写后台班级操作日志（不写密码/敏感信息）。
// profileDal 为 nil（单测/降级装配）时跳过：typed nil 传给接口会变成非 nil 接口并 panic。
func (s *ClassService) recordClassOperation(ctx context.Context, action string, classID int64, detail map[string]any) {
	if s.profileDal == nil {
		return
	}
	recordUserOperation(ctx, s.profileDal, action, "class", classID, detail)
}

// requireClassReadSession 班级列表读权限：教师/助教/管理员（学生不可，供任务 targets 下拉）。
func requireClassReadSession(ctx context.Context) (*auth.Session, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsStaff() {
		return nil, kerrors.Forbidden("权限不足", "仅教师/助教/管理员可查看班级列表")
	}
	return sess, nil
}

// requireClassAdminSession 班级写权限：仅管理员。
func requireClassAdminSession(ctx context.Context) (*auth.Session, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanManageUsers() {
		return nil, kerrors.Forbidden("权限不足", "仅管理员可管理班级")
	}
	return sess, nil
}

// normalizeClassType 归一化班级类型：空串表示不过滤；非法值 400。
func normalizeClassType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case model.ClassTypeAdmin:
		return model.ClassTypeAdmin, nil
	case model.ClassTypeElective:
		return model.ClassTypeElective, nil
	default:
		return "", kerrors.BadRequest("参数错误", "type 只能是 admin 或 elective")
	}
}

// validateClassTerm 校验学期格式（如 2026-1）。
func validateClassTerm(raw string) (string, error) {
	term := strings.TrimSpace(raw)
	if term == "" {
		return "", kerrors.BadRequest("参数错误", "term 不能为空（如 2026-1）")
	}
	if len(term) > classTermMaxLen || !classTermPattern.MatchString(term) {
		return "", kerrors.BadRequest("参数错误", "term 格式应为 2026-1")
	}
	return term, nil
}

// validateClassName 校验班级名称。
func validateClassName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", kerrors.BadRequest("参数错误", "班级名称不能为空")
	}
	if len([]rune(name)) > classNameMaxLen {
		return "", kerrors.BadRequest("参数错误", "班级名称过长")
	}
	return name, nil
}

// trimClassField 校验可选字段长度并去空格。
func trimClassField(raw string, maxLen int, field string) (string, error) {
	value := strings.TrimSpace(raw)
	if len([]rune(value)) > maxLen {
		return "", kerrors.BadRequest("参数错误", field+" 过长")
	}
	return value, nil
}

// classMemberColumn 班级类型 → users 对应外键列（不做字符串拼接 SQL 注入：只来自常量）。
func classMemberColumn(classType string) string {
	if classType == model.ClassTypeElective {
		return "elective_class_id"
	}
	return "class_id"
}

// countClassReferencedUsers 统计未删除用户中引用该班的人数（用于「有学生禁删」保护）。
func countClassReferencedUsers(ctx context.Context, db *gorm.DB, classID int64, classType string) (int64, error) {
	if db == nil || classID <= 0 {
		return 0, nil
	}
	var count int64
	err := db.WithContext(ctx).Model(&model.User{}).
		Where(classMemberColumn(classType)+" = ?", classID).
		Count(&count).Error
	return count, err
}

// classMemberCountGroup 班级成员数分组扫描目标。
type classMemberCountGroup struct {
	ClassID int64
	Members int64
}

// loadClassMemberCounts 批量统计给定班级的当前成员数（引用即算，仅排除已删除用户）。
// 一次按 class_id / elective_class_id 分组，避免逐班 COUNT 的 N+1。
func loadClassMemberCounts(ctx context.Context, db *gorm.DB, classes []model.Class) (map[int64]int64, error) {
	result := make(map[int64]int64, len(classes))
	if db == nil || len(classes) == 0 {
		return result, nil
	}
	adminIDs := make([]int64, 0, len(classes))
	electiveIDs := make([]int64, 0, len(classes))
	for i := range classes {
		if classes[i].Type == model.ClassTypeElective {
			electiveIDs = append(electiveIDs, int64(classes[i].ID))
		} else {
			adminIDs = append(adminIDs, int64(classes[i].ID))
		}
	}
	if len(adminIDs) > 0 {
		var rows []classMemberCountGroup
		if err := db.WithContext(ctx).Model(&model.User{}).
			Select("class_id AS class_id, COUNT(*) AS members").
			Where("class_id IN ?", adminIDs).Group("class_id").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[row.ClassID] = row.Members
		}
	}
	if len(electiveIDs) > 0 {
		var rows []classMemberCountGroup
		if err := db.WithContext(ctx).Model(&model.User{}).
			Select("elective_class_id AS class_id, COUNT(*) AS members").
			Where("elective_class_id IN ?", electiveIDs).Group("elective_class_id").Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[row.ClassID] = row.Members
		}
	}
	return result, nil
}

// classWriteError 把写库错误收敛为用户可读提示；唯一约束冲突映射 409。
func classWriteError(reason, operation string, err error) error {
	if err != nil && strings.Contains(err.Error(), "23505") {
		return kerrors.New(409, "班级已存在", "同学期同类型下已存在同名班级")
	}
	log.Errorf("%s failed: %v", operation, err)
	return kerrors.InternalServer(reason, "服务器内部错误，请稍后重试")
}
