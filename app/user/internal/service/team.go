package service

// 二期团队服务（spec §7 / §13.1；迁移 0008）。
//
// 模型要点：
//   - 入队只有申请制：学生申请 → 组长审批（无邀请、无黑名单，被拒/被移出可再申请）；
//   - 一人同时只能进 1 个团队；含队长共 10 人；申请中不占名额，审批通过时在 teams 行锁内校验；
//   - 组长可改队名/简介/公告、审批、移出、转让、解散（二次确认输入队名）；组长必须先转让才能退出；
//   - 解散/移出/退出在同一事务内删除 team_members 行；解散额外取消该队全部 pending 申请
//     （不做软删，避免 user_id 唯一索引让被解散/被移出的同学无法加入新队）；
//   - 教师（role3）只读；管理员可看全部团队并强制解散/踢人（后台治理接口，供 B6 包装）。
//
// 并发安全：所有会改变成员集合的操作都先对 teams 行 SELECT ... FOR UPDATE，
// 审批通过再数成员数，保证并发双审批不会超过 10 人（DB 唯一索引兜底一人一队）。

import (
	"context"
	stderrors "errors"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// TeamService 团队服务（HTTP 手写 handler 直接调用）。
type TeamService struct {
	db         *gorm.DB
	dal        *dal.TeamDal
	coreBridge contracts.CoreBridge
}

// NewTeamService 构造团队服务。
// coreBridge 用于团队统计（成员生涯/本周 AC），由 core_data 模块注入；为 nil 时统计降级为 0。
func NewTeamService(d *data.Data, coreBridge contracts.CoreBridge) *TeamService {
	return &TeamService{db: d.DB, dal: dal.NewTeamDal(d), coreBridge: coreBridge}
}

// ---------------------------------------------------------------- DTO

// TeamListRequest GET /v1/user/team/list 查询参数。
type TeamListRequest struct {
	Keyword  string `json:"keyword" form:"keyword"`
	Sort     string `json:"sort" form:"sort"`
	Page     int64  `json:"page" form:"page"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
}

// TeamListItem 团队列表行。
type TeamListItem struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Intro      string `json:"intro"`
	LeaderID   int64  `json:"leaderId"`
	LeaderName string `json:"leaderName"`
	Members    int64  `json:"members"`
	MyStatus   string `json:"myStatus"`
	CreatedAt  int64  `json:"createdAt"`
}

// TeamListReply GET /v1/user/team/list 响应。
type TeamListReply struct {
	Code     int64          `json:"code"`
	Message  string         `json:"message"`
	Page     int64          `json:"page"`
	PageSize int64          `json:"pageSize"`
	Total    int64          `json:"total"`
	List     []TeamListItem `json:"list"`
}

// TeamDetailRequest GET /v1/user/team/detail 查询参数。
type TeamDetailRequest struct {
	ID int64 `json:"id" form:"id"`
}

// TeamInfo 团队基础信息。
type TeamInfo struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Intro        string `json:"intro"`
	Announcement string `json:"announcement"`
	LeaderID     int64  `json:"leaderId"`
	LeaderName   string `json:"leaderName"`
	Status       string `json:"status"`
	Members      int64  `json:"members"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
}

// TeamMemberItem 团队成员行（含成员生涯/本周 AC，供队内排行直接渲染）。
type TeamMemberItem struct {
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
	Role     string `json:"role"`
	JoinedAt int64  `json:"joinedAt"`
	TotalAC  int64  `json:"totalAc"`
	WeekAC   int64  `json:"weekAc"`
}

// TeamStats 团队统计（spec §7.2：本周 AC 合计 / 人均 AC / 本周活跃人数 / 成员生涯 AC 合计）。
// AvgAC = TotalAC / 成员数（向下取整）。
type TeamStats struct {
	WeekAC        int64 `json:"weekAc"`
	AvgAC         int64 `json:"avgAc"`
	ActiveMembers int64 `json:"activeMembers"`
	TotalAC       int64 `json:"totalAc"`
	Members       int64 `json:"members"`
}

// TeamApplicationItem 申请行（我的申请 / 组长待审批共用）。
type TeamApplicationItem struct {
	ID                int64  `json:"id"`
	TeamID            int64  `json:"teamId"`
	TeamName          string `json:"teamName"`
	UserID            int64  `json:"userId"`
	UserName          string `json:"userName"`
	Reason            string `json:"reason"`
	Status            string `json:"status"`
	ViewedByApplicant bool   `json:"viewedByApplicant"`
	Unread            bool   `json:"unread"`
	CreatedAt         int64  `json:"createdAt"`
	ReviewedAt        int64  `json:"reviewedAt"`
}

// TeamDetailReply GET /v1/user/team/detail 响应。
type TeamDetailReply struct {
	Code                int64                 `json:"code"`
	Message             string                `json:"message"`
	Team                TeamInfo              `json:"team"`
	Members             []TeamMemberItem      `json:"members"`
	Stats               TeamStats             `json:"stats"`
	MyStatus            string                `json:"myStatus"`
	MyApplication       *TeamApplicationItem  `json:"myApplication"`
	PendingApplications []TeamApplicationItem `json:"pendingApplications"`
	PendingCount        int64                 `json:"pendingCount"`
}

// TeamCreateRequest POST /v1/user/team/create 请求体。
type TeamCreateRequest struct {
	Name  string `json:"name"`
	Intro string `json:"intro"`
}

// TeamCreateReply POST /v1/user/team/create 响应。
type TeamCreateReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	TeamID  int64  `json:"teamId"`
	Name    string `json:"name"`
}

// TeamApplyRequest POST /v1/user/team/apply 请求体。
type TeamApplyRequest struct {
	TeamID int64  `json:"teamId"`
	Reason string `json:"reason"`
}

// TeamReviewRequest POST /v1/user/team/apply/review 请求体。
type TeamReviewRequest struct {
	ApplicationID int64 `json:"applicationId"`
	Approve       bool  `json:"approve"`
}

