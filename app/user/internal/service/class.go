package service

// 班级管理（v1：无学期 / 无年级 / 无班主任）。
//
// 接口：
//   - GET  /v1/user/classes                 登录态 staff（教师/助教/管理员）可读，给任务 targets 下拉与后台班级页用；
//     只按 type 过滤、只返回 status=active；members=当前引用该班的未删除用户数（用于「有学生禁删」保护）。
//   - POST /v1/user/admin/classes/create    管理员新建班级（同类型同名已归档班级会被恢复为 active）。
//   - POST /v1/user/admin/classes/update    管理员改名/更新学院专业；class_id 不变，用户自动跟随。
//   - POST /v1/user/admin/classes/delete    管理员软删（status=archived）；有成员引用时 409，需先转班或合并。
//   - POST /v1/user/admin/classes/merge     管理员合并：把 users 对应班级外键迁到目标班后归档源班（仅同类型）。
//
// 唯一口径（v1 基线）：UNIQUE(type, LOWER(name)) WHERE status='active'。
// 红线：班级只能软删（archived），有学生引用时禁止删除；类型不随改名变化。
// 权限一律用 auth.Session 能力方法判断（IsStaff / CanManageUsers），禁止数字比较。

import (
	"context"
	stderrors "errors"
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
	classNameMaxLen = 128
	classCollegeLen = 128
	classMajorLen   = 128
)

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

// ClassListRequest GET /v1/user/classes 查询参数（v1 无学期维度，只按类型过滤）。
type ClassListRequest struct {
	Type string `json:"type" form:"type"`
}

// ClassListItem 班级列表行（供任务 targets 下拉与后台班级页）。v1 无学期/年级字段。
type ClassListItem struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	College string `json:"college"`
	Major   string `json:"major"`
	Members int64  `json:"members"`
}

// ClassListReply GET /v1/user/classes 响应。
type ClassListReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	List    []ClassListItem `json:"list"`
}

// AdminClassCreateRequest POST /v1/user/admin/classes/create 请求体（v1 字段见基线：type/name/college/major）。
type AdminClassCreateRequest struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	College string `json:"college"`
	Major   string `json:"major"`
}

// AdminClassUpdateRequest POST /v1/user/admin/classes/update 请求体。
// 指针字段区分「未传」（不改）与「传空」（清空学院/专业）。
type AdminClassUpdateRequest struct {
	ClassID int64   `json:"classId"`
	Name    *string `json:"name"`
	College *string `json:"college"`
	Major   *string `json:"major"`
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

// ---------------------------------------------------------------- 读：班级列表（staff）

// List GET /v1/user/classes：staff 可读的 active 班级列表（只按 type 过滤，v1 无学期）。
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
	query := s.db.WithContext(ctx).Model(&model.Class{}).Where("status = ?", model.ClassStatusActive)
	if classType != "" {
		query = query.Where("type = ?", classType)
	}
	var classes []model.Class
	if err := query.Order("type ASC, name ASC").Find(&classes).Error; err != nil {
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
			College: class.College,
			Major:   class.Major,
			Members: memberCounts[int64(class.ID)],
		})
	}
	return &ClassListReply{Code: 0, Message: "获取班级列表成功", List: list}, nil
}

// ---------------------------------------------------------------- 写：班级 CRUD / 合并（管理员）

// Create POST /v1/user/admin/classes/create：管理员新建班级；同类型同名已归档班级会被恢复为 active。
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

	// 1. active 同名（大小写不敏感）→ 409；2. 已归档同名 → 恢复并更新字段（避免唯一索引把重建路径堵死）。
	var existing model.Class
	err = s.db.WithContext(ctx).
		Where("type = ? AND LOWER(name) = LOWER(?)", classType, name).
		Order("(status = 'active') DESC, id DESC").
		First(&existing).Error
	switch {
	case err == nil:
		if existing.Status == model.ClassStatusActive {
			return nil, kerrors.New(409, "班级已存在", "同类型下已存在同名班级")
		}
		updates := map[string]any{
			"status":  model.ClassStatusActive,
			"college": college,
			"major":   major,
		}
		if err := s.db.WithContext(ctx).Model(&model.Class{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			return nil, classWriteError("恢复班级失败", "ClassService.Create.restore", err)
		}
		classID := int64(existing.ID)
		s.recordClassOperation(ctx, "admin.class.restore", classID, map[string]any{"type": classType, "name": name})
		return &AdminClassActionReply{Code: 0, Message: "已恢复归档班级", ClassID: classID}, nil
	case !stderrors.Is(err, gorm.ErrRecordNotFound):
		return nil, internalError("创建班级失败", "ClassService.Create.existing", err)
	}

	class := &model.Class{
		Type:    classType,
		Name:    name,
		College: college,
		Major:   major,
		Status:  model.ClassStatusActive,
	}
	if err := s.db.WithContext(ctx).Create(class).Error; err != nil {
		return nil, classWriteError("创建班级失败", "ClassService.Create", err)
	}
	classID := int64(class.ID)
	s.recordClassOperation(ctx, "admin.class.create", classID, map[string]any{
		"type": classType, "name": name,
	})
	return &AdminClassActionReply{Code: 0, Message: "创建班级成功", ClassID: classID}, nil
}

// Update POST /v1/user/admin/classes/update：改名/更新字段；class_id 不变，用户自动跟随。
// 类型不允许修改（需要时新建后用 merge 迁移）。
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
				Where("id <> ? AND type = ? AND status = ? AND LOWER(name) = LOWER(?)",
					class.ID, class.Type, model.ClassStatusActive, name).
				Count(&conflict).Error; convErr != nil {
				return nil, internalError("更新班级失败", "ClassService.Update.conflict", convErr)
			}
			if conflict > 0 {
				return nil, kerrors.New(409, "班级名已存在", "同类型下已存在同名班级")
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
	s.recordClassOperation(ctx, "admin.class.delete", req.ClassID, map[string]any{"type": class.Type, "name": class.Name})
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

// recordClassOperation 写后台班级操作日志（不写密码/敏感信息；detail 由 json.Marshal 生成合法 JSON）。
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
		return kerrors.New(409, "班级已存在", "同类型下已存在同名班级")
	}
	log.Errorf("%s failed: %v", operation, err)
	return kerrors.InternalServer(reason, "服务器内部错误，请稍后重试")
}
