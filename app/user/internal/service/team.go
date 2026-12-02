package service

import (
	"context"
	stderrors "errors"

	"cwxu-algo/api/user/v1/group"
	"cwxu-algo/app/user/internal/data/model"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

type TeamCreateRequest struct {
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Describe string `json:"describe"`
}

type TeamDetailRequest struct {
	GroupId int64 `json:"groupId" form:"groupId"`
}

type TeamUpdateRequest struct {
	Id       int64  `json:"id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Describe string `json:"describe"`
}

type TeamInviteRequest struct {
	InviteeId int64 `json:"inviteeId"`
}

type TeamRemoveMemberRequest struct {
	UserId int64 `json:"userId"`
}

type TeamTransferOwnerRequest struct {
	UserId int64 `json:"userId"`
}

type TeamRespondInviteRequest struct {
	InviteId uint `json:"inviteId"`
	Accept   bool `json:"accept"`
}

type TeamSuccessReply struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type TeamCreateReply struct {
	Success  bool   `json:"success"`
	Message  string `json:"message"`
	Id       int64  `json:"id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Describe string `json:"describe"`
	OwnerId  int64  `json:"ownerId"`
}

type TeamDetailReply struct {
	Success  bool          `json:"success"`
	Id       int64         `json:"id"`
	Name     string        `json:"name"`
	Avatar   string        `json:"avatar"`
	Describe string        `json:"describe"`
	OwnerId  int64         `json:"ownerId"`
	Users    []*group.User `json:"users"`
}

type TeamInviteReply struct {
	Success  bool   `json:"success"`
	Message  string `json:"message"`
	InviteId uint   `json:"inviteId"`
}

type TeamInviteItem struct {
	Id          uint   `json:"id"`
	GroupId     int64  `json:"groupId"`
	GroupName   string `json:"groupName"`
	GroupAvatar string `json:"groupAvatar"`
	InviterId   int64  `json:"inviterId"`
	InviterName string `json:"inviterName"`
	Status      string `json:"status"`
	CreatedAt   int64  `json:"createdAt"`
}

type TeamInviteListReply struct {
	Success bool              `json:"success"`
	List    []*TeamInviteItem `json:"list"`
}

// teamOperationError 统一把团队相关 DAL 错误转换成对外安全响应（SEC-17）。
//
//   - 已是 kratos 4xx 语义错误（BadRequest/Forbidden/NotFound/Unauthorized 等）时原样返回，
//     避免把可读的客户端错误吞成 500；
//   - 其余错误可能夹带 DB 原文或内部细节：只写内部日志，对外返回通用中文提示，
//     绝不把 err.Error() 写进 HTTP 响应体。
func teamOperationError(operation string, err error) error {
	if err == nil {
		return nil
	}
	log.Errorf("GroupService.%s failed: %v", operation, err)
	var kerr *errors.Error
	if stderrors.As(err, &kerr) && kerr.Code >= 400 && kerr.Code < 500 {
		return err
	}
	return errors.InternalServer("内部错误", "操作失败，请稍后重试")
}

func groupName(m *model.Group) string {
	if m == nil || m.Name == nil {
		return ""
	}
	return *m.Name
}

func (g *GroupService) TeamDetail(ctx context.Context, req *TeamDetailRequest) (*TeamDetailReply, error) {
	if req.GroupId == 0 {
		return &TeamDetailReply{
			Success:  true,
			Id:       0,
			Name:     "无团队",
			Describe: "当前用户暂未加入团队",
			Users:    []*group.User{},
		}, nil
	}
	groupModel, users, err := g.groupUseCase.GetWithUsers(ctx, req.GroupId)
	if err != nil {
		return nil, teamOperationError("TeamDetail", err)
	}
	reply := &TeamDetailReply{
		Success:  true,
		Id:       int64(groupModel.ID),
		Name:     groupName(groupModel),
		Avatar:   groupModel.Avatar,
		Describe: groupModel.Describe,
		OwnerId:  groupModel.OwnerId,
		Users:    make([]*group.User, 0, len(users)),
	}
	for _, u := range users {
		reply.Users = append(reply.Users, &group.User{
			UserId:   uint64(u.ID),
			Username: u.Username,
			Name:     u.Name,
			GroupId:  u.GroupId,
			Avatar:   u.Avatar,
		})
	}
	return reply, nil
}

func (g *GroupService) CreateTeam(ctx context.Context, req *TeamCreateRequest) (*TeamCreateReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errors.BadRequest("参数错误", "团队名称不能为空")
	}
	created, err := g.groupDal.CreateTeamForUser(ctx, sess.UserID, req.Name, req.Avatar, req.Describe)
	if err != nil {
		return nil, teamOperationError("CreateTeam", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.create", "team", int64(created.ID), map[string]any{
		"name":      req.Name,
		"hasAvatar": req.Avatar != "",
	})
	return &TeamCreateReply{
		Success:  true,
		Message:  "团队创建成功",
		Id:       int64(created.ID),
		Name:     groupName(created),
		Avatar:   created.Avatar,
		Describe: created.Describe,
		OwnerId:  created.OwnerId,
	}, nil
}