// TeamReviewReply 审批响应。
type TeamReviewReply struct {
	Code          int64  `json:"code"`
	Message       string `json:"message"`
	ApplicationID int64  `json:"applicationId"`
	Status        string `json:"status"`
}

// TeamMemberRemoveRequest POST /v1/user/team/member/remove 请求体（组长移出）。
type TeamMemberRemoveRequest struct {
	TeamID int64 `json:"teamId"`
	UserID int64 `json:"userId"`
}

// TeamLeaveRequest POST /v1/user/team/leave 请求体。
type TeamLeaveRequest struct {
	TeamID int64 `json:"teamId"`
}

// TeamTransferRequest POST /v1/user/team/owner/transfer 请求体。
type TeamTransferRequest struct {
	TeamID int64 `json:"teamId"`
	UserID int64 `json:"userId"`
}

// TeamDisbandRequest POST /v1/user/team/disband 请求体（二次确认输入队名）。
type TeamDisbandRequest struct {
	TeamID      int64  `json:"teamId"`
	ConfirmName string `json:"confirmName"`
}

// TeamUpdateRequest POST /v1/user/team/update 请求体（指针字段区分「未传」与「传空」）。
type TeamUpdateRequest struct {
	TeamID       int64   `json:"teamId"`
	Name         *string `json:"name"`
	Intro        *string `json:"intro"`
	Announcement *string `json:"announcement"`
}

// TeamActionReply 团队写操作通用响应。
type TeamActionReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// TeamMyReply GET /v1/user/team/my 响应：我的团队 + 我的申请状态 + 组长待审批数。
type TeamMyReply struct {
	Code               int64                 `json:"code"`
	Message            string                `json:"message"`
	Team               *TeamInfo             `json:"team"`
	MyRole             string                `json:"myRole"`
	Stats              TeamStats             `json:"stats"`
	Applications       []TeamApplicationItem `json:"applications"`
	PendingReviewCount int64                 `json:"pendingReviewCount"`
	UnreadResults      int64                 `json:"unreadResults"`
}

// TeamApplicationsRequest GET /v1/user/team/applications 查询参数。
type TeamApplicationsRequest struct {
	Page     int64 `json:"page" form:"page"`
	PageSize int64 `json:"pageSize" form:"pageSize"`
}

// TeamApplicationsReply GET /v1/user/team/applications 响应。
type TeamApplicationsReply struct {
	Code        int64                 `json:"code"`
	Message     string                `json:"message"`
	Page        int64                 `json:"page"`
	PageSize    int64                 `json:"pageSize"`
	Total       int64                 `json:"total"`
	UnreadCount int64                 `json:"unreadCount"`
	List        []TeamApplicationItem `json:"list"`
}

// TeamApplicationsViewedRequest POST /v1/user/team/applications/viewed 请求体。
// ApplicationIDs 为空表示清空本人全部未读结果。
type TeamApplicationsViewedRequest struct {
	ApplicationIDs []int64 `json:"applicationIds"`
}

// TeamApplicationsViewedReply 清红点响应。
type TeamApplicationsViewedReply struct {
	Code        int64  `json:"code"`
	Message     string `json:"message"`
	Updated     int64  `json:"updated"`
	UnreadCount int64  `json:"unreadCount"`
}

// TeamOfUserRequest GET /v1/user/team/of-user 查询参数。
type TeamOfUserRequest struct {
	UserID int64 `json:"userId" form:"userId"`
}

// TeamOfUserInfo 用户当前团队只读信息（隐私：只返回 id/name，不返回成员、学号、申请等）。
type TeamOfUserInfo struct {
	TeamID   int64  `json:"teamId"`
	TeamName string `json:"teamName"`
}

// TeamOfUserReply GET /v1/user/team/of-user 响应；未加入团队时 team=null。
type TeamOfUserReply struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Team    *TeamOfUserInfo `json:"team"`
}

// TeamBadgeReply GET /v1/user/team/badge 响应（红点口径见 spec §11.3）。
type TeamBadgeReply struct {
	Code          int64  `json:"code"`
	Message       string `json:"message"`
	Count         int64  `json:"count"`
	PendingReview int64  `json:"pendingReview"`
	UnreadResults int64  `json:"unreadResults"`
}

// AdminTeamListRequest GET /v1/user/admin/team/list 查询参数。
type AdminTeamListRequest struct {
	Keyword  string `json:"keyword" form:"keyword"`
	Status   string `json:"status" form:"status"`
	Page     int64  `json:"page" form:"page"`
	PageSize int64  `json:"pageSize" form:"pageSize"`
}

// AdminTeamItem 后台团队列表行（含解散状态，供 B6 治理页）。
type AdminTeamItem struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Intro      string `json:"intro"`
	LeaderID   int64  `json:"leaderId"`
	LeaderName string `json:"leaderName"`
	Members    int64  `json:"members"`
	Status     string `json:"status"`
	CreatedAt  int64  `json:"createdAt"`
}

// AdminTeamListReply GET /v1/user/admin/team/list 响应。
type AdminTeamListReply struct {
	Code     int64           `json:"code"`
	Message  string          `json:"message"`
	Page     int64           `json:"page"`
	PageSize int64           `json:"pageSize"`
	Total    int64           `json:"total"`
	List     []AdminTeamItem `json:"list"`
}

// AdminTeamDisbandRequest POST /v1/user/admin/team/disband 请求体（管理员强制解散）。
type AdminTeamDisbandRequest struct {
	TeamID      int64  `json:"teamId"`
	ConfirmName string `json:"confirmName"`
}

// AdminTeamMemberRemoveRequest POST /v1/user/admin/team/member/remove 请求体（管理员踢人）。
type AdminTeamMemberRemoveRequest struct {
	TeamID int64 `json:"teamId"`
	UserID int64 `json:"userId"`
}

// ---------------------------------------------------------------- 读接口

