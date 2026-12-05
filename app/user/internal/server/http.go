package server

import (
	"context"
	"io"
	"net"
	nethttp "net/http"
	"strings"
	"sync/atomic"

	"jufe-algo/api/user/v1/auth"
	"jufe-algo/api/user/v1/profile"
	"jufe-algo/api/user/v1/role"
	authutil "jufe-algo/app/common/utils/auth"
	"jufe-algo/app/user/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/transport/http"
)

// Services 汇总 user 模块装配好的 HTTP 服务实现。
// 由 app/user/module.go 装配完成后交给 BindServices，再由 RegisterHTTP 注册路由。
type Services struct {
	Auth    *service.AuthService
	Profile *service.ProfileService
	Roster  *service.RosterService
	Admin   *service.AdminService
	Role    *service.RoleService
	Message *service.MessageService
	Plugin  *service.PluginAuthorizationService
	Team    *service.TeamService
	Class   *service.ClassService
}

// boundServices 保存模块装配好的 HTTP 服务集合，供单体启动时调用 RegisterHTTP 使用。
var boundServices atomic.Pointer[Services]

// BindServices 登记 user 的 HTTP 服务集合；必须在 RegisterHTTP 之前调用。
func BindServices(services Services) {
	boundServices.Store(&services)
}

// RegisterHTTP 把 user 模块全部 /v1/user/* 路由注册到单体唯一 HTTP Server。
// recovery 与 Session 鉴权中间件由 cmd/server 统一挂载（白名单见 cmd/server/app.go），
// 因此本函数只负责路由，不重复创建 Server，也不改变任何既有路径。
func RegisterHTTP(s *http.Server) {
	services := boundServices.Load()
	if services == nil {
		panic("user: 调用 server.RegisterHTTP 之前必须先 server.BindServices(server.Services{...})")
	}
	auth.RegisterAuthHTTPServer(s, services.Auth)
	registerAuthExtraHTTPServer(s, services.Auth)
	registerClaimRegisterHTTPServer(s, services.Auth)
	profile.RegisterProfileHTTPServer(s, services.Profile)
	role.RegisterRoleHTTPServer(s, services.Role)
	registerProfileExtraHTTPServer(s, services.Profile)
	registerSystemHTTPServer(s, services.Auth)
	registerRosterHTTPServer(s, services.Roster)
	registerClassHTTPServer(s, services.Class)
	registerAdminUserHTTPServer(s, services.Admin)
	registerMessageHTTPServer(s, services.Message)
	registerPluginHTTPServer(s, services.Plugin)
	registerTeamHTTPServer(s, services.Team)
}

