package user

// app/user/module.go 是 user 模块对 cmd/server 暴露的唯一装配入口。
// Go 的 internal/ 可见性规则要求 cmd/server 不能直接 import app/user/internal/*，
// 因此由本文件在模块内部完成构造，只向外部暴露 *Module。

import (
	"fmt"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/user/internal/biz"
	"jufe-algo/app/user/internal/data"
	"jufe-algo/app/user/internal/data/dal"
	"jufe-algo/app/user/internal/server"
	"jufe-algo/app/user/internal/service"

	"github.com/alexedwards/scs/v2"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 user 模块的装配结果。
type Module struct {
	authService    *service.AuthService
	profileService *service.ProfileService
	rosterService  *service.RosterService
	adminService   *service.AdminService
	roleService    *service.RoleService
	messageService *service.MessageService
	pluginService  *service.PluginAuthorizationService
	teamService    *service.TeamService
	classService   *service.ClassService
	bridge         *userBridge
}

// NewModule 使用进程内共享的 *gorm.DB / *redis.Client / *scs.SessionManager 构造 user 模块。
// coreBridge 由 core_data 模块提供（删除用户数据时必须走它）。
// 会话管理器由 cmd/server 统一构造（单体唯一），登录/登出/me 直接读写它。
func NewModule(db *gorm.DB, rdb *redis.Client, sm *scs.SessionManager, coreBridge contracts.CoreBridge) (*Module, error) {
	if db == nil {
		return nil, fmt.Errorf("user.NewModule: db 为 nil")
	}
	if rdb == nil {
		return nil, fmt.Errorf("user.NewModule: rdb 为 nil")
	}
	if sm == nil {
		return nil, fmt.Errorf("user.NewModule: sessionManager 为 nil")
	}
	if coreBridge == nil {
		return nil, fmt.Errorf("user.NewModule: coreBridge 为 nil")
	}

	dataSet := &data.Data{DB: db, RDB: rdb}
	profileDal := dal.NewProfileDal(dataSet)
	messageDal := dal.NewMessageDal(dataSet)
	pluginAuthDal := dal.NewPluginAuthorizationDal(dataSet)
	profileUseCase := biz.NewProfileUseCase(profileDal)

	return &Module{
		authService: service.NewAuthService(dataSet, sm),
		profileService: service.NewProfileService(
			profileDal, coreBridge, profileUseCase, db, rdb,
		),
		rosterService:  service.NewRosterService(dataSet),
		adminService:   service.NewAdminService(dataSet, profileDal),
		roleService:    service.NewRoleService(profileDal),
		messageService: service.NewMessageService(messageDal, profileDal),
		pluginService:  service.NewPluginAuthorizationService(dataSet, pluginSessionRevoker(coreBridge)),
		teamService:    service.NewTeamService(dataSet, coreBridge),
		classService:   service.NewClassService(dataSet, profileDal),
		bridge:         newUserBridge(db, pluginAuthDal),
	}, nil
}

// RegisterHTTP 把 user 模块全部 /v1/user/* 路由注册到单体唯一 HTTP Server。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	server.BindServices(server.Services{
		Auth:    m.authService,
		Profile: m.profileService,
		Roster:  m.rosterService,
		Admin:   m.adminService,
		Role:    m.roleService,
		Message: m.messageService,
		Plugin:  m.pluginService,
		Team:    m.teamService,
		Class:   m.classService,
	})
	server.RegisterHTTP(s)
}

// pluginSessionRevoker 把 core_data 的 CoreBridge 适配成插件服务需要的窄接口；
// 未实现时返回 nil（撤销仍会写 DB/Redis 标记，同步侧 fail-closed 兜底）。
func pluginSessionRevoker(coreBridge contracts.CoreBridge) service.ClientSyncSessionRevoker {
	if revoker, ok := coreBridge.(service.ClientSyncSessionRevoker); ok {
		return revoker
	}
	return nil
}

// UserBridge 返回供 core_data / agent 进程内调用的用户能力。
func (m *Module) UserBridge() contracts.UserBridge {
	return m.bridge
}