// List GET /v1/user/team/list：全站 active 团队列表（搜索/分页/排序）。
func (s *TeamService) List(ctx context.Context, req *TeamListRequest) (*TeamListReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &TeamListRequest{}
	}
	sort, err := normalizeTeamListSort(req.Sort)
	if err != nil {
		return nil, err
	}
	page, pageSize := normalizeTeamPagination(req.Page, req.PageSize)
	rows, total, err := s.dal.ListTeams(ctx, dal.TeamListFilter{
		Keyword:  req.Keyword,
		Status:   model.TeamStatusActive,
		Sort:     sort,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, teamInternal("获取团队列表失败", "TeamService.List", err)
	}
	myMembership, err := s.dal.GetMembershipByUser(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取团队列表失败", "TeamService.List.GetMembership", err)
	}
	pendingTeams, err := s.dal.PendingTeamIDs(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取团队列表失败", "TeamService.List.PendingTeamIDs", err)
	}
	list := make([]TeamListItem, 0, len(rows))
	for _, row := range rows {
		isMember := myMembership != nil && myMembership.TeamID == row.ID
		_, hasPending := pendingTeams[row.ID]
		list = append(list, TeamListItem{
			ID:         row.ID,
			Name:       row.Name,
			Intro:      row.Intro,
			LeaderID:   row.LeaderID,
			LeaderName: row.LeaderName,
			Members:    row.Members,
			MyStatus:   resolveTeamMyStatus(isMember, isMember && row.LeaderID == sess.UserID, hasPending),
			CreatedAt:  row.CreatedAt.Unix(),
		})
	}
	return &TeamListReply{
		Code:     0,
		Message:  "获取团队列表成功",
		Page:     page,
		PageSize: pageSize,
		Total:    total,
		List:     list,
	}, nil
}

// Detail GET /v1/user/team/detail：团队详情（成员/统计/公告/我的申请状态；组长额外返回待审批列表）。
func (s *TeamService) Detail(ctx context.Context, req *TeamDetailRequest) (*TeamDetailReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.ID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	team, err := s.dal.GetTeam(ctx, req.ID)
	if err != nil {
		return nil, teamInternal("获取团队详情失败", "TeamService.Detail.GetTeam", err)
	}
	if team == nil {
		return nil, kerrors.NotFound("团队不存在", "团队不存在或已删除")
	}
	memberRows, err := s.dal.ListMemberRows(ctx, int64(team.ID))
	if err != nil {
		return nil, teamInternal("获取团队详情失败", "TeamService.Detail.ListMembers", err)
	}
	stats, members := s.buildMembersAndStats(ctx, memberRows)
	myMembership, err := s.dal.GetMembershipByUser(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取团队详情失败", "TeamService.Detail.GetMembership", err)
	}
	isMember := myMembership != nil && myMembership.TeamID == int64(team.ID)
	var myApplication *TeamApplicationItem
	if !isMember {
		latest, latestErr := s.dal.GetLatestApplication(ctx, sess.UserID, int64(team.ID))
		if latestErr != nil {
			return nil, teamInternal("获取团队详情失败", "TeamService.Detail.GetLatestApplication", latestErr)
		}
		myApplication = applicationItemFromRow(latest)
	}
	hasPending := myApplication != nil && myApplication.Status == model.TeamApplicationPending
	pendingApps := make([]TeamApplicationItem, 0)
	pendingCount := int64(0)
	if canViewPendingApplications(team, sess) {
		rows, listErr := s.dal.ListPendingByTeam(ctx, int64(team.ID), 50)
		if listErr != nil {
			return nil, teamInternal("获取团队详情失败", "TeamService.Detail.ListPending", listErr)
		}
		pendingApps = applicationItemsFromRows(rows)
		count, countErr := s.dal.CountPendingByTeam(ctx, int64(team.ID))
		if countErr != nil {
			return nil, teamInternal("获取团队详情失败", "TeamService.Detail.CountPending", countErr)
		}
		pendingCount = count
	}
	return &TeamDetailReply{
		Code:                0,
		Message:             "获取团队详情成功",
		Team:                s.buildTeamInfo(ctx, team),
		Members:             members,
		Stats:               stats,
		MyStatus:            resolveTeamMyStatus(isMember, isMember && team.LeaderID == sess.UserID, hasPending),
		MyApplication:       myApplication,
		PendingApplications: pendingApps,
		PendingCount:        pendingCount,
	}, nil
}

// My GET /v1/user/team/my：我的团队 + 我的申请状态（侧栏空间位/红点也用这里的计数）。
func (s *TeamService) My(ctx context.Context) (*TeamMyReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	reply := &TeamMyReply{
		Code:         0,
		Message:      "获取我的团队成功",
		Applications: make([]TeamApplicationItem, 0),
	}
	unread, err := s.dal.CountUnreadResults(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取我的团队失败", "TeamService.My.CountUnread", err)
	}
	reply.UnreadResults = unread

	rows, _, err := s.dal.ListByUser(ctx, sess.UserID, 1, teamMyApplicationsLimit)
	if err != nil {
		return nil, teamInternal("获取我的团队失败", "TeamService.My.ListApplications", err)
	}
	reply.Applications = applicationItemsFromRows(rows)

	membership, err := s.dal.GetMembershipByUser(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取我的团队失败", "TeamService.My.GetMembership", err)
	}
	if membership == nil {
		return reply, nil
	}
	team, err := s.dal.GetTeam(ctx, membership.TeamID)
	if err != nil {
		return nil, teamInternal("获取我的团队失败", "TeamService.My.GetTeam", err)
	}
	if team == nil {
		// 数据漂移（成员行指向不存在的团队）：按未加入团队返回，不阻断页面。
		log.Errorf("team my: 成员行指向不存在的团队 userID=%d teamID=%d", sess.UserID, membership.TeamID)
		return reply, nil
	}
	info := s.buildTeamInfo(ctx, team)
	reply.Team = &info
	reply.MyRole = membership.Role
	memberRows, err := s.dal.ListMemberRows(ctx, int64(team.ID))
	if err != nil {
		return nil, teamInternal("获取我的团队失败", "TeamService.My.ListMembers", err)
	}
	reply.Stats, _ = s.buildMembersAndStats(ctx, memberRows)
	if membership.Role == model.TeamMemberRoleLeader {
		count, countErr := s.dal.CountPendingByTeam(ctx, int64(team.ID))
		if countErr != nil {
			return nil, teamInternal("获取我的团队失败", "TeamService.My.CountPending", countErr)
		}
		reply.PendingReviewCount = count
	}
	return reply, nil
}