// registerAuthExtraHTTPServer 注册 1B 新增的登录态路由（proto 未变，不重新生成代码）：
//   - GET  /v1/user/auth/me      返回当前登录用户资料（未登录 401）
//   - POST /v1/user/auth/logout  销毁服务端会话（幂等，匿名可调用）
func registerAuthExtraHTTPServer(s *http.Server, srv *service.AuthService) {
	r := s.Route("/")
	r.GET("/v1/user/auth/me", func(ctx http.Context) error {
		http.SetOperation(ctx, authutil.OperationMe)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Me(ctx)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/auth/logout", func(ctx http.Context) error {
		http.SetOperation(ctx, authutil.OperationLogout)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Logout(ctx)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// 二期 B2 团队（申请制）操作名：旧邀请制 operation（Invite/InviteList/InviteRespond）已随 B1 下线。
const (
	operationTeamList               = "/api.user.v1.Team/List"
	operationTeamDetail             = "/api.user.v1.Team/Detail"
	operationTeamMy                 = "/api.user.v1.Team/My"
	operationTeamApplications       = "/api.user.v1.Team/Applications"
	operationTeamApplicationsViewed = "/api.user.v1.Team/ApplicationsViewed"
	operationTeamBadge              = "/api.user.v1.Team/Badge"
	operationTeamCreate             = "/api.user.v1.Team/Create"
	operationTeamApply              = "/api.user.v1.Team/Apply"
	operationTeamReview             = "/api.user.v1.Team/Review"
	operationTeamRemoveMember       = "/api.user.v1.Team/RemoveMember"
	operationTeamTransferOwner      = "/api.user.v1.Team/TransferOwner"
	operationTeamLeave              = "/api.user.v1.Team/Leave"
	operationTeamDisband            = "/api.user.v1.Team/Disband"
	operationTeamUpdate             = "/api.user.v1.Team/Update"
	operationAdminTeamList          = "/api.user.v1.AdminTeam/List"
	operationAdminTeamDisband       = "/api.user.v1.AdminTeam/Disband"
	operationAdminTeamRemoveMember  = "/api.user.v1.AdminTeam/RemoveMember"
	operationTeamOfUser             = "/api.user.v1.Team/OfUser"
	operationSystemInviteCode       = "/api.user.v1.System/RegisterInviteCode"
	operationChangePassword         = "/api.user.v1.Profile/ChangePassword"
	operationDeleteUser             = "/api.user.v1.Profile/DeleteUser"
	operationMessageList            = "/api.user.v1.Message/Conversations"
	operationMessageThread          = "/api.user.v1.Message/Thread"
	operationMessageSend            = "/api.user.v1.Message/Send"
	operationMessageRead            = "/api.user.v1.Message/Read"
	operationMessageUnread          = "/api.user.v1.Message/UnreadCount"
	operationMessageBroadcast       = "/api.user.v1.Message/Broadcast"
	operationSystemLogs             = "/api.user.v1.System/OperationLogs"
)

func registerSystemHTTPServer(s *http.Server, srv *service.AuthService) {
	r := s.Route("/")
	r.GET("/v1/user/system/register-invite-code", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSystemInviteCode)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.GetRegisterInviteCode(ctx)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/system/register-invite-code", func(ctx http.Context) error {
		var in service.RegisterInviteCodeRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationSystemInviteCode)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.UpdateRegisterInviteCode(ctx, req.(*service.RegisterInviteCodeRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/system/operation-logs", func(ctx http.Context) error {
		var in service.UserOperationLogRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationSystemLogs)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.OperationLogs(ctx, req.(*service.UserOperationLogRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

func registerProfileExtraHTTPServer(s *http.Server, srv *service.ProfileService) {
	r := s.Route("/")
	r.POST("/v1/user/profile/change-password", func(ctx http.Context) error {
		var in service.ChangePasswordRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationChangePassword)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.ChangePassword(ctx, req.(*service.ChangePasswordRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/profile/delete", func(ctx http.Context) error {
		var in service.DeleteUserRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationDeleteUser)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.DeleteUser(ctx, req.(*service.DeleteUserRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

func registerMessageHTTPServer(s *http.Server, srv *service.MessageService) {
	r := s.Route("/")
	r.GET("/v1/user/message/conversations", func(ctx http.Context) error {
		var in service.ConversationListRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationMessageList)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Conversations(ctx, req.(*service.ConversationListRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/message/thread", func(ctx http.Context) error {
		var in service.ThreadMessagesRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationMessageThread)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Thread(ctx, req.(*service.ThreadMessagesRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/message/send", func(ctx http.Context) error {
		var in service.SendMessageRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationMessageSend)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Send(ctx, req.(*service.SendMessageRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/message/read", func(ctx http.Context) error {
		var in service.MarkMessageReadRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationMessageRead)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.MarkRead(ctx, req.(*service.MarkMessageReadRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/message/unread-count", func(ctx http.Context) error {
		http.SetOperation(ctx, operationMessageUnread)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.UnreadCount(ctx)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/message/broadcast", func(ctx http.Context) error {
		var in service.BroadcastMessageRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationMessageBroadcast)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Broadcast(ctx, req.(*service.BroadcastMessageRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// 阶段 2 插件授权路由的操作名（供 selector 鉴权中间件识别；Token 走白名单常量）。
// 手写路由不经过 proto 生成，operation 名沿用现有 /api.<模块>.v1.<服务>/<方法> 风格。
const (
	operationPluginAuthorizeCode  = "/api.user.v1.LuoguPlugin/AuthorizeCode"
	operationPluginAuthorizations = "/api.user.v1.LuoguPlugin/ListAuthorizations"
	operationPluginRevoke         = "/api.user.v1.LuoguPlugin/Revoke"
	operationPluginAdminList      = "/api.user.v1.LuoguPlugin/AdminListAuthorizations"
)

// registerPluginHTTPServer 注册阶段 2 洛谷/QOJ 浏览器插件授权接口：
//   - POST /v1/user/plugin/luogu/authorize-code       生成一次性授权码（Cookie 会话）
//   - POST /v1/user/plugin/luogu/token                授权码+PKCE 换 device_token（无 Cookie，登录白名单 + CSRF 豁免）
//   - GET  /v1/user/plugin/luogu/authorizations       本人设备列表（Cookie 会话）
//   - GET  /v1/user/admin/plugins/authorizations      管理员/教练后台列表（Cookie 会话）
//   - POST /v1/user/plugin/luogu/revoke               撤销本人授权（Cookie 会话）
//
// 约定：每个 handler 必须先 http.SetOperation 再挂中间件（与既有手写路由一致）。
func registerPluginHTTPServer(s *http.Server, srv *service.PluginAuthorizationService) {
	r := s.Route("/")
	r.POST("/v1/user/plugin/luogu/authorize-code", func(ctx http.Context) error {
		var in service.AuthorizeCodeRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationPluginAuthorizeCode)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.AuthorizeCode(ctx, req.(*service.AuthorizeCodeRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/plugin/luogu/token", func(ctx http.Context) error {
		var in service.TokenRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		// 无 Cookie 接口：operation 进登录白名单，且路径进 CSRF 精确豁免（见 cmd/server/app.go）。
		http.SetOperation(ctx, authutil.OperationPluginToken)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Token(ctx, req.(*service.TokenRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/plugin/luogu/authorizations", func(ctx http.Context) error {
		http.SetOperation(ctx, operationPluginAuthorizations)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.ListAuthorizations(ctx)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/admin/plugins/authorizations", func(ctx http.Context) error {
		var in service.AdminListAuthorizationsRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationPluginAdminList)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.AdminListAuthorizations(ctx, req.(*service.AdminListAuthorizationsRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/plugin/luogu/revoke", func(ctx http.Context) error {
		var in service.RevokeRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationPluginRevoke)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return srv.Revoke(ctx, req.(*service.RevokeRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	// B8 兜底：脚本按 state 轮询领取授权码（无 Cookie / 无自定义 Header；GET 安全方法无需 CSRF 豁免）。
	// 一次性领取（Redis GET+DEL）；未生成/已领取/已过期 404，state 非法 400，超频 429。
	r.GET("/v1/user/plugin/luogu/claim-code", func(ctx http.Context) error {
		http.SetOperation(ctx, authutil.OperationPluginClaimCode)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			state := ctx.Query().Get("state")
			return srv.ClaimAuthorizationCode(c, state, claimCodeClientIP(ctx))
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// claimCodeClientIP 取真实客户端 IP 用于 claim-code 进程内限流。
// Nginx 已注入 X-Real-IP / X-Forwarded-For；直连时回退 RemoteAddr。仅用于限流，不参与鉴权。
func claimCodeClientIP(ctx http.Context) string {
	req := ctx.Request()
	if ip := strings.TrimSpace(req.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}
	if forwarded := req.Header.Get("X-Forwarded-For"); forwarded != "" {
		if first := strings.TrimSpace(strings.Split(forwarded, ",")[0]); first != "" {
			return first
		}
	}
	if host, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
		return host
	}
	return req.RemoteAddr
}

// ---------------------------------------------------------------- 二期 B1 手写路由

// 二期 B1 组织/身份相关的操作名（手写路由，沿用 /api.<模块>.v1.<服务>/<方法> 风格）。
const (
	operationRosterPreview  = "/api.user.v1.Roster/Preview"
	operationRosterCommit   = "/api.user.v1.Roster/Commit"
	operationRosterBatches  = "/api.user.v1.Roster/Batches"
	operationRosterTemplate = "/api.user.v1.Roster/Template"
	operationRosterBatch    = "/api.user.v1.Roster/Batch"
	operationAdminUserList  = "/api.user.v1.AdminUser/List"
	operationAdminUpdateOrg = "/api.user.v1.AdminUser/UpdateOrg"
	operationAdminResetPwd  = "/api.user.v1.AdminUser/ResetPassword"
)

// registerClaimRegisterHTTPServer 注册学生认领注册（公开接口，进登录白名单 + per-IP 5r/m）。
// 手写路由不重新生成 proto；operation 必须与 authutil.OperationClaimRegister 完全一致。
func registerClaimRegisterHTTPServer(s *http.Server, srv *service.AuthService) {
	r := s.Route("/")
	r.POST("/v1/user/auth/claim-register", func(ctx http.Context) error {
		var in service.ClaimRegisterRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, authutil.OperationClaimRegister)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.ClaimRegister(c, req.(*service.ClaimRegisterRequest), claimCodeClientIP(ctx))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// registerRosterHTTPServer 注册名单导入后台接口（仅管理员）：preview/commit/batches/template/batch 详情。
func registerRosterHTTPServer(s *http.Server, srv *service.RosterService) {
	r := s.Route("/")
	// POST /v1/user/admin/roster/preview：multipart 上传（字段 file/kind；v1 无学期字段）。
	r.POST("/v1/user/admin/roster/preview", func(ctx http.Context) error {
		http.SetOperation(ctx, operationRosterPreview)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			if _, err := requireAdminHTTPContext(c); err != nil {
				return nil, err
			}
			req := ctx.Request()
			if err := req.ParseMultipartForm(rosterUploadMemoryLimit); err != nil {
				return nil, kerrors.BadRequest("文件上传失败", "请用 multipart/form-data 上传名单文件")
			}
			file, header, err := req.FormFile("file")
			if err != nil {
				return nil, kerrors.BadRequest("文件上传失败", "缺少名单文件（字段名 file）")
			}
			defer file.Close()
			content, err := io.ReadAll(io.LimitReader(file, rosterUploadMaxBytes+1))
			if err != nil {
				return nil, kerrors.BadRequest("文件读取失败", "读取名单文件失败，请重试")
			}
			if len(content) > rosterUploadMaxBytes {
				return nil, kerrors.BadRequest("文件太大", "名单文件不能超过 5MB")
			}
			sess, _ := authutil.FromContext(c)
			return srv.PreviewBytes(c, req.FormValue("kind"), header.Filename, content, sess.UserID)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/admin/roster/commit", func(ctx http.Context) error {
		var in service.RosterCommitRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationRosterCommit)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			sess, err := requireAdminHTTPContext(c)
			if err != nil {
				return nil, err
			}
			body := req.(*service.RosterCommitRequest)
			return srv.Commit(c, body.BatchID, sess.UserID, sess.RoleID)
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/admin/roster/batches", func(ctx http.Context) error {
		var in service.RosterBatchesRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationRosterBatches)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			if _, err := requireAdminHTTPContext(c); err != nil {
				return nil, err
			}
			body := req.(*service.RosterBatchesRequest)
			return srv.Batches(c, body.Page, body.PageSize, body.Status, body.Kind)
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.GET("/v1/user/admin/roster/template", func(ctx http.Context) error {
		http.SetOperation(ctx, operationRosterTemplate)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			if _, err := requireAdminHTTPContext(c); err != nil {
				return nil, err
			}
			fileName, contentType, body, err := srv.Template(ctx.Query().Get("kind"))
			if err != nil {
				return nil, err
			}
			w := ctx.Response()
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Content-Disposition", "attachment; filename="+fileName)
			w.WriteHeader(nethttp.StatusOK)
			if _, writeErr := w.Write(body); writeErr != nil {
				return nil, writeErr
			}
			return nil, nil
		})
		_, err := h(ctx, nil)
		return err
	})
	// GET /v1/user/admin/roster/batch?batchId=：批次详情回读（刷新/后退重建预览页；无 diff_json 返回 diff:null）。
	r.GET("/v1/user/admin/roster/batch", func(ctx http.Context) error {
		http.SetOperation(ctx, operationRosterBatch)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			// 先鉴权再解析参数（与 10 §3.3 契约一致：非管理员 403，不泄露批次是否存在）。
			if _, err := requireAdminHTTPContext(c); err != nil {
				return nil, err
			}
			var in service.RosterBatchDetailRequest
			if err := ctx.BindQuery(&in); err != nil {
				return nil, err
			}
			return srv.BatchDetail(c, in.BatchID)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// registerAdminUserHTTPServer 注册后台用户管理 3 个接口（仅管理员）。
func registerAdminUserHTTPServer(s *http.Server, srv *service.AdminService) {
	r := s.Route("/")
	r.GET("/v1/user/admin/user/list", func(ctx http.Context) error {
		var in service.AdminUserListRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminUserList)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.ListUsers(c, req.(*service.AdminUserListRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/admin/user/update-org", func(ctx http.Context) error {
		var in service.AdminUpdateOrgRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminUpdateOrg)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.UpdateOrg(c, req.(*service.AdminUpdateOrgRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
	r.POST("/v1/user/admin/user/reset-password", func(ctx http.Context) error {
		var in service.AdminResetPasswordRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminResetPwd)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.ResetPassword(c, req.(*service.AdminResetPasswordRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}

// 名单上传限制：Nginx 前端模板为 4m，后端允许 5MB 以内由解析层再校验。
const (
	rosterUploadMemoryLimit = 8 << 20
	rosterUploadMaxBytes    = 5 << 20
)

// requireAdminHTTPContext 校验当前请求是管理员（手写 handler 用）。
func requireAdminHTTPContext(ctx context.Context) (*authutil.Session, error) {
	sess, err := authutil.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, kerrors.Unauthorized("未登录", "请先登录")
	}
	if !sess.CanManageUsers() {
		return nil, kerrors.Forbidden("权限不足", "仅管理员可访问该接口")
	}
	return sess, nil
}

// ---------------------------------------------------------------- 二期 B6 班级管理

const (
	operationClassList        = "/api.user.v1.Class/List"
	operationAdminClassCreate = "/api.user.v1.AdminClass/Create"
	operationAdminClassUpdate = "/api.user.v1.AdminClass/Update"
	operationAdminClassDelete = "/api.user.v1.AdminClass/Delete"
	operationAdminClassMerge  = "/api.user.v1.AdminClass/Merge"
)

// registerClassHTTPServer 注册二期 B6 班级管理接口（spec §4.3 / R13）：
//   - GET  /v1/user/classes                 staff（教师/助教/管理员）读 active 班级，给任务 targets 下拉/后台页；
//   - POST /v1/user/admin/classes/create    管理员新建（同名已归档班级会恢复）；
//   - POST /v1/user/admin/classes/update    管理员改名/更新字段（class_id 不变，用户自动跟随）；
//   - POST /v1/user/admin/classes/delete    管理员软删（archived），有成员引用 409；
//   - POST /v1/user/admin/classes/merge     管理员合并（迁移成员后归档源班，仅同类型）。
//
// v1 起不再提供「设置当前学期」接口（无学期维度）。
//
// 权限在 service 层按 auth.Session 能力方法判定（List=IsStaff，写=CanManageUsers）。
func registerClassHTTPServer(s *http.Server, srv *service.ClassService) {
	if srv == nil {
		return
	}
	r := s.Route("/")

	r.GET("/v1/user/classes", func(ctx http.Context) error {
		var in service.ClassListRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationClassList)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.List(c, req.(*service.ClassListRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	r.POST("/v1/user/admin/classes/create", func(ctx http.Context) error {
		var in service.AdminClassCreateRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminClassCreate)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Create(c, req.(*service.AdminClassCreateRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	r.POST("/v1/user/admin/classes/update", func(ctx http.Context) error {
		var in service.AdminClassUpdateRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminClassUpdate)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Update(c, req.(*service.AdminClassUpdateRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	r.POST("/v1/user/admin/classes/delete", func(ctx http.Context) error {
		var in service.AdminClassDeleteRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminClassDelete)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Delete(c, req.(*service.AdminClassDeleteRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	r.POST("/v1/user/admin/classes/merge", func(ctx http.Context) error {
		var in service.AdminClassMergeRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminClassMerge)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Merge(c, req.(*service.AdminClassMergeRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

}

// ---------------------------------------------------------------- 二期 B2 团队（申请制）

// registerTeamHTTPServer 注册团队申请制接口（spec §7.5）：
//   - 读：list/detail/my/applications/badge（登录即可，教师只读也能看）
//   - 写：create/apply/apply/review/member/remove/leave/owner/transfer/disband/update（组长/申请人）
//   - 红点：applications/viewed 清「我的申请结果」未读
//   - 后台治理：admin/team/list、admin/team/disband、admin/team/member/remove（仅管理员，供 B6 包装）
//
// 每个 handler 必须先 http.SetOperation 再挂中间件（与既有手写路由一致）；
// 团队接口全部要求登录（不进 cmd/server 的白名单）。
func registerTeamHTTPServer(s *http.Server, srv *service.TeamService) {
	r := s.Route("/")

	// GET /v1/user/team/list?keyword=&sort=&page=&pageSize=
	r.GET("/v1/user/team/list", func(ctx http.Context) error {
		var in service.TeamListRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamList)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.List(c, req.(*service.TeamListRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/team/detail?id=
	r.GET("/v1/user/team/detail", func(ctx http.Context) error {
		var in service.TeamDetailRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamDetail)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Detail(c, req.(*service.TeamDetailRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/team/of-user?userId=：他人主页展示「当前团队」只读映射（仅 id/name）
	r.GET("/v1/user/team/of-user", func(ctx http.Context) error {
		var in service.TeamOfUserRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamOfUser)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.OfUser(c, req.(*service.TeamOfUserRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/team/my：我的团队 + 我的申请状态
	r.GET("/v1/user/team/my", func(ctx http.Context) error {
		http.SetOperation(ctx, operationTeamMy)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			return srv.My(c)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/team/applications?page=&pageSize=：我的申请列表（含结果）
	r.GET("/v1/user/team/applications", func(ctx http.Context) error {
		var in service.TeamApplicationsRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamApplications)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Applications(c, req.(*service.TeamApplicationsRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/applications/viewed：清红点（applicationIds 为空 = 全部未读）
	r.POST("/v1/user/team/applications/viewed", func(ctx http.Context) error {
		var in service.TeamApplicationsViewedRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamApplicationsViewed)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.MarkApplicationsViewed(c, req.(*service.TeamApplicationsViewedRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/team/badge：侧栏团队红点（组长待审批 / 学生申请结果未读）
	r.GET("/v1/user/team/badge", func(ctx http.Context) error {
		http.SetOperation(ctx, operationTeamBadge)
		h := ctx.Middleware(func(c context.Context, _ interface{}) (interface{}, error) {
			return srv.Badge(c)
		})
		out, err := h(ctx, nil)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/create
	r.POST("/v1/user/team/create", func(ctx http.Context) error {
		var in service.TeamCreateRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamCreate)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Create(c, req.(*service.TeamCreateRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/apply
	r.POST("/v1/user/team/apply", func(ctx http.Context) error {
		var in service.TeamApplyRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamApply)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Apply(c, req.(*service.TeamApplyRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/apply/review：组长审批（approve=true/false）
	r.POST("/v1/user/team/apply/review", func(ctx http.Context) error {
		var in service.TeamReviewRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamReview)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Review(c, req.(*service.TeamReviewRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/member/remove：组长移出成员
	r.POST("/v1/user/team/member/remove", func(ctx http.Context) error {
		var in service.TeamMemberRemoveRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamRemoveMember)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.RemoveMember(c, req.(*service.TeamMemberRemoveRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/leave：成员退出（组长需先转让）
	r.POST("/v1/user/team/leave", func(ctx http.Context) error {
		var in service.TeamLeaveRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamLeave)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Leave(c, req.(*service.TeamLeaveRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/owner/transfer：转让组长
	r.POST("/v1/user/team/owner/transfer", func(ctx http.Context) error {
		var in service.TeamTransferRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamTransferOwner)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Transfer(c, req.(*service.TeamTransferRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/disband：解散（二次确认 confirmName=当前队名）
	r.POST("/v1/user/team/disband", func(ctx http.Context) error {
		var in service.TeamDisbandRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamDisband)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Disband(c, req.(*service.TeamDisbandRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/team/update：改队名/简介/公告（指针字段=未传不改）
	r.POST("/v1/user/team/update", func(ctx http.Context) error {
		var in service.TeamUpdateRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationTeamUpdate)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.Update(c, req.(*service.TeamUpdateRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// GET /v1/user/admin/team/list：管理员后台团队列表（含 disbanded）
	r.GET("/v1/user/admin/team/list", func(ctx http.Context) error {
		var in service.AdminTeamListRequest
		if err := ctx.BindQuery(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminTeamList)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.AdminList(c, req.(*service.AdminTeamListRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/admin/team/disband：管理员强制解散
	r.POST("/v1/user/admin/team/disband", func(ctx http.Context) error {
		var in service.AdminTeamDisbandRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminTeamDisband)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.AdminDisband(c, req.(*service.AdminTeamDisbandRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})

	// POST /v1/user/admin/team/member/remove：管理员踢人（不能踢组长）
	r.POST("/v1/user/admin/team/member/remove", func(ctx http.Context) error {
		var in service.AdminTeamMemberRemoveRequest
		if err := ctx.Bind(&in); err != nil {
			return err
		}
		http.SetOperation(ctx, operationAdminTeamRemoveMember)
		h := ctx.Middleware(func(c context.Context, req interface{}) (interface{}, error) {
			return srv.AdminRemoveMember(c, req.(*service.AdminTeamMemberRemoveRequest))
		})
		out, err := h(ctx, &in)
		if err != nil {
			return err
		}
		return ctx.Result(200, out)
	})
}