func (g *GroupService) UpdateTeam(ctx context.Context, req *TeamUpdateRequest) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.Id == 0 {
		return nil, errors.BadRequest("参数错误", "团队ID不能为空")
	}
	if req.Name == "" {
		return nil, errors.BadRequest("参数错误", "团队名称不能为空")
	}
	if err := g.groupDal.UpdateTeam(ctx, sess.UserID, req.Id, sess.IsAdmin(), req.Name, req.Avatar, req.Describe); err != nil {
		return nil, teamOperationError("UpdateTeam", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.update", "team", req.Id, map[string]any{
		"name":      req.Name,
		"hasAvatar": req.Avatar != "",
	})
	return &TeamSuccessReply{Success: true, Message: "团队资料已更新"}, nil
}

func (g *GroupService) InviteTeamMember(ctx context.Context, req *TeamInviteRequest) (*TeamInviteReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.InviteeId == 0 {
		return nil, errors.BadRequest("参数错误", "请选择邀请用户")
	}
	invite, err := g.groupDal.InviteUser(ctx, sess.UserID, req.InviteeId)
	if err != nil {
		return nil, teamOperationError("InviteTeamMember", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.invite", "user", req.InviteeId, map[string]any{
		"inviteId": invite.ID,
	})
	return &TeamInviteReply{Success: true, Message: "邀请已发送", InviteId: invite.ID}, nil
}

func (g *GroupService) RemoveTeamMember(ctx context.Context, req *TeamRemoveMemberRequest) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.UserId == 0 {
		return nil, errors.BadRequest("参数错误", "成员ID不能为空")
	}
	if err := g.groupDal.RemoveTeamMember(ctx, sess.UserID, req.UserId); err != nil {
		return nil, teamOperationError("RemoveTeamMember", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.remove_member", "user", req.UserId, nil)
	return &TeamSuccessReply{Success: true, Message: "成员已移出团队"}, nil
}

func (g *GroupService) TransferTeamOwner(ctx context.Context, req *TeamTransferOwnerRequest) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.UserId == 0 {
		return nil, errors.BadRequest("参数错误", "新队长ID不能为空")
	}
	if err := g.groupDal.TransferTeamOwner(ctx, sess.UserID, req.UserId); err != nil {
		return nil, teamOperationError("TransferTeamOwner", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.transfer_owner", "user", req.UserId, nil)
	return &TeamSuccessReply{Success: true, Message: "队长已转移"}, nil
}

func (g *GroupService) LeaveTeam(ctx context.Context) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := g.groupDal.LeaveTeam(ctx, sess.UserID); err != nil {
		return nil, teamOperationError("LeaveTeam", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.leave", "user", sess.UserID, nil)
	return &TeamSuccessReply{Success: true, Message: "已退出团队"}, nil
}

func (g *GroupService) DisbandTeam(ctx context.Context) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := g.groupDal.DisbandTeam(ctx, sess.UserID); err != nil {
		return nil, teamOperationError("DisbandTeam", err)
	}
	recordUserOperation(ctx, g.groupDal, "team.disband", "user", sess.UserID, nil)
	return &TeamSuccessReply{Success: true, Message: "团队已解散"}, nil
}

func (g *GroupService) ListTeamInvites(ctx context.Context) (*TeamInviteListReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := g.groupDal.ListPendingInvites(ctx, sess.UserID)
	if err != nil {
		return nil, teamOperationError("ListTeamInvites", err)
	}
	reply := &TeamInviteListReply{Success: true, List: make([]*TeamInviteItem, 0, len(rows))}
	for _, row := range rows {
		reply.List = append(reply.List, &TeamInviteItem{
			Id:          row.ID,
			GroupId:     row.GroupId,
			GroupName:   row.GroupName,
			GroupAvatar: row.GroupAvatar,
			InviterId:   row.InviterId,
			InviterName: row.InviterName,
			Status:      row.Status,
			CreatedAt:   row.CreatedAt,
		})
	}
	return reply, nil
}

func (g *GroupService) RespondTeamInvite(ctx context.Context, req *TeamRespondInviteRequest) (*TeamSuccessReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.InviteId == 0 {
		return nil, errors.BadRequest("参数错误", "邀请ID不能为空")
	}
	if err := g.groupDal.RespondInvite(ctx, sess.UserID, req.InviteId, req.Accept); err != nil {
		return nil, teamOperationError("RespondTeamInvite", err)
	}
	if req.Accept {
		return &TeamSuccessReply{Success: true, Message: "已加入团队"}, nil
	}
	return &TeamSuccessReply{Success: true, Message: "已拒绝邀请"}, nil
}