// Applications GET /v1/user/team/applications：我的申请列表（含已处理结果与未读数）。
func (s *TeamService) Applications(ctx context.Context, req *TeamApplicationsRequest) (*TeamApplicationsReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &TeamApplicationsRequest{}
	}
	page, pageSize := normalizeTeamPagination(req.Page, req.PageSize)
	rows, total, err := s.dal.ListByUser(ctx, sess.UserID, page, pageSize)
	if err != nil {
		return nil, teamInternal("获取申请列表失败", "TeamService.Applications.ListByUser", err)
	}
	unread, err := s.dal.CountUnreadResults(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取申请列表失败", "TeamService.Applications.CountUnread", err)
	}
	return &TeamApplicationsReply{
		Code:        0,
		Message:     "获取申请列表成功",
		Page:        page,
		PageSize:    pageSize,
		Total:       total,
		UnreadCount: unread,
		List:        applicationItemsFromRows(rows),
	}, nil
}

// MarkApplicationsViewed POST /v1/user/team/applications/viewed：清我的申请结果红点。
func (s *TeamService) MarkApplicationsViewed(ctx context.Context, req *TeamApplicationsViewedRequest) (*TeamApplicationsViewedReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &TeamApplicationsViewedRequest{}
	}
	for _, id := range req.ApplicationIDs {
		if id <= 0 {
			return nil, kerrors.BadRequest("参数错误", "applicationIds 含非法 ID")
		}
	}
	updated, err := s.dal.MarkResultsViewed(ctx, sess.UserID, req.ApplicationIDs)
	if err != nil {
		return nil, teamInternal("标记已读失败", "TeamService.MarkApplicationsViewed", err)
	}
	unread, err := s.dal.CountUnreadResults(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("标记已读失败", "TeamService.MarkApplicationsViewed.CountUnread", err)
	}
	return &TeamApplicationsViewedReply{
		Code:        0,
		Message:     "已标记为已读",
		Updated:     updated,
		UnreadCount: unread,
	}, nil
}

// OfUser GET /v1/user/team/of-user?userId=：他人主页/资料页展示「当前团队」只读映射（spec §7.5 / F6）。
// 仅返回 teamId/teamName（未加入时 team=null），不返回成员/学号等隐私字段；用户不存在返回 404。
func (s *TeamService) OfUser(ctx context.Context, req *TeamOfUserRequest) (*TeamOfUserReply, error) {
	if _, err := requireSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "userId 不能为空")
	}
	var user model.User
	err := s.db.WithContext(ctx).Select("id").Where("id = ?", req.UserID).First(&user).Error
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		return nil, kerrors.NotFound("用户不存在", "用户不存在")
	}
	if err != nil {
		return nil, teamInternal("获取用户团队失败", "TeamService.OfUser.user", err)
	}
	reply := &TeamOfUserReply{Code: 0, Message: "获取用户团队成功"}
	membership, err := s.dal.GetMembershipByUser(ctx, req.UserID)
	if err != nil {
		return nil, teamInternal("获取用户团队失败", "TeamService.OfUser.membership", err)
	}
	if membership == nil {
		return reply, nil
	}
	team, err := s.dal.GetTeam(ctx, membership.TeamID)
	if err != nil {
		return nil, teamInternal("获取用户团队失败", "TeamService.OfUser.team", err)
	}
	if team == nil {
		// 数据漂移（成员行指向不存在的团队）：按未加入团队返回，不阻断他人主页。
		log.Errorf("team of-user: 成员行指向不存在的团队 userID=%d teamID=%d", req.UserID, membership.TeamID)
		return reply, nil
	}
	if team.Status != model.TeamStatusActive {
		return reply, nil
	}
	reply.Team = &TeamOfUserInfo{TeamID: int64(team.ID), TeamName: team.Name}
	return reply, nil
}

// Badge GET /v1/user/team/badge：侧栏团队红点。
// 组长 = 待审批申请数；其余人 = 我的申请已处理且未读数（spec §11.3）。
func (s *TeamService) Badge(ctx context.Context) (*TeamBadgeReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	unread, err := s.dal.CountUnreadResults(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取团队红点失败", "TeamService.Badge.CountUnread", err)
	}
	reply := &TeamBadgeReply{Code: 0, Message: "获取团队红点成功", UnreadResults: unread}
	membership, err := s.dal.GetMembershipByUser(ctx, sess.UserID)
	if err != nil {
		return nil, teamInternal("获取团队红点失败", "TeamService.Badge.GetMembership", err)
	}
	isLeader := membership != nil && membership.Role == model.TeamMemberRoleLeader
	if isLeader {
		pending, pendingErr := s.dal.CountPendingByTeam(ctx, membership.TeamID)
		if pendingErr != nil {
			return nil, teamInternal("获取团队红点失败", "TeamService.Badge.CountPending", pendingErr)
		}
		reply.PendingReview = pending
	}
	reply.Count = teamBadgeCount(isLeader, reply.PendingReview, reply.UnreadResults)
	return reply, nil
}

// ---------------------------------------------------------------- 写接口

