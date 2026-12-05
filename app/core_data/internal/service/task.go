package service

// 二期任务服务（spec §8；迁移 0009）。
//
// 职责：任务 CRUD/归档/手动确认/列表/详情/红点/归档快照读取，权限矩阵见 §8.3。
// 判定引擎在 task_judge.go，统计/CSV/快照在 task_stats.go，纯规则在 task_rules.go。
//
// 关键红线：
//   - 归档任务不进任何列表/红点；只能归档不物理删除；
//   - 目标成员按当前班级/团队实时解析（后进班/进队自动纳入），跨模块只走 contracts.OrgBridge；
//   - 个人进度缓存 key 含 userId；手动确认后精确失效相关缓存（不 SCAN）；
//   - 对外错误只给中文提示，原始 DB 错误只进日志（SEC-17）。

import (
	"context"
	stderrors "errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	data2 "jufe-algo/app/common/data"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// TaskService 任务服务（HTTP 手写 handler 直接调用）。
type TaskService struct {
	db         *gorm.DB
	rdb        *redis.Client
	dal        *dal.TaskDal
	userBridge contracts.UserBridge
}

// NewTaskService 构造任务服务；userBridge 由 cmd/server 在 user 模块就绪后注入。
func NewTaskService(d *data.Data, userBridge contracts.UserBridge) *TaskService {
	return &TaskService{db: d.DB, rdb: d.RDB, dal: dal.NewTaskDal(d), userBridge: userBridge}
}

// ---------------------------------------------------------------- 请求 / 响应 DTO

// TaskListRequest GET /v1/core/task/list 查询参数。
type TaskListRequest struct {
	Scope    string `json:"scope"`
	Status   string `json:"status"`
	Page     int64  `json:"page"`
	PageSize int64  `json:"pageSize"`
}

// TaskDetailRequest GET /v1/core/task/detail 查询参数。
type TaskDetailRequest struct {
	ID int64 `json:"id"`
}

// TaskCreateRequest POST /v1/core/task/create 请求体。
type TaskCreateRequest struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	StartAt     int64             `json:"startAt"`
	DueAt       int64             `json:"dueAt"`
	Targets     []TaskTargetInput `json:"targets"`
	Items       []TaskItemInput   `json:"items"`
}

// TaskUpdateRequest POST /v1/core/task/update 请求体（旧任务归档 + 新建任务，spec §8.4）。
type TaskUpdateRequest struct {
	TaskID int64 `json:"taskId"`
	TaskCreateRequest
}

// TaskArchiveRequest POST /v1/core/task/archive 请求体。
type TaskArchiveRequest struct {
	TaskID int64 `json:"taskId"`
}

// TaskArchiveDetailRequest GET /v1/core/task/archive/detail 查询参数。
type TaskArchiveDetailRequest struct {
	ID int64 `json:"id"`
}

// TaskManualCheckRequest POST /v1/core/task/manual-check 请求体。
type TaskManualCheckRequest struct {
	TaskID int64  `json:"taskId"`
	ItemID int64  `json:"itemId"`
	UserID int64  `json:"userId"`
	Done   bool   `json:"done"`
	Note   string `json:"note"`
}

// TaskStatsRequest GET /v1/core/task/stats 查询参数（targetType/targetId 可筛选单个对象）。
type TaskStatsRequest struct {
	TaskID     int64  `json:"taskId"`
	TargetType string `json:"targetType"`
	TargetID   int64  `json:"targetId"`
}

// TaskExportRequest GET /v1/core/task/export 查询参数（与 stats 同口径）。
type TaskExportRequest struct {
	TaskID     int64  `json:"taskId"`
	TargetType string `json:"targetType"`
	TargetID   int64  `json:"targetId"`
}

// TaskAdminListRequest GET /v1/core/admin/task/list 查询参数（管理员）。
type TaskAdminListRequest struct {
	Status   string `json:"status"`
	Keyword  string `json:"keyword"`
	Page     int64  `json:"page"`
	PageSize int64  `json:"pageSize"`
}

// TaskItemInfo 任务项展示结构。
type TaskItemInfo struct {
	ID          int64  `json:"id"`
	ItemType    string `json:"itemType"`
	Sort        int    `json:"sort"`
	Platform    string `json:"platform"`
	ProblemKey  string `json:"problemKey"`
	ProblemName string `json:"problemName"`
	ProblemURL  string `json:"problemUrl"`
	TargetCount int    `json:"targetCount"`
	ManualTitle string `json:"manualTitle"`
	ManualDesc  string `json:"manualDesc"`
	// Title 是展示用标题（指定题=平台+题号+题名；刷题量=目标题数；手动项=手动标题）。
	Title string `json:"title"`
}

// TaskTargetInfo 任务对象展示结构（成员数只在对账/详情接口填充）。
type TaskTargetInfo struct {
	TargetType string `json:"targetType"`
	TargetID   int64  `json:"targetId"`
	TargetName string `json:"targetName"`
	Members    int    `json:"members"`
}

