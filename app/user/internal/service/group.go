package service

import (
	"context"
	"cwxu-algo/api/user/v1/group"
	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/user/internal/biz"
	"cwxu-algo/app/user/internal/data/dal"
	dalModel "cwxu-algo/app/user/internal/data/model"
	"strconv"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

// maxGroupListSize 分组列表单页上限（API-05）。
const maxGroupListSize = 100

// normalizeGroupListSize 把分组列表单页大小收敛到 [1, maxGroupListSize]；
// 非正数回落到默认 10，超限按上限截断。
func normalizeGroupListSize(size int64) int64 {
	if size < 1 {
		return 10
	}
	if size > maxGroupListSize {
		return maxGroupListSize
	}
	return size
}

type GroupService struct {
	group.UnimplementedGroupServer
	// coreBridge 由 core_data 模块注入，进程内直调，替代旧的 coreDataRPC。
	coreBridge   contracts.CoreBridge
	groupUseCase *biz.GroupUseCase
	groupDal     *dal.GroupDal
}

// requireSession 从请求上下文取当前登录会话。
// 全局 SessionAuthMiddleware 已强制登录，这里兜底处理上下文缺失（直接调用 service 的单测等）。
func requireSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, errors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// internalError 只把通用中文提示返回给前端，DB/内部原始错误仅写入内部日志（SEC-17）。
func internalError(reason, operation string, cause error) error {
	log.Errorf("%s failed: %v", operation, cause)
	return errors.InternalServer(reason, "服务器内部错误，请稍后重试")
}

func (g *GroupService) Create(ctx context.Context, request *group.CreateRequest) (*group.CreateReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	// 分组管理归教练/管理员（强类型能力方法，禁止风马牛不相及的数字比较）。
	if !sess.CanManageGroup() {
		return nil, errors.Forbidden("权限不足", "需要教练或管理员权限操作")
	}
	if request.Name == "" {
		return nil, errors.BadRequest("参数错误", "组名称不能为空")
	}
	id, err := g.groupUseCase.Create(ctx, request.Name, request.Describe)
	if err != nil {
		return nil, internalError("创建失败", "GroupService.Create", err)
	}
	recordUserOperation(ctx, g.groupDal, "group.create", "group", id, map[string]any{
		"name": request.Name,
	})
	return &group.CreateReply{
		Id:      id,
		Message: "创建成功",
	}, nil
}

func (g *GroupService) Delete(ctx context.Context, request *group.DeleteRequest) (*group.DeleteReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanManageGroup() {
		return nil, errors.Forbidden("权限不足", "需要教练或管理员权限操作")
	}
	if request.Id == 0 {
		return nil, errors.BadRequest("参数错误", "组ID不能为空")
	}
	err = g.groupUseCase.Delete(ctx, request.Id)
	if err != nil {
		return nil, internalError("删除失败", "GroupService.Delete", err)
	}
	recordUserOperation(ctx, g.groupDal, "group.delete", "group", request.Id, nil)
	return &group.DeleteReply{Success: true}, nil
}

func (g *GroupService) Get(ctx context.Context, request *group.GetRequest) (*group.GetReply, error) {
	groupModel, users, err := g.groupUseCase.GetWithUsers(ctx, request.Id)
	if err != nil {
		return nil, internalError("查询失败", "GroupService.Get", err)
	}

	name := ""
	if groupModel.Name != nil {
		name = *groupModel.Name
	}

	reply := &group.GetReply{
		Id:       int64(groupModel.ID),
		Name:     name,
		Describe: groupModel.Describe,
		Users:    make([]*group.User, 0),
	}

	if len(users) > 0 {
		userIds := make([]int64, 0, len(users))
		for _, u := range users {
			userIds = append(userIds, int64(u.ID))
		}

		var timeMap map[int64]int64
		if g.coreBridge != nil {
			timeMap, err = g.coreBridge.GetLastSubmitTimes(ctx, userIds)
			if err != nil {
				log.Errorf("GroupService.Get: get last submit times failed: %v", err)
			}
		}
		for _, u := range users {
			lastSubmit := ""
			if t, ok := timeMap[int64(u.ID)]; ok {
				lastSubmit = strconv.Itoa(int(t))
			}
			reply.Users = append(reply.Users, &group.User{
				UserId:     uint64(u.ID),
				Username:   u.Username,
				Name:       u.Name,
				GroupId:    u.GroupId,
				Avatar:     u.Avatar,
				LastSubmit: lastSubmit,
			})
		}
	}

	return reply, nil
}

func (g *GroupService) List(ctx context.Context, request *group.ListRequest) (*group.ListReply, error) {
	page := request.Page
	if page < 1 {
		page = 1
	}
	// API-05：分组列表 size 上限 100，超限按 100 处理，避免一次拉全表。
	size := normalizeGroupListSize(request.Size)
	list, total, err := g.groupUseCase.List(ctx, page, size)
	if err != nil {
		return nil, internalError("查询失败", "GroupService.List", err)
	}
	reply := &group.ListReply{List: make([]*group.GetReply, 0), Total: total}
	for _, g := range list {
		name := ""
		if g.Name != nil {
			name = *g.Name
		}
		reply.List = append(reply.List, &group.GetReply{
			Id:       int64(g.ID),
			Name:     name,
			Describe: g.Describe,
			Users:    groupUsers(g.Users),
		})
	}
	return reply, nil
}

func groupUsers(users []dalModel.User) []*group.User {
	result := make([]*group.User, 0, len(users))
	for _, u := range users {
		result = append(result, &group.User{
			UserId:   uint64(u.ID),
			Username: u.Username,
			Name:     u.Name,
			GroupId:  u.GroupId,
			Avatar:   u.Avatar,
		})
	}
	return result
}

func (g *GroupService) Update(ctx context.Context, request *group.UpdateRequest) (*group.UpdateReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanManageGroup() {
		return nil, errors.Forbidden("权限不足", "需要教练或管理员权限操作")
	}
	if request.Id == 0 {
		return nil, errors.BadRequest("参数错误", "组ID不能为空")
	}
	if request.Name == "" && request.Describe == "" {
		return nil, errors.BadRequest("参数错误", "至少更新一个字段")
	}
	err = g.groupUseCase.Update(ctx, request.Id, request.Name, request.Describe)
	if err != nil {
		return nil, internalError("更新失败", "GroupService.Update", err)
	}
	recordUserOperation(ctx, g.groupDal, "group.update", "group", request.Id, map[string]any{
		"name": request.Name,
	})
	return &group.UpdateReply{Success: true}, nil
}

func NewGroupService(coreBridge contracts.CoreBridge, groupUseCase *biz.GroupUseCase, groupDal *dal.GroupDal) *GroupService {
	return &GroupService{
		coreBridge:   coreBridge,
		groupUseCase: groupUseCase,
		groupDal:     groupDal,
	}
}