// Create POST /v1/user/team/create：建队并自动成为组长。
func (s *TeamService) Create(ctx context.Context, req *TeamCreateRequest) (*TeamCreateReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, kerrors.BadRequest("参数错误", "请求不能为空")
	}
	name, err := validateTeamName(req.Name)
	if err != nil {
		return nil, err
	}
	intro, err := validateTeamIntro(req.Intro)
	if err != nil {
		return nil, err
	}
	if err := s.ensureNotInTeam(ctx, sess.UserID); err != nil {
		return nil, err
	}
	taken, err := s.dal.NameTaken(ctx, name, 0)
	if err != nil {
		return nil, teamInternal("创建团队失败", "TeamService.Create.NameTaken", err)
	}
	if taken {
		return nil, teamConflict("团队名称已存在", "团队名称已被使用，请换一个")
	}
	now := time.Now()
	team := &model.Team{
		Name:      name,
		Intro:     intro,
		LeaderID:  sess.UserID,
		Status:    model.TeamStatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if createErr := tx.Create(team).Error; createErr != nil {
			return createErr
		}
		return tx.Create(&model.TeamMember{
			TeamID:   int64(team.ID),
			UserID:   sess.UserID,
			Role:     model.TeamMemberRoleLeader,
			JoinedAt: now,
		}).Error
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil, teamConflict("创建失败", "你已加入团队，或团队名称已被使用")
		}
		return nil, teamInternal("创建团队失败", "TeamService.Create", err)
	}
	return &TeamCreateReply{Code: 0, Message: "团队创建成功", TeamID: int64(team.ID), Name: team.Name}, nil
}

// Apply POST /v1/user/team/apply：申请加入团队（申请中不占名额；满员时直接提示）。
func (s *TeamService) Apply(ctx context.Context, req *TeamApplyRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	reason, err := validateTeamApplyReason(req.Reason)
	if err != nil {
		return nil, err
	}
	team, err := s.dal.GetTeam(ctx, req.TeamID)
	if err != nil {
		return nil, teamInternal("申请加入失败", "TeamService.Apply.GetTeam", err)
	}
	if team == nil {
		return nil, kerrors.NotFound("团队不存在", "团队不存在或已删除")
	}
	if !team.IsActive() {
		return nil, teamConflict("团队已解散", "该团队已解散，无法申请")
	}
	if team.LeaderID == sess.UserID {
		return nil, teamConflict("已在团队中", "你已是该团队组长")
	}
	if err := s.ensureNotInTeam(ctx, sess.UserID); err != nil {
		return nil, err
	}
	pending, err := s.dal.GetPendingApplication(ctx, req.TeamID, sess.UserID)
	if err != nil {
		return nil, teamInternal("申请加入失败", "TeamService.Apply.GetPending", err)
	}
	if pending != nil {
		return nil, teamConflict("重复申请", "已提交过申请，请等待组长审批")
	}
	count, err := s.dal.CountMembers(nil, req.TeamID)
	if err != nil {
		return nil, teamInternal("申请加入失败", "TeamService.Apply.CountMembers", err)
	}
	if isTeamFull(count) {
		return nil, teamConflict("团队已满员", "该团队已满员（含队长共 10 人）")
	}
	app := &model.TeamApplication{
		TeamID:            req.TeamID,
		UserID:            sess.UserID,
		Reason:            reason,
		Status:            model.TeamApplicationPending,
		ViewedByApplicant: false,
		CreatedAt:         time.Now(),
	}
	if err := s.dal.CreateApplication(ctx, app); err != nil {
		if isUniqueViolation(err) {
			return nil, teamConflict("重复申请", "已提交过申请，请等待组长审批")
		}
		return nil, teamInternal("申请加入失败", "TeamService.Apply.Create", err)
	}
	return &TeamActionReply{Code: 0, Message: "申请已提交，等待组长审批"}, nil
}

// Review POST /v1/user/team/apply/review：组长审批（approve/reject）。
// 并发安全：事务内对 teams 行 SELECT FOR UPDATE，再数成员数，双审批不会超过 10 人。
func (s *TeamService) Review(ctx context.Context, req *TeamReviewRequest) (*TeamReviewReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.ApplicationID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "申请 ID 不能为空")
	}
	app, err := s.dal.GetApplication(ctx, req.ApplicationID)
	if err != nil {
		return nil, teamInternal("审批申请失败", "TeamService.Review.GetApplication", err)
	}
	if app == nil {
		return nil, kerrors.NotFound("申请不存在", "申请不存在或已被删除")
	}
	targetStatus := reviewTargetStatus(req.Approve)
	var conflictErr error
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, app.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if team == nil {
			return kerrors.NotFound("团队不存在", "团队不存在或已删除")
		}
		if !team.IsActive() {
			return teamConflict("团队已解散", "该团队已解散，无法继续审批")
		}
		// 锁定申请行后再校验一次状态，避免并发双审批（重复审批返回 409）。
		lockedApp, lockErr := s.dal.GetApplicationForUpdate(tx, req.ApplicationID)
		if lockErr != nil {
			return lockErr
		}
		if lockedApp == nil {
			return kerrors.NotFound("申请不存在", "申请不存在或已被删除")
		}
		if !canReviewApplication(team, sess) {
			return kerrors.Forbidden("权限不足", "仅该团队组长可审批申请")
		}
		if !isApplicationReviewable(lockedApp.Status) {
			conflictErr = teamConflict("申请已处理", "该申请已被处理，无需重复审批")
			return nil
		}
		if !req.Approve {
			return s.dal.ReviewApplication(tx, req.ApplicationID, sess.UserID, model.TeamApplicationRejected)
		}
		// 通过：先确认申请人没有在并发中被别的团队通过（一人一队）。
		membership, memberErr := s.dal.GetMembershipByUserTx(tx, lockedApp.UserID)
		if memberErr != nil {
			return memberErr
		}
		if membership != nil {
			if cancelErr := s.dal.CancelApplication(tx, req.ApplicationID, sess.UserID); cancelErr != nil {
				return cancelErr
			}
			conflictErr = teamConflict("申请人已加入团队", "该申请人已加入其他团队，本次申请已自动取消")
			return nil
		}
		count, countErr := s.dal.CountMembers(tx, int64(team.ID))
		if countErr != nil {
			return countErr
		}
		if isTeamFull(count) {
			// 不改变申请状态：等有成员退出后组长仍可通过。
			conflictErr = teamConflict("团队已满员", "团队已满员（含队长共 10 人），无法通过该申请")
			return nil
		}
		if addErr := s.dal.AddMember(tx, &model.TeamMember{
			TeamID:   int64(team.ID),
			UserID:   lockedApp.UserID,
			Role:     model.TeamMemberRoleMember,
			JoinedAt: time.Now(),
		}); addErr != nil {
			return addErr
		}
		// 同一用户其余 pending 申请一并取消，避免同人多队被同时通过触发唯一键。
		if _, cancelErr := s.dal.CancelOtherPendingApplications(tx, lockedApp.UserID, int64(team.ID)); cancelErr != nil {
			return cancelErr
		}
		return s.dal.ReviewApplication(tx, req.ApplicationID, sess.UserID, model.TeamApplicationApproved)
	})
	if txErr != nil {
		if isUniqueViolation(txErr) {
			// 并发竞争：申请人刚被别的团队通过；回滚后把本申请取消，避免长期悬挂 pending。
			s.cancelPendingApplicationBestEffort(ctx, req.ApplicationID, sess.UserID)
			return nil, teamConflict("申请人已加入团队", "该申请人已加入其他团队，本次申请已自动取消")
		}
		if isDeadlock(txErr) {
			// 同一申请人被两个团队同时审批时可能触发死锁；事务已整体回滚，让组长重试即可。
			log.Errorf("team review: 审批事务死锁 applicationID=%d err=%v", req.ApplicationID, txErr)
			return nil, teamConflict("审批冲突", "该申请正在被并发处理，请刷新后重试")
		}
		return nil, teamMappedError("审批申请失败", "TeamService.Review", txErr)
	}
	if conflictErr != nil {
		return nil, conflictErr
	}
	message := "已通过该申请"
	if !req.Approve {
		message = "已拒绝该申请"
	}
	return &TeamReviewReply{
		Code:          0,
		Message:       message,
		ApplicationID: req.ApplicationID,
		Status:        targetStatus,
	}, nil
}