// TaskInfo 任务主体信息。
type TaskInfo struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	CreatorID   int64  `json:"creatorId"`
	CreatorName string `json:"creatorName"`
	CreatorRole int    `json:"creatorRole"`
	StartAt     int64  `json:"startAt"`
	DueAt       int64  `json:"dueAt"`
	Status      string `json:"status"`
	ArchivedBy  int64  `json:"archivedBy"`
	ArchivedAt  int64  `json:"archivedAt"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// TaskListItem 任务列表行。
type TaskListItem struct {
	TaskInfo
	Expired     bool             `json:"expired"`
	ItemCount   int              `json:"itemCount"`
	TargetCount int              `json:"targetCount"`
	Targets     []TaskTargetInfo `json:"targets"`
	MyProgress  *TaskProgress    `json:"myProgress,omitempty"`
}

// TaskListData GET /v1/core/task/list 的 data。
type TaskListData struct {
	Page         int64          `json:"page"`
	PageSize     int64          `json:"pageSize"`
	Total        int64          `json:"total"`
	List         []TaskListItem `json:"list"`
	DataSyncedAt int64          `json:"dataSyncedAt"`
}

// TaskListReply GET /v1/core/task/list 响应。
type TaskListReply struct {
	Code    int64        `json:"code"`
	Message string       `json:"message"`
	Data    TaskListData `json:"data"`
}

// TaskDetailData GET /v1/core/task/detail 的 data。
type TaskDetailData struct {
	Task           TaskInfo         `json:"task"`
	Items          []TaskItemInfo   `json:"items"`
	Targets        []TaskTargetInfo `json:"targets"`
	MyProgress     *TaskProgress    `json:"myProgress"`
	IsCreator      bool             `json:"isCreator"`
	CanManage      bool             `json:"canManage"`
	CanManualCheck bool             `json:"canManualCheck"`
	DataSyncedAt   int64            `json:"dataSyncedAt"`
}

// TaskDetailReply GET /v1/core/task/detail 响应。
type TaskDetailReply struct {
	Code    int64          `json:"code"`
	Message string         `json:"message"`
	Data    TaskDetailData `json:"data"`
}

// TaskCreateData POST /v1/core/task/create 的 data。
type TaskCreateData struct {
	TaskID int64 `json:"taskId"`
}

// TaskCreateReply POST /v1/core/task/create 响应。
type TaskCreateReply struct {
	Code    int64          `json:"code"`
	Message string         `json:"message"`
	Data    TaskCreateData `json:"data"`
}

// TaskUpdateData POST /v1/core/task/update 的 data（旧任务归档 + 新任务 ID）。
type TaskUpdateData struct {
	ArchivedTaskID int64 `json:"archivedTaskId"`
	TaskID         int64 `json:"taskId"`
}

// TaskUpdateReply POST /v1/core/task/update 响应。
type TaskUpdateReply struct {
	Code    int64          `json:"code"`
	Message string         `json:"message"`
	Data    TaskUpdateData `json:"data"`
}

// TaskArchiveData POST /v1/core/task/archive 的 data。
type TaskArchiveData struct {
	TaskID          int64 `json:"taskId"`
	AlreadyArchived bool  `json:"alreadyArchived"`
}

// TaskArchiveReply POST /v1/core/task/archive 响应。
type TaskArchiveReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    TaskArchiveData `json:"data"`
}

// TaskManualCheckData POST /v1/core/task/manual-check 的 data。
type TaskManualCheckData struct {
	TaskID int64  `json:"taskId"`
	ItemID int64  `json:"itemId"`
	UserID int64  `json:"userId"`
	Done   bool   `json:"done"`
	Source string `json:"source"`
}

// TaskManualCheckReply POST /v1/core/task/manual-check 响应。
type TaskManualCheckReply struct {
	Code    int64               `json:"code"`
	Message string              `json:"message"`
	Data    TaskManualCheckData `json:"data"`
}

// TaskBadgeData GET /v1/core/task/badge 的 data。
type TaskBadgeData struct {
	Count int64 `json:"count"`
}

// TaskBadgeReply GET /v1/core/task/badge 响应。
type TaskBadgeReply struct {
	Code    int64         `json:"code"`
	Message string        `json:"message"`
	Data    TaskBadgeData `json:"data"`
}

// TaskArchiveDetailData GET /v1/core/task/archive/detail 的 data。
type TaskArchiveDetailData struct {
	Task       TaskInfo `json:"task"`
	ArchivedAt int64    `json:"archivedAt"`
	// Snapshot 是归档快照 JSON；管理角色/创建者返回全量，普通成员只返回本人记录与汇总。
	Snapshot any `json:"snapshot"`
}

// TaskArchiveDetailReply GET /v1/core/task/archive/detail 响应。
type TaskArchiveDetailReply struct {
	Code    int64                 `json:"code"`
	Message string                `json:"message"`
	Data    TaskArchiveDetailData `json:"data"`
}

// TaskAdminListReply GET /v1/core/admin/task/list 响应（管理员）。
type TaskAdminListReply struct {
	Code    int64        `json:"code"`
	Message string       `json:"message"`
	Data    TaskListData `json:"data"`
}

// ---------------------------------------------------------------- 成员解析

// taskResolvedTarget 单个对象的解析结果（成员为当前实时成员）。
type taskResolvedTarget struct {
	TargetType string
	TargetID   int64
	TargetName string
	MemberIDs  []int64
}

// taskMember 任务目标成员（多个对象命中同一人时合并 TargetRefs）。
type taskMember struct {
	UserID          int64
	Username        string
	Name            string
	Avatar          string
	StudentID7      string
	StudentID10     string
	ClassID         int64
	ElectiveClassID int64
	TargetRefs      []string
}

// taskMembership 任务全部对象的实时成员集合。
type taskMembership struct {
	Members []taskMember
	ByUser  map[int64]*taskMember
	Targets []taskResolvedTarget
}

func targetRef(targetType string, targetID int64) string {
	return targetType + ":" + strconv.FormatInt(targetID, 10)
}

// resolveMembers 按当前班级/团队成员实时解析任务对象（跨模块走 contracts.OrgBridge）。
// 非 active 用户（离校/禁用）不纳入任务成员；删除的班级/团队按空成员处理。
func (s *TaskService) resolveMembers(ctx context.Context, targets []model.TaskTarget) (*taskMembership, error) {
	result := &taskMembership{
		Members: make([]taskMember, 0),
		ByUser:  make(map[int64]*taskMember),
		Targets: make([]taskResolvedTarget, 0, len(targets)),
	}
	memberMap := make(map[int64]*taskMember)
	seenTargets := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		key := target.TargetType + ":" + strconv.FormatInt(target.TargetID, 10)
		if _, ok := seenTargets[key]; ok {
			continue
		}
		seenTargets[key] = struct{}{}
		resolved := taskResolvedTarget{TargetType: target.TargetType, TargetID: target.TargetID}
		var orgs []contracts.OrgUser
		switch target.TargetType {
		case model.TaskTargetTypeClass:
			brief, err := s.userBridge.GetClassBrief(ctx, target.TargetID)
			if err != nil {
				return nil, err
			}
			if brief != nil {
				resolved.TargetName = brief.Name
			}
			orgs, err = s.userBridge.ListClassMembers(ctx, target.TargetID)
			if err != nil {
				return nil, err
			}
		case model.TaskTargetTypeTeam:
			brief, err := s.userBridge.GetTeamBrief(ctx, target.TargetID)
			if err != nil {
				return nil, err
			}
			if brief != nil {
				resolved.TargetName = brief.Name
			}
			orgs, err = s.userBridge.ListTeamMembers(ctx, target.TargetID)
			if err != nil {
				return nil, err
			}
		case model.TaskTargetTypeUser:
			orgMap, err := s.userBridge.GetUserOrgs(ctx, []int64{target.TargetID})
			if err != nil {
				return nil, err
			}
			if org, ok := orgMap[target.TargetID]; ok {
				resolved.TargetName = org.Name
				orgs = []contracts.OrgUser{org}
			}
		default:
			return nil, kerrors.InternalServer("数据异常", "任务对象类型非法")
		}
		for _, org := range orgs {
			if !isOrgMemberActive(org.Status) {
				continue
			}
			resolved.MemberIDs = append(resolved.MemberIDs, org.UserID)
			member, ok := memberMap[org.UserID]
			if !ok {
				member = &taskMember{
					UserID:          org.UserID,
					Username:        org.Username,
					Name:            org.Name,
					Avatar:          org.Avatar,
					StudentID7:      org.StudentID7,
					StudentID10:     org.StudentID10,
					ClassID:         org.ClassID,
					ElectiveClassID: org.ElectiveClassID,
					TargetRefs:      make([]string, 0, 1),
				}
				memberMap[org.UserID] = member
			}
			ref := targetRef(target.TargetType, target.TargetID)
			member.TargetRefs = appendUniqueString(member.TargetRefs, ref)
		}
		sort.Slice(resolved.MemberIDs, func(i, j int) bool { return resolved.MemberIDs[i] < resolved.MemberIDs[j] })
		result.Targets = append(result.Targets, resolved)
	}
	result.Members = make([]taskMember, 0, len(memberMap))
	for _, member := range memberMap {
		result.Members = append(result.Members, *member)
	}
	sort.Slice(result.Members, func(i, j int) bool { return result.Members[i].UserID < result.Members[j].UserID })
	// 统一按最终切片重建 ByUser，避免持有扩容前元素的悬垂指针。
	result.ByUser = make(map[int64]*taskMember, len(result.Members))
	for i := range result.Members {
		result.ByUser[result.Members[i].UserID] = &result.Members[i]
	}
	return result, nil
}

// appendUniqueString 追加不重复字符串。
func appendUniqueString(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

// memberIDs 返回任务成员 ID 列表（已排序）。
func (m *taskMembership) memberIDs() []int64 {
	if m == nil {
		return []int64{}
	}
	ids := make([]int64, 0, len(m.Members))
	for i := range m.Members {
		ids = append(ids, m.Members[i].UserID)
	}
	return ids
}

// resolvedTargetInfos 把解析结果转为对外对象信息（含成员数）。
func resolvedTargetInfos(membership *taskMembership) []TaskTargetInfo {
	if membership == nil {
		return []TaskTargetInfo{}
	}
	list := make([]TaskTargetInfo, 0, len(membership.Targets))
	for _, target := range membership.Targets {
		list = append(list, TaskTargetInfo{
			TargetType: target.TargetType,
			TargetID:   target.TargetID,
			TargetName: target.TargetName,
			Members:    len(target.MemberIDs),
		})
	}
	return list
}

// ---------------------------------------------------------------- 创建 / 修改 / 归档

// Create POST /v1/core/task/create：建任务（多 targets + 三类 item）。
func (s *TaskService) Create(ctx context.Context, req *TaskCreateRequest) (*TaskCreateReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求不能为空")
	}
	task, items, targets, err := s.buildTaskDraft(ctx, sess, req.Title, req.Description, req.StartAt, req.DueAt, req.Targets, req.Items)
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.dal.CreateTaskTx(ctx, tx, task, items, targets)
	}); err != nil {
		return nil, taskMappedError("创建任务失败", "TaskService.Create", err)
	}
	s.invalidateTargetSummaryCache(ctx, targets)
	return &TaskCreateReply{
		Code:    0,
		Message: "任务创建成功",
		Data:    TaskCreateData{TaskID: int64(task.ID)},
	}, nil
}

// buildTaskDraft 校验任务参数 + 权限，返回待写入的任务/items/targets（创建与修改共用）。
func (s *TaskService) buildTaskDraft(ctx context.Context, sess *auth.Session, title, description string, startAt, dueAt int64, targetInputs []TaskTargetInput, itemInputs []TaskItemInput) (*model.Task, []model.TaskItem, []model.TaskTarget, error) {
	normalizedTitle, err := trimTaskTitle(title)
	if err != nil {
		return nil, nil, nil, err
	}
	normalizedDescription, err := normalizeTaskDescription(description)
	if err != nil {
		return nil, nil, nil, err
	}
	start, due, err := normalizeTaskWindow(startAt, dueAt)
	if err != nil {
		return nil, nil, nil, err
	}
	items, hasManual, err := normalizeTaskItems(itemInputs)
	if err != nil {
		return nil, nil, nil, err
	}
	if hasManual && !canCreateManualItem(sess) {
		return nil, nil, nil, kerrors.Forbidden("权限不足", "手动项只能由教师/助教/管理员创建")
	}
	targets, err := normalizeTaskTargets(targetInputs)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := s.validateCreateTargets(ctx, sess, targets); err != nil {
		return nil, nil, nil, err
	}
	task := &model.Task{
		Title:       normalizedTitle,
		Description: normalizedDescription,
		CreatorID:   sess.UserID,
		CreatorRole: sess.RoleID,
		StartAt:     start,
		DueAt:       due,
		Status:      model.TaskStatusActive,
	}
	return task, items, targets, nil
}

// validateCreateTargets 按 §8.3 权限矩阵校验布置对象：
//
//	学生：user=仅自己；组长（学生）：team=仅本队（user 仍只能自己）；
//	助教：class=仅自己选班班、user=本选班班成员/自己，team 禁止；
//	管理员/教师：class/team/user 全部。
func (s *TaskService) validateCreateTargets(ctx context.Context, sess *auth.Session, targets []model.TaskTarget) error {
	org, err := s.userBridge.GetUserOrg(ctx, sess.UserID)
	if err != nil {
		return taskMappedError("权限校验失败", "TaskService.validateCreateTargets.GetUserOrg", err)
	}
	var coachElectiveID int64
	if org != nil {
		coachElectiveID = org.ElectiveClassID
	}
	for _, target := range targets {
		switch target.TargetType {
		case model.TaskTargetTypeClass:
			if !canCreateClassTarget(sess) {
				return kerrors.Forbidden("权限不足", "学生不能布置班级任务")
			}
			brief, briefErr := s.userBridge.GetClassBrief(ctx, target.TargetID)
			if briefErr != nil {
				return taskMappedError("权限校验失败", "TaskService.validateCreateTargets.GetClassBrief", briefErr)
			}
			if brief == nil {
				return kerrors.BadRequest("参数错误", "班级不存在")
			}
			if brief.Status != "" && brief.Status != "active" {
				return kerrors.BadRequest("参数错误", "班级已归档，不能布置任务")
			}
			if sess.IsCoach() {
				if coachElectiveID == 0 || coachElectiveID != target.TargetID {
					return kerrors.Forbidden("权限不足", "助教只能给本人所在的选班班布置任务")
				}
			}
		case model.TaskTargetTypeTeam:
			brief, briefErr := s.userBridge.GetTeamBrief(ctx, target.TargetID)
			if briefErr != nil {
				return taskMappedError("权限校验失败", "TaskService.validateCreateTargets.GetTeamBrief", briefErr)
			}
			if brief == nil {
				return kerrors.BadRequest("参数错误", "团队不存在")
			}
			if brief.Status != "" && brief.Status != "active" {
				return kerrors.BadRequest("参数错误", "团队已解散，不能布置任务")
			}
			if canCreateTeamTarget(sess) {
				continue
			}
			if org == nil || org.TeamID != target.TargetID || org.TeamRole != model.OrgTeamRoleLeader {
				return kerrors.Forbidden("权限不足", "只能给自己担任组长的团队布置任务")
			}
		case model.TaskTargetTypeUser:
			orgMap, orgErr := s.userBridge.GetUserOrgs(ctx, []int64{target.TargetID})
			if orgErr != nil {
				return taskMappedError("权限校验失败", "TaskService.validateCreateTargets.GetUserOrgs", orgErr)
			}
			targetOrg, exists := orgMap[target.TargetID]
			if !exists || !isOrgMemberActive(targetOrg.Status) {
				return kerrors.BadRequest("参数错误", "用户不存在或已离校")
			}
			if sess.IsAdmin() || sess.IsTeacher() {
				continue
			}
			if sess.IsCoach() {
				if target.TargetID == sess.UserID {
					continue
				}
				if coachElectiveID == 0 || targetOrg.ElectiveClassID != coachElectiveID {
					return kerrors.Forbidden("权限不足", "助教只能给本人选班班的学生布置任务")
				}
				continue
			}
			if target.TargetID != sess.UserID {
				return kerrors.Forbidden("权限不足", "学生只能给自己布置任务")
			}
		}
	}
	return nil
}

// Update POST /v1/core/task/update：旧任务归档（写快照）+ 新建任务（spec §8.4）。
//
// 并发安全（P0 修复）：整个「锁旧任务行 → 锁内重读 items/targets → 构建快照 → 归档 → 建新任务」
// 在同一事务内完成；人工确认同样先锁 tasks 行再写 checks，因此确认不会落在快照构建与归档提交之间。
func (s *TaskService) Update(ctx context.Context, req *TaskUpdateRequest) (*TaskUpdateReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.TaskID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "任务 ID 不能为空")
	}
	// 先校验新任务参数与权限（只读组织数据、不写库），再进入归档事务。
	newTask, newItems, newTargets, err := s.buildTaskDraft(ctx, sess, req.Title, req.Description, req.StartAt, req.DueAt, req.Targets, req.Items)
	if err != nil {
		return nil, err
	}
	var oldTargets []model.TaskTarget
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		oldTask, lockErr := s.dal.GetTaskForUpdate(ctx, tx, req.TaskID)
		if lockErr != nil {
			return lockErr
		}
		if oldTask == nil {
			return kerrors.NotFound("任务不存在", "任务不存在")
		}
		if !canManageTask(sess, oldTask) {
			return kerrors.Forbidden("权限不足", "只有任务创建者或管理员可以修改任务")
		}
		if oldTask.IsArchived() {
			return taskConflict("任务已归档", "已归档任务不能修改，请新建任务")
		}
		oldItems, itemsErr := s.dal.ListItemsTx(tx, req.TaskID)
		if itemsErr != nil {
			return itemsErr
		}
		oldTargets, itemsErr = s.dal.ListTargetsTx(tx, req.TaskID)
		if itemsErr != nil {
			return itemsErr
		}
		archivedAt := time.Now().UTC()
		payload, payloadErr := s.buildSnapshotPayloadTx(ctx, tx, oldTask, oldItems, oldTargets, archivedAt)
		if payloadErr != nil {
			return payloadErr
		}
		payloadJSON, marshalErr := marshalTaskSnapshot(payload)
		if marshalErr != nil {
			return marshalErr
		}
		archived, archiveErr := s.dal.ArchiveTaskTx(tx, req.TaskID, sess.UserID, archivedAt)
		if archiveErr != nil {
			return archiveErr
		}
		if archived == 0 {
			return taskConflict("任务已归档", "任务已被归档，请刷新后重试")
		}
		if snapshotErr := s.dal.CreateSnapshotTx(tx, req.TaskID, payloadJSON); snapshotErr != nil {
			return snapshotErr
		}
		return s.dal.CreateTaskTx(ctx, tx, newTask, newItems, newTargets)
	})
	if err != nil {
		return nil, taskMappedError("修改任务失败", "TaskService.Update", err)
	}
	s.invalidateProgressCache(ctx, req.TaskID)
	s.invalidateStatsCache(ctx, req.TaskID, oldTargets)
	s.invalidateTargetSummaryCache(ctx, oldTargets)
	s.invalidateTargetSummaryCache(ctx, newTargets)
	return &TaskUpdateReply{
		Code:    0,
		Message: "任务已修改（旧任务已归档）",
		Data:    TaskUpdateData{ArchivedTaskID: req.TaskID, TaskID: int64(newTask.ID)},
	}, nil
}

// Archive POST /v1/core/task/archive：归档任务并写快照（幂等；只能归档不物理删除）。
//
// 并发安全（P0 修复）：在事务内先对 tasks 行 SELECT ... FOR UPDATE，再锁内重读 items/targets 并
// 构建快照，最后 UPDATE status + INSERT snapshot。人工确认走同一把行锁，因此「归档前已提交的确认」
// 一定进入快照，「归档后到达的确认」会被 409 拒绝，不会出现快照漏确认。
func (s *TaskService) Archive(ctx context.Context, req *TaskArchiveRequest) (*TaskArchiveReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.TaskID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "任务 ID 不能为空")
	}
	alreadyArchived := false
	var cacheTargets []model.TaskTarget
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, lockErr := s.dal.GetTaskForUpdate(ctx, tx, req.TaskID)
		if lockErr != nil {
			return lockErr
		}
		if task == nil {
			return kerrors.NotFound("任务不存在", "任务不存在")
		}
		if !canManageTask(sess, task) {
			return kerrors.Forbidden("权限不足", "只有任务创建者或管理员可以归档任务")
		}
		items, itemsErr := s.dal.ListItemsTx(tx, req.TaskID)
		if itemsErr != nil {
			return itemsErr
		}
		cacheTargets, itemsErr = s.dal.ListTargetsTx(tx, req.TaskID)
		if itemsErr != nil {
			return itemsErr
		}
		archivedAt := time.Now().UTC()
		if task.IsArchived() {
			// 幂等分支：已归档任务若缺快照（极端数据漂移），在锁内补写一份；否则直接返回。
			snapshot, snapshotErr := s.dal.GetSnapshotTx(tx, req.TaskID)
			if snapshotErr != nil {
				return snapshotErr
			}
			alreadyArchived = true
			if snapshot != nil {
				return nil
			}
			if task.ArchivedAt != nil {
				archivedAt = *task.ArchivedAt
			}
			payload, payloadErr := s.buildSnapshotPayloadTx(ctx, tx, task, items, cacheTargets, archivedAt)
			if payloadErr != nil {
				return payloadErr
			}
			payloadJSON, marshalErr := marshalTaskSnapshot(payload)
			if marshalErr != nil {
				return marshalErr
			}
			return s.dal.CreateSnapshotTx(tx, req.TaskID, payloadJSON)
		}
		payload, payloadErr := s.buildSnapshotPayloadTx(ctx, tx, task, items, cacheTargets, archivedAt)
		if payloadErr != nil {
			return payloadErr
		}
		payloadJSON, marshalErr := marshalTaskSnapshot(payload)
		if marshalErr != nil {
			return marshalErr
		}
		archived, archiveErr := s.dal.ArchiveTaskTx(tx, req.TaskID, sess.UserID, archivedAt)
		if archiveErr != nil {
			return archiveErr
		}
		if archived == 0 {
			// 行锁下不应发生；按幂等成功处理，不写半成品快照。
			alreadyArchived = true
			return nil
		}
		return s.dal.CreateSnapshotTx(tx, req.TaskID, payloadJSON)
	})
	if err != nil {
		return nil, taskMappedError("归档任务失败", "TaskService.Archive", err)
	}
	s.invalidateProgressCache(ctx, req.TaskID)
	s.invalidateStatsCache(ctx, req.TaskID, cacheTargets)
	s.invalidateTargetSummaryCache(ctx, cacheTargets)
	return &TaskArchiveReply{Code: 0, Message: "任务已归档", Data: TaskArchiveData{TaskID: req.TaskID, AlreadyArchived: alreadyArchived}}, nil
}

// ensureSnapshot 为已归档但缺快照的任务补写快照（幂等；锁内构建，避免与人工确认竞态）。
func (s *TaskService) ensureSnapshot(ctx context.Context, taskID int64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, lockErr := s.dal.GetTaskForUpdate(ctx, tx, taskID)
		if lockErr != nil {
			return lockErr
		}
		if task == nil {
			return nil
		}
		snapshot, snapshotErr := s.dal.GetSnapshotTx(tx, taskID)
		if snapshotErr != nil || snapshot != nil {
			return snapshotErr
		}
		items, itemsErr := s.dal.ListItemsTx(tx, taskID)
		if itemsErr != nil {
			return itemsErr
		}
		targets, itemsErr := s.dal.ListTargetsTx(tx, taskID)
		if itemsErr != nil {
			return itemsErr
		}
		archivedAt := time.Now().UTC()
		if task.ArchivedAt != nil {
			archivedAt = *task.ArchivedAt
		}
		payload, payloadErr := s.buildSnapshotPayloadTx(ctx, tx, task, items, targets, archivedAt)
		if payloadErr != nil {
			return payloadErr
		}
		payloadJSON, marshalErr := marshalTaskSnapshot(payload)
		if marshalErr != nil {
			return marshalErr
		}
		return s.dal.CreateSnapshotTx(tx, taskID, payloadJSON)
	})
}

// ---------------------------------------------------------------- 手动确认

// ManualCheck POST /v1/core/task/manual-check：人工确认/覆盖（done=false 即撤销，回到自动判定）。
//
// 并发安全（P0 修复）：写 checks 前在事务内对 tasks 行 SELECT ... FOR UPDATE 并判 archived；
// 归档同样先锁该行。两者串行化：归档前提交的确认会进入快照，归档后到达的确认返回 409。
func (s *TaskService) ManualCheck(ctx context.Context, req *TaskManualCheckRequest) (*TaskManualCheckReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if !isTaskStaff(sess) {
		return nil, kerrors.Forbidden("权限不足", "只有教师/助教/管理员可以手动确认任务完成")
	}
	if req == nil || req.TaskID <= 0 || req.ItemID <= 0 || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "taskId/itemId/userId 不能为空")
	}
	note := strings.TrimSpace(req.Note)
	if len([]rune(note)) > maxManualNoteRunes {
		return nil, kerrors.BadRequest("参数错误", "确认备注不能超过 200 字")
	}
	var task *model.Task
	var items []model.TaskItem
	var targets []model.TaskTarget
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedTask, lockErr := s.dal.GetTaskForUpdate(ctx, tx, req.TaskID)
		if lockErr != nil {
			return lockErr
		}
		if lockedTask == nil {
			return kerrors.NotFound("任务不存在", "任务不存在")
		}
		if lockedTask.IsArchived() {
			return taskConflict("任务已归档", "已归档任务的完成记录不可修改")
		}
		task = lockedTask
		lockedItems, itemsErr := s.dal.ListItemsTx(tx, req.TaskID)
		if itemsErr != nil {
			return itemsErr
		}
		items = lockedItems
		itemExists := false
		for i := range items {
			if int64(items[i].ID) == req.ItemID {
				itemExists = true
				break
			}
		}
		if !itemExists {
			return kerrors.BadRequest("参数错误", "任务项不存在")
		}
		lockedTargets, targetsErr := s.dal.ListTargetsTx(tx, req.TaskID)
		if targetsErr != nil {
			return targetsErr
		}
		targets = lockedTargets
		membership, resolveErr := s.resolveMembers(ctx, targets)
		if resolveErr != nil {
			return resolveErr
		}
		if _, ok := membership.ByUser[req.UserID]; !ok {
			return kerrors.BadRequest("参数错误", "该用户不是本任务的对象成员")
		}
		if sess.IsCoach() {
			coachOrg, orgErr := s.userBridge.GetUserOrg(ctx, sess.UserID)
			if orgErr != nil {
				return orgErr
			}
			targetOrgMap, orgErr := s.userBridge.GetUserOrgs(ctx, []int64{req.UserID})
			if orgErr != nil {
				return orgErr
			}
			targetOrg, ok := targetOrgMap[req.UserID]
			if !ok || coachOrg == nil || coachOrg.ElectiveClassID == 0 || targetOrg.ElectiveClassID != coachOrg.ElectiveClassID {
				return kerrors.Forbidden("权限不足", "助教只能确认本人选班班的学生")
			}
		}
		if req.Done {
			check := &model.TaskItemCheck{
				TaskID:    req.TaskID,
				ItemID:    req.ItemID,
				UserID:    req.UserID,
				CheckedBy: sess.UserID,
				Note:      note,
				CheckedAt: time.Now().UTC(),
			}
			return s.dal.UpsertCheckTx(tx, check)
		}
		_, deleteErr := s.dal.DeleteCheckTx(tx, req.ItemID, req.UserID)
		return deleteErr
	})
	if err != nil {
		return nil, taskMappedError("人工确认失败", "TaskService.ManualCheck", err)
	}
	s.invalidateProgressCache(ctx, req.TaskID, req.UserID)
	s.invalidateStatsCache(ctx, req.TaskID, targets)
	s.invalidateTargetSummaryCache(ctx, targets)
	// 提交后再算实际状态（撤销后可能仍由自动判定完成，例如指定题已 AC）。
	progress, err := s.judgeOneUser(ctx, task, items, req.UserID)
	if err != nil {
		return nil, taskMappedError("计算任务进度失败", "TaskService.ManualCheck.Judge", err)
	}
	source := "none"
	done := false
	for _, entry := range progress.Items {
		if entry.ItemID == req.ItemID {
			source = entry.Source
			done = entry.Done
			break
		}
	}
	return &TaskManualCheckReply{
		Code:    0,
		Message: "操作成功",
		Data: TaskManualCheckData{
			TaskID: req.TaskID,
			ItemID: req.ItemID,
			UserID: req.UserID,
			Done:   done,
			Source: source,
		},
	}, nil
}

// ---------------------------------------------------------------- 列表 / 详情 / 红点 / 归档详情 / 后台

// List GET /v1/core/task/list：我收到的（scope=mine，默认）/ 我布置的（scope=created）。
func (s *TaskService) List(ctx context.Context, req *TaskListRequest) (*TaskListReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &TaskListRequest{}
	}
	scope, err := normalizeTaskListScope(req.Scope)
	if err != nil {
		return nil, err
	}
	page, pageSize := normalizeTaskPagination(req.Page, req.PageSize)
	var tasks []model.Task
	var total int64
	switch scope {
	case taskListScopeMine:
		org, orgErr := s.userBridge.GetUserOrg(ctx, sess.UserID)
		if orgErr != nil {
			return nil, taskMappedError("获取任务列表失败", "TaskService.List.GetUserOrg", orgErr)
		}
		var classID, electiveClassID, teamID int64
		if org != nil {
			classID, electiveClassID, teamID = org.ClassID, org.ElectiveClassID, org.TeamID
		}
		tasks, total, err = s.dal.ListMemberTasks(ctx, sess.UserID, classID, electiveClassID, teamID, page, pageSize)
	default:
		statuses, statusErr := normalizeTaskStatusFilter(req.Status, taskStatusFilterActive)
		if statusErr != nil {
			return nil, statusErr
		}
		tasks, total, err = s.dal.ListCreatedTasks(ctx, sess.UserID, statuses, page, pageSize)
	}
	if err != nil {
		return nil, taskMappedError("获取任务列表失败", "TaskService.List", err)
	}
	list, err := s.buildTaskListItems(ctx, sess, tasks, scope)
	if err != nil {
		return nil, err
	}
	return &TaskListReply{
		Code:    0,
		Message: "获取任务列表成功",
		Data: TaskListData{
			Page:         page,
			PageSize:     pageSize,
			Total:        total,
			List:         list,
			DataSyncedAt: s.dataSyncedAt(ctx),
		},
	}, nil
}

// buildTaskListItems 批量装配任务列表行（避免逐任务 N+1 判定）。
func (s *TaskService) buildTaskListItems(ctx context.Context, sess *auth.Session, tasks []model.Task, scope string) ([]TaskListItem, error) {
	list := make([]TaskListItem, 0, len(tasks))
	if len(tasks) == 0 {
		return list, nil
	}
	taskIDs := make([]int64, 0, len(tasks))
	creatorIDs := make([]int64, 0, len(tasks))
	taskPtrs := make([]*model.Task, 0, len(tasks))
	for i := range tasks {
		taskID := int64(tasks[i].ID)
		taskIDs = append(taskIDs, taskID)
		creatorIDs = append(creatorIDs, tasks[i].CreatorID)
		taskPtrs = append(taskPtrs, &tasks[i])
	}
	itemRows, err := s.dal.ListItemsByTaskIDs(ctx, taskIDs)
	if err != nil {
		return nil, taskMappedError("获取任务列表失败", "TaskService.List.ListItems", err)
	}
	targetRows, err := s.dal.ListTargetsByTaskIDs(ctx, taskIDs)
	if err != nil {
		return nil, taskMappedError("获取任务列表失败", "TaskService.List.ListTargets", err)
	}
	creators, err := s.userBridge.GetUsersByIDs(ctx, creatorIDs)
	if err != nil {
		return nil, taskMappedError("获取任务列表失败", "TaskService.List.GetCreators", err)
	}
	itemsByTask := groupTaskItems(itemRows)
	targetsByTask := groupTaskTargets(targetRows)
	progressByTask := map[int64]*TaskProgress{}
	if scope == taskListScopeMine {
		progressByTask, err = s.judgeUserAcrossTasks(ctx, sess.UserID, taskPtrs, itemsByTask)
		if err != nil {
			return nil, taskMappedError("计算任务进度失败", "TaskService.List.Judge", err)
		}
	}
	targetInfoCache := newTaskTargetInfoCache()
	for i := range tasks {
		task := &tasks[i]
		taskID := int64(task.ID)
		creatorName := ""
		if brief, ok := creators[task.CreatorID]; ok {
			creatorName = brief.Name
		}
		targetInfos, infoErr := targetInfoCache.infos(ctx, s, targetsByTask[taskID])
		if infoErr != nil {
			return nil, taskMappedError("获取任务列表失败", "TaskService.List.TargetInfos", infoErr)
		}
		row := TaskListItem{
			TaskInfo:    taskInfoOf(task, creatorName, time.Now()),
			Expired:     task.IsExpired(time.Now()),
			ItemCount:   len(itemsByTask[taskID]),
			TargetCount: len(targetInfos),
			Targets:     targetInfos,
		}
		if scope == taskListScopeMine {
			row.MyProgress = progressByTask[taskID]
		}
		list = append(list, row)
	}
	return list, nil
}

// Detail GET /v1/core/task/detail：任务详情 + 我的进度。
func (s *TaskService) Detail(ctx context.Context, req *TaskDetailRequest) (*TaskDetailReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "任务 ID 不能为空")
	}
	task, err := s.dal.GetTask(ctx, req.ID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.Detail.GetTask", err)
	}
	if task == nil {
		return nil, kerrors.NotFound("任务不存在", "任务不存在")
	}
	targets, err := s.dal.ListTargets(ctx, req.ID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.Detail.ListTargets", err)
	}
	membership, err := s.resolveMembers(ctx, targets)
	if err != nil {
		return nil, taskMappedError("获取任务成员失败", "TaskService.Detail.ResolveMembers", err)
	}
	_, isTarget := membership.ByUser[sess.UserID]
	if !canViewTaskDetail(sess, task, isTarget) {
		return nil, kerrors.Forbidden("权限不足", "无权查看该任务")
	}
	items, err := s.dal.ListItems(ctx, req.ID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.Detail.ListItems", err)
	}
	creatorName := ""
	if brief, briefErr := s.userBridge.GetUserBrief(ctx, task.CreatorID); briefErr == nil && brief != nil {
		creatorName = brief.Name
	} else if briefErr != nil {
		log.Warnf("task detail: 获取任务创建者失败 creatorID=%d err=%v", task.CreatorID, briefErr)
	}
	data := TaskDetailData{
		Task:           taskInfoOf(task, creatorName, time.Now()),
		Items:          taskItemInfos(items),
		Targets:        resolvedTargetInfos(membership),
		IsCreator:      task.CreatorID == sess.UserID,
		CanManage:      canManageTask(sess, task),
		CanManualCheck: isTaskStaff(sess),
		DataSyncedAt:   s.dataSyncedAt(ctx),
	}
	if isTarget {
		progress, progressErr := s.cachedUserProgress(ctx, task, items, sess.UserID)
		if progressErr != nil {
			return nil, taskMappedError("计算任务进度失败", "TaskService.Detail.Progress", progressErr)
		}
		data.MyProgress = progress
	}
	return &TaskDetailReply{Code: 0, Message: "获取任务详情成功", Data: data}, nil
}

// Badge GET /v1/core/task/badge：侧栏红点 = 别人布置给我且未完成的任务数（归档/自建不计）。
func (s *TaskService) Badge(ctx context.Context) (*TaskBadgeReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	org, err := s.userBridge.GetUserOrg(ctx, sess.UserID)
	if err != nil {
		return nil, taskMappedError("获取任务红点失败", "TaskService.Badge.GetUserOrg", err)
	}
	var classID, electiveClassID, teamID int64
	if org != nil {
		classID, electiveClassID, teamID = org.ClassID, org.ElectiveClassID, org.TeamID
	}
	tasks, err := s.dal.ListAllMemberTasks(ctx, sess.UserID, classID, electiveClassID, teamID, 200)
	if err != nil {
		return nil, taskMappedError("获取任务红点失败", "TaskService.Badge.ListTasks", err)
	}
	count := int64(0)
	if len(tasks) > 0 {
		taskPtrs := make([]*model.Task, 0, len(tasks))
		taskIDs := make([]int64, 0, len(tasks))
		for i := range tasks {
			taskPtrs = append(taskPtrs, &tasks[i])
			taskIDs = append(taskIDs, int64(tasks[i].ID))
		}
		itemRows, itemErr := s.dal.ListItemsByTaskIDs(ctx, taskIDs)
		if itemErr != nil {
			return nil, taskMappedError("获取任务红点失败", "TaskService.Badge.ListItems", itemErr)
		}
		progressByTask, judgeErr := s.judgeUserAcrossTasks(ctx, sess.UserID, taskPtrs, groupTaskItems(itemRows))
		if judgeErr != nil {
			return nil, taskMappedError("获取任务红点失败", "TaskService.Badge.Judge", judgeErr)
		}
		for _, task := range tasks {
			progress := progressByTask[int64(task.ID)]
			if progress == nil || !progress.Done {
				count++
			}
		}
	}
	return &TaskBadgeReply{Code: 0, Message: "获取任务红点成功", Data: TaskBadgeData{Count: count}}, nil
}

// ArchiveDetail GET /v1/core/task/archive/detail：归档任务快照（转班/离校后旧完成记录可查）。
func (s *TaskService) ArchiveDetail(ctx context.Context, req *TaskArchiveDetailRequest) (*TaskArchiveDetailReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "任务 ID 不能为空")
	}
	task, err := s.dal.GetTask(ctx, req.ID)
	if err != nil {
		return nil, taskMappedError("获取任务失败", "TaskService.ArchiveDetail.GetTask", err)
	}
	if task == nil {
		return nil, kerrors.NotFound("任务不存在", "任务不存在")
	}
	if !task.IsArchived() {
		return nil, kerrors.BadRequest("参数错误", "任务尚未归档")
	}
	snapshot, err := s.dal.GetSnapshot(ctx, req.ID)
	if err != nil {
		return nil, taskMappedError("获取归档快照失败", "TaskService.ArchiveDetail.GetSnapshot", err)
	}
	if snapshot == nil {
		if err := s.ensureSnapshot(ctx, req.ID); err != nil {
			return nil, taskMappedError("获取归档快照失败", "TaskService.ArchiveDetail.EnsureSnapshot", err)
		}
		snapshot, err = s.dal.GetSnapshot(ctx, req.ID)
		if err != nil || snapshot == nil {
			return nil, taskMappedError("获取归档快照失败", "TaskService.ArchiveDetail.ReloadSnapshot", err)
		}
	}
	payload, err := parseTaskSnapshot(snapshot.Payload)
	if err != nil {
		return nil, taskMappedError("解析归档快照失败", "TaskService.ArchiveDetail.ParseSnapshot", err)
	}
	creatorName := ""
	if brief, briefErr := s.userBridge.GetUserBrief(ctx, task.CreatorID); briefErr == nil && brief != nil {
		creatorName = brief.Name
	}
	archivedAt := int64(0)
	if task.ArchivedAt != nil {
		archivedAt = task.ArchivedAt.Unix()
	}
	data := TaskArchiveDetailData{
		Task:       taskInfoOf(task, creatorName, time.Now()),
		ArchivedAt: archivedAt,
	}
	if isTaskStaff(sess) {
		// 教师/助教/管理员：全量快照（含成员名单与完成记录）。
		data.Snapshot = payload
		return &TaskArchiveDetailReply{Code: 0, Message: "获取归档任务成功", Data: data}, nil
	}
	// 普通成员（含学生组长创建者、已转班/离校学生）：只看自己的完成记录 + 汇总，
	// 不看其他成员名单与学号（§17.2 学生看不到他人学号）。
	if task.CreatorID == sess.UserID {
		log.Warnf("task archive detail: 非管理角色创建者请求全量快照被裁剪 userID=%d taskID=%d", sess.UserID, task.ID)
	}
	var self *taskSnapshotMember
	for i := range payload.Members {
		if payload.Members[i].UserID == sess.UserID {
			self = &payload.Members[i]
			break
		}
	}
	if self == nil {
		return nil, kerrors.Forbidden("权限不足", "无权查看该归档任务")
	}
	data.Snapshot = &taskSnapshotMemberView{
		Version:    payload.Version,
		ArchivedAt: payload.ArchivedAt,
		Task:       payload.Task,
		Items:      payload.Items,
		Targets:    payload.Targets,
		Summary:    payload.Summary,
		Member:     self,
	}
	return &TaskArchiveDetailReply{Code: 0, Message: "获取归档任务成功", Data: data}, nil
}

// AdminList GET /v1/core/admin/task/list：后台全站任务列表（仅管理员）。
func (s *TaskService) AdminList(ctx context.Context, req *TaskAdminListRequest) (*TaskAdminListReply, error) {
	sess, err := requireTaskSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanAccessAdmin() {
		return nil, kerrors.Forbidden("权限不足", "仅管理员可查看后台任务列表")
	}
	if req == nil {
		req = &TaskAdminListRequest{}
	}
	statuses, err := normalizeTaskStatusFilter(req.Status, taskStatusFilterAll)
	if err != nil {
		return nil, err
	}
	page, pageSize := normalizeTaskPagination(req.Page, req.PageSize)
	tasks, total, err := s.dal.ListAdminTasks(ctx, statuses, req.Keyword, page, pageSize)
	if err != nil {
		return nil, taskMappedError("获取后台任务列表失败", "TaskService.AdminList", err)
	}
	list, err := s.buildTaskListItems(ctx, sess, tasks, taskListScopeCreated)
	if err != nil {
		return nil, err
	}
	return &TaskAdminListReply{
		Code:    0,
		Message: "获取后台任务列表成功",
		Data: TaskListData{
			Page:         page,
			PageSize:     pageSize,
			Total:        total,
			List:         list,
			DataSyncedAt: s.dataSyncedAt(ctx),
		},
	}, nil
}

// ---------------------------------------------------------------- 展示/分组/缓存小工具

// taskInfoOf 把模型转为对外任务信息。
func taskInfoOf(task *model.Task, creatorName string, now time.Time) TaskInfo {
	info := TaskInfo{
		ID:          int64(task.ID),
		Title:       task.Title,
		Description: task.Description,
		CreatorID:   task.CreatorID,
		CreatorName: creatorName,
		CreatorRole: task.CreatorRole,
		StartAt:     task.StartAt.Unix(),
		DueAt:       task.DueAt.Unix(),
		Status:      task.Status,
		ArchivedBy:  task.ArchivedBy,
		CreatedAt:   task.CreatedAt.Unix(),
		UpdatedAt:   task.UpdatedAt.Unix(),
	}
	if task.ArchivedAt != nil {
		info.ArchivedAt = task.ArchivedAt.Unix()
	}
	return info
}

// taskItemInfos 把 item 模型列表转为对外结构（含展示标题）。
func taskItemInfos(items []model.TaskItem) []TaskItemInfo {
	list := make([]TaskItemInfo, 0, len(items))
	for i := range items {
		item := &items[i]
		info := TaskItemInfo{
			ID:          int64(item.ID),
			ItemType:    item.ItemType,
			Sort:        item.Sort,
			Platform:    item.Platform,
			ProblemKey:  item.ProblemKey,
			ProblemName: item.ProblemName,
			ProblemURL:  item.ProblemURL,
			ManualTitle: item.ManualTitle,
			ManualDesc:  item.ManualDesc,
			Title:       taskItemDisplayTitle(item),
		}
		if item.TargetCount != nil {
			info.TargetCount = *item.TargetCount
		}
		list = append(list, info)
	}
	return list
}

// groupTaskItems 按 taskID 分组 item。
func groupTaskItems(rows []model.TaskItem) map[int64][]model.TaskItem {
	result := make(map[int64][]model.TaskItem)
	for i := range rows {
		result[rows[i].TaskID] = append(result[rows[i].TaskID], rows[i])
	}
	return result
}

// groupTaskTargets 按 taskID 分组对象。
func groupTaskTargets(rows []model.TaskTarget) map[int64][]model.TaskTarget {
	result := make(map[int64][]model.TaskTarget)
	for i := range rows {
		result[rows[i].TaskID] = append(result[rows[i].TaskID], rows[i])
	}
	return result
}

// taskTargetInfoCache 列表页对象名称缓存：同一班级/团队/用户只查一次。
type taskTargetInfoCache struct {
	classes map[int64]string
	teams   map[int64]string
	users   map[int64]string
}

func newTaskTargetInfoCache() *taskTargetInfoCache {
	return &taskTargetInfoCache{
		classes: make(map[int64]string),
		teams:   make(map[int64]string),
		users:   make(map[int64]string),
	}
}

func (c *taskTargetInfoCache) infos(ctx context.Context, s *TaskService, targets []model.TaskTarget) ([]TaskTargetInfo, error) {
	list := make([]TaskTargetInfo, 0, len(targets))
	for _, target := range targets {
		info := TaskTargetInfo{TargetType: target.TargetType, TargetID: target.TargetID}
		switch target.TargetType {
		case model.TaskTargetTypeClass:
			name, ok := c.classes[target.TargetID]
			if !ok {
				brief, err := s.userBridge.GetClassBrief(ctx, target.TargetID)
				if err != nil {
					return nil, err
				}
				if brief != nil {
					name = brief.Name
				}
				c.classes[target.TargetID] = name
			}
			info.TargetName = name
		case model.TaskTargetTypeTeam:
			name, ok := c.teams[target.TargetID]
			if !ok {
				brief, err := s.userBridge.GetTeamBrief(ctx, target.TargetID)
				if err != nil {
					return nil, err
				}
				if brief != nil {
					name = brief.Name
				}
				c.teams[target.TargetID] = name
			}
			info.TargetName = name
		case model.TaskTargetTypeUser:
			name, ok := c.users[target.TargetID]
			if !ok {
				orgs, err := s.userBridge.GetUserOrgs(ctx, []int64{target.TargetID})
				if err != nil {
					return nil, err
				}
				if org, exists := orgs[target.TargetID]; exists {
					name = org.Name
				}
				c.users[target.TargetID] = name
			}
			info.TargetName = name
		}
		list = append(list, info)
	}
	return list, nil
}

// taskDataSyncCache 是「数据同步至」的缓存载体。
type taskDataSyncCache struct {
	At int64
}

// dataSyncedAt 返回最近一次成功同步的 Unix 秒（任务页「数据同步至 xx」；60s 缓存）。
func (s *TaskService) dataSyncedAt(ctx context.Context) int64 {
	if s.rdb == nil {
		at, err := s.dal.DataSyncedAt(ctx)
		if err != nil || at.IsZero() {
			return 0
		}
		return at.Unix()
	}
	cached, _, err := data2.GetCacheDalWithTTL[taskDataSyncCache](ctx, s.rdb, "task:datasync:v1", taskCacheTTL, func(data *taskDataSyncCache) error {
		at, syncErr := s.dal.DataSyncedAt(ctx)
		if syncErr != nil {
			return syncErr
		}
		if !at.IsZero() {
			data.At = at.Unix()
		}
		return nil
	})
	if err != nil {
		log.Warnf("task: 获取数据同步时间失败（降级为 0）: %v", err)
		return 0
	}
	if cached == nil {
		return 0
	}
	return cached.At
}

// requireTaskSession 读取登录会话（全局中间件已强制登录，这里兜底单测直接调用）。
func requireTaskSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// taskConflict 409 业务冲突。
func taskConflict(reason, message string) error {
	return kerrors.Conflict(reason, message)
}

// taskMappedError 把内部错误映射为对外安全错误：4xx 原样返回，其余只记日志并返回通用 500。
func taskMappedError(reason, operation string, err error) error {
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