// RemoveMember POST /v1/user/team/member/remove：组长移出成员。
func (s *TeamService) RemoveMember(ctx context.Context, req *TeamMemberRemoveRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 与用户 ID 不能为空")
	}
	if req.UserID == sess.UserID {
		return nil, kerrors.BadRequest("参数错误", "不能移出自己；退出请用「退出团队」，解散请用「解散团队」")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if err := checkLeaderCanManage(team, sess.UserID); err != nil {
			return err
		}
		member, memberErr := s.dal.GetMemberForUpdate(tx, req.TeamID, req.UserID)
		if memberErr != nil {
			return memberErr
		}
		if member == nil {
			return kerrors.NotFound("成员不存在", "该用户不是本团队成员")
		}
		if member.Role == model.TeamMemberRoleLeader {
			return kerrors.BadRequest("不能移出组长", "组长不能被移出，请先转让或解散团队")
		}
		_, removeErr := s.dal.RemoveMember(tx, req.TeamID, req.UserID)
		return removeErr
	})
	if txErr != nil {
		return nil, teamMappedError("移出成员失败", "TeamService.RemoveMember", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "已移出该成员"}, nil
}

// Leave POST /v1/user/team/leave：成员退出（组长必须先转让）。
func (s *TeamService) Leave(ctx context.Context, req *TeamLeaveRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if team == nil {
			return kerrors.NotFound("团队不存在", "团队不存在或已删除")
		}
		if team.LeaderID == sess.UserID {
			return teamConflict("组长不能直接退出", "组长需先把组长转让给其他成员才能退出，或直接解散团队")
		}
		member, memberErr := s.dal.GetMemberForUpdate(tx, req.TeamID, sess.UserID)
		if memberErr != nil {
			return memberErr
		}
		if member == nil {
			return kerrors.NotFound("未加入团队", "你不在该团队中")
		}
		if member.Role == model.TeamMemberRoleLeader {
			return teamConflict("组长不能直接退出", "组长需先把组长转让给其他成员才能退出，或直接解散团队")
		}
		_, removeErr := s.dal.RemoveMember(tx, req.TeamID, sess.UserID)
		return removeErr
	})
	if txErr != nil {
		return nil, teamMappedError("退出团队失败", "TeamService.Leave", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "已退出团队"}, nil
}

// Transfer POST /v1/user/team/owner/transfer：转让组长（原组长降为普通成员）。
func (s *TeamService) Transfer(ctx context.Context, req *TeamTransferRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 与目标用户 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if err := checkLeaderCanManage(team, sess.UserID); err != nil {
			return err
		}
		target, memberErr := s.dal.GetMemberForUpdate(tx, req.TeamID, req.UserID)
		if memberErr != nil {
			return memberErr
		}
		isMember := target != nil
		targetRole := ""
		if isMember {
			targetRole = target.Role
		}
		if err := validateTransferTarget(sess.UserID, team.LeaderID, req.UserID, targetRole, isMember); err != nil {
			return err
		}
		if err := s.dal.UpdateMemberRole(tx, req.TeamID, sess.UserID, model.TeamMemberRoleMember); err != nil {
			return err
		}
		if err := s.dal.UpdateMemberRole(tx, req.TeamID, req.UserID, model.TeamMemberRoleLeader); err != nil {
			return err
		}
		return s.dal.SetLeader(tx, req.TeamID, req.UserID)
	})
	if txErr != nil {
		return nil, teamMappedError("转让组长失败", "TeamService.Transfer", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "已转让组长"}, nil
}

// Disband POST /v1/user/team/disband：组长解散（二次确认输入队名）。
// 同事务删除全部成员行并取消该队 pending 申请，被解散成员可立即加入新队。
func (s *TeamService) Disband(ctx context.Context, req *TeamDisbandRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if err := checkLeaderCanManage(team, sess.UserID); err != nil {
			return err
		}
		if err := validateTeamConfirmName(req.ConfirmName, team.Name); err != nil {
			return err
		}
		return s.disbandTeamTx(tx, team)
	})
	if txErr != nil {
		return nil, teamMappedError("解散团队失败", "TeamService.Disband", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "团队已解散"}, nil
}

// Update POST /v1/user/team/update：组长修改队名/简介/公告（指针字段表示该字段需要更新）。
func (s *TeamService) Update(ctx context.Context, req *TeamUpdateRequest) (*TeamActionReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := ensureCanParticipateTeams(sess.RoleID); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if err := checkLeaderCanManage(team, sess.UserID); err != nil {
			return err
		}
		updates := make(map[string]any, 3)
		if req.Name != nil {
			name, nameErr := validateTeamName(*req.Name)
			if nameErr != nil {
				return nameErr
			}
			if strings.TrimSpace(name) != strings.TrimSpace(team.Name) {
				taken, takenErr := s.dal.NameTaken(ctx, name, int64(team.ID))
				if takenErr != nil {
					return takenErr
				}
				if taken {
					return teamConflict("团队名称已存在", "团队名称已被使用，请换一个")
				}
				updates["name"] = name
			}
		}
		if req.Intro != nil {
			intro, introErr := validateTeamIntro(*req.Intro)
			if introErr != nil {
				return introErr
			}
			updates["intro"] = intro
		}
		if req.Announcement != nil {
			announcement, annErr := validateTeamAnnouncement(*req.Announcement)
			if annErr != nil {
				return annErr
			}
			updates["announcement"] = announcement
		}
		return s.dal.UpdateTeamFields(tx, req.TeamID, updates)
	})
	if txErr != nil {
		if isUniqueViolation(txErr) {
			return nil, teamConflict("团队名称已存在", "团队名称已被使用，请换一个")
		}
		return nil, teamMappedError("更新团队失败", "TeamService.Update", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "更新成功"}, nil
}

// ---------------------------------------------------------------- 后台治理（管理员）

// AdminList GET /v1/user/admin/team/list：管理员查看全部团队（含已解散），供 B6 后台治理页。
func (s *TeamService) AdminList(ctx context.Context, req *AdminTeamListRequest) (*AdminTeamListReply, error) {
	if _, err := requireAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil {
		req = &AdminTeamListRequest{}
	}
	status, err := normalizeAdminTeamStatus(req.Status)
	if err != nil {
		return nil, err
	}
	page, pageSize := normalizeTeamPagination(req.Page, req.PageSize)
	rows, total, err := s.dal.ListTeams(ctx, dal.TeamListFilter{
		Keyword:  req.Keyword,
		Status:   status,
		Sort:     "created",
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, teamInternal("获取团队列表失败", "TeamService.AdminList", err)
	}
	list := make([]AdminTeamItem, 0, len(rows))
	for _, row := range rows {
		list = append(list, AdminTeamItem{
			ID:         row.ID,
			Name:       row.Name,
			Intro:      row.Intro,
			LeaderID:   row.LeaderID,
			LeaderName: row.LeaderName,
			Members:    row.Members,
			Status:     row.Status,
			CreatedAt:  row.CreatedAt.Unix(),
		})
	}
	return &AdminTeamListReply{
		Code:     0,
		Message:  "获取团队列表成功",
		Page:     page,
		PageSize: pageSize,
		Total:    total,
		List:     list,
	}, nil
}

// AdminDisband POST /v1/user/admin/team/disband：管理员强制解散（同样要求输入队名二次确认）。
func (s *TeamService) AdminDisband(ctx context.Context, req *AdminTeamDisbandRequest) (*TeamActionReply, error) {
	if _, err := requireAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if team == nil {
			return kerrors.NotFound("团队不存在", "团队不存在或已删除")
		}
		if !team.IsActive() {
			return teamConflict("团队已解散", "该团队已解散")
		}
		if err := validateTeamConfirmName(req.ConfirmName, team.Name); err != nil {
			return err
		}
		return s.disbandTeamTx(tx, team)
	})
	if txErr != nil {
		return nil, teamMappedError("强制解散失败", "TeamService.AdminDisband", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "团队已强制解散"}, nil
}

// AdminRemoveMember POST /v1/user/admin/team/member/remove：管理员踢人（不能踢组长）。
func (s *TeamService) AdminRemoveMember(ctx context.Context, req *AdminTeamMemberRemoveRequest) (*TeamActionReply, error) {
	if _, err := requireAdminSession(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.TeamID <= 0 || req.UserID <= 0 {
		return nil, kerrors.BadRequest("参数错误", "团队 ID 与用户 ID 不能为空")
	}
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, lockErr := s.dal.GetTeamForUpdate(tx, req.TeamID)
		if lockErr != nil {
			return lockErr
		}
		if team == nil {
			return kerrors.NotFound("团队不存在", "团队不存在或已删除")
		}
		if !team.IsActive() {
			return teamConflict("团队已解散", "该团队已解散，无需踢人")
		}
		member, memberErr := s.dal.GetMemberForUpdate(tx, req.TeamID, req.UserID)
		if memberErr != nil {
			return memberErr
		}
		if member == nil {
			return kerrors.NotFound("成员不存在", "该用户不是本团队成员")
		}
		if member.Role == model.TeamMemberRoleLeader {
			return kerrors.BadRequest("不能踢出组长", "不能直接踢出组长，请改为强制解散团队")
		}
		_, removeErr := s.dal.RemoveMember(tx, req.TeamID, req.UserID)
		return removeErr
	})
	if txErr != nil {
		return nil, teamMappedError("踢出成员失败", "TeamService.AdminRemoveMember", txErr)
	}
	return &TeamActionReply{Code: 0, Message: "已移出该成员"}, nil
}

// ---------------------------------------------------------------- 内部辅助

// disbandTeamTx 解散事务的公共部分：删除全部成员行 + 取消该队 pending 申请 + 置为 disbanded。
// 必须在已锁定 teams 行的事务里调用。
func (s *TeamService) disbandTeamTx(tx *gorm.DB, team *model.Team) error {
	if _, err := s.dal.RemoveAllMembers(tx, int64(team.ID)); err != nil {
		return err
	}
	if _, err := s.dal.CancelPendingApplicationsOfTeam(tx, int64(team.ID)); err != nil {
		return err
	}
	return s.dal.DisbandTeam(tx, int64(team.ID))
}

// ensureNotInTeam 一人一队：当前已在任意团队时返回 409。
func (s *TeamService) ensureNotInTeam(ctx context.Context, userID int64) error {
	membership, err := s.dal.GetMembershipByUser(ctx, userID)
	if err != nil {
		return teamInternal("查询团队归属失败", "TeamService.ensureNotInTeam", err)
	}
	if membership != nil {
		return teamConflict("已在团队中", "你已加入团队，请先退出当前团队")
	}
	return nil
}

// buildTeamInfo 组装团队基础信息（组长姓名 + 当前成员数）。
func (s *TeamService) buildTeamInfo(ctx context.Context, team *model.Team) TeamInfo {
	info := TeamInfo{
		ID:           int64(team.ID),
		Name:         team.Name,
		Intro:        team.Intro,
		Announcement: team.Announcement,
		LeaderID:     team.LeaderID,
		Status:       team.Status,
		CreatedAt:    team.CreatedAt.Unix(),
		UpdatedAt:    team.UpdatedAt.Unix(),
	}
	if leaderName, err := s.dal.GetUserName(ctx, team.LeaderID); err == nil {
		info.LeaderName = leaderName
	}
	if count, err := s.dal.CountMembers(nil, int64(team.ID)); err == nil {
		info.Members = count
	}
	return info
}

// buildMembersAndStats 批量取成员 AC 快照并聚合团队统计。
// coreBridge 为 nil 或查询失败时降级为零值统计（只记日志，不阻断团队页）。
func (s *TeamService) buildMembersAndStats(ctx context.Context, rows []dal.TeamMemberRow) (TeamStats, []TeamMemberItem) {
	userIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		userIDs = append(userIDs, row.UserID)
	}
	statMap := make(map[int64]contracts.UserACStat, len(userIDs))
	if s.coreBridge != nil && len(userIDs) > 0 {
		stats, err := s.coreBridge.GetUserACStats(ctx, userIDs)
		if err != nil {
			log.Errorf("team stats: 查询成员 AC 统计失败 team users=%v err=%v", userIDs, err)
		} else if stats != nil {
			statMap = stats
		}
	}
	members := make([]TeamMemberItem, 0, len(rows))
	for _, row := range rows {
		stat := statMap[row.UserID]
		members = append(members, TeamMemberItem{
			UserID:   row.UserID,
			Username: row.Username,
			Name:     row.Name,
			Avatar:   row.Avatar,
			Role:     row.Role,
			JoinedAt: row.JoinedAt.Unix(),
			TotalAC:  stat.TotalAC,
			WeekAC:   stat.WeekAC,
		})
	}
	return aggregateTeamStats(int64(len(rows)), statMap), members
}

// applicationItemFromRow 单条申请行 → 接口结构（row 为 nil 时返回 nil）。
func applicationItemFromRow(row *dal.TeamApplicationRow) *TeamApplicationItem {
	if row == nil {
		return nil
	}
	item := applicationItemsFromRows([]dal.TeamApplicationRow{*row})
	if len(item) == 0 {
		return nil
	}
	return &item[0]
}

// applicationItemsFromRows 批量转换申请行，保证返回空数组而不是 null。
func applicationItemsFromRows(rows []dal.TeamApplicationRow) []TeamApplicationItem {
	items := make([]TeamApplicationItem, 0, len(rows))
	for _, row := range rows {
		item := TeamApplicationItem{
			ID:                row.ID,
			TeamID:            row.TeamID,
			TeamName:          row.TeamName,
			UserID:            row.UserID,
			UserName:          row.UserName,
			Reason:            row.Reason,
			Status:            row.Status,
			ViewedByApplicant: row.ViewedByApplicant,
			Unread:            isUnreadResult(row.Status, row.ViewedByApplicant),
			CreatedAt:         row.CreatedAt.Unix(),
		}
		if row.ReviewedAt != nil {
			item.ReviewedAt = row.ReviewedAt.Unix()
		}
		items = append(items, item)
	}
	return items
}

// isUnreadResult 只有已处理（approved/rejected）且未读的结果进入红点。
func isUnreadResult(status string, viewed bool) bool {
	if viewed {
		return false
	}
	return status == model.TeamApplicationApproved || status == model.TeamApplicationRejected
}

// canViewPendingApplications 团队详情里的待审批列表：仅组长与管理员可见（教师只读不看审批队列）。
func canViewPendingApplications(team *model.Team, sess *auth.Session) bool {
	if team == nil || sess == nil {
		return false
	}
	if !team.IsActive() {
		return false
	}
	return team.LeaderID == sess.UserID || sess.CanManageTeam()
}

// checkLeaderCanManage 校验团队存在且当前用户是其组长；团队已解散返回 409。
func checkLeaderCanManage(team *model.Team, userID int64) error {
	if team == nil {
		return kerrors.NotFound("团队不存在", "团队不存在或已删除")
	}
	if !team.IsActive() {
		return teamConflict("团队已解散", "该团队已解散")
	}
	if team.LeaderID != userID {
		return kerrors.Forbidden("权限不足", "仅组长可执行该操作")
	}
	return nil
}

// cancelPendingApplicationBestEffort 并发竞争兜底：把悬挂的 pending 申请置为 cancelled。
// 独立事务执行（原事务已因唯一键冲突回滚），失败只记日志、不覆盖给用户的 409 提示。
func (s *TeamService) cancelPendingApplicationBestEffort(ctx context.Context, applicationID, reviewerID int64) {
	if err := s.dal.CancelApplication(nil, applicationID, reviewerID); err != nil {
		log.Errorf("team review: 取消悬挂申请失败 applicationID=%d err=%v", applicationID, err)
	}
}

// teamMappedError 把内部错误映射为对外安全错误：4xx 原样返回，其余只记日志并返回通用 500。
func teamMappedError(reason, operation string, err error) error {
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

// teamInternal 生成内部错误日志并返回面向用户的通用提示。
func teamInternal(reason, operation string, cause error) error {
	log.Errorf("%s failed: %v", operation, cause)
	return kerrors.InternalServer(reason, "服务器内部错误，请稍后重试")
}
