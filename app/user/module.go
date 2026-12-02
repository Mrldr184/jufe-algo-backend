package user

// app/user/module.go 是 user 模块对 cmd/server 暴露的唯一装配入口。
// Go 的 internal/ 可见性规则要求 cmd/server 不能直接 import app/user/internal/*，
// 因此由本文件在模块内部完成构造，只向外部暴露 *Module。

import (
	"context"
	"fmt"

	"cwxu-algo/app/common/conf"
	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/user/internal/biz"
	"cwxu-algo/app/user/internal/data"
	"cwxu-algo/app/user/internal/data/dal"
	"cwxu-algo/app/user/internal/server"
	"cwxu-algo/app/user/internal/service"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware"
	"github.com/go-kratos/kratos/v2/middleware/auth/jwt"
	"github.com/go-kratos/kratos/v2/middleware/selector"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	jwt2 "github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Module 是 user 模块的装配结果。
type Module struct {
	authService    *service.AuthService
	profileService *service.ProfileService
	groupService   *service.GroupService
	roleService    *service.RoleService
	messageService *service.MessageService
	bridge         *userBridge
}

// NewModule 使用进程内共享的 *gorm.DB / *redis.Client 构造 user 模块。
// coreBridge 由 core_data 模块提供（删除用户数据时必须走它）。
func NewModule(db *gorm.DB, rdb *redis.Client, confServer *conf.Server, coreBridge contracts.CoreBridge) (*Module, error) {
	if db == nil {
		return nil, fmt.Errorf("user.NewModule: db 为 nil")
	}
	if rdb == nil {
		return nil, fmt.Errorf("user.NewModule: rdb 为 nil")
	}
	if confServer == nil {
		return nil, fmt.Errorf("user.NewModule: server 配置为 nil")
	}
	if coreBridge == nil {
		return nil, fmt.Errorf("user.NewModule: coreBridge 为 nil")
	}

	dataSet := &data.Data{DB: db, RDB: rdb}
	profileDal := dal.NewProfileDal(dataSet)
	groupDal := dal.NewGroupDal(dataSet)
	messageDal := dal.NewMessageDal(dataSet)
	profileUseCase := biz.NewProfileUseCase(profileDal)
	groupUseCase := biz.NewGroupUseCase(groupDal)

	return &Module{
		authService: service.NewAuthService(dataSet, confServer),
		profileService: service.NewProfileService(
			profileDal, coreBridge, profileUseCase, db, rdb,
		),
		groupService:   service.NewGroupService(coreBridge, groupUseCase, groupDal),
		roleService:    service.NewRoleService(profileDal),
		messageService: service.NewMessageService(messageDal, profileDal),
		bridge:         newUserBridge(db),
	}, nil
}

// RegisterHTTP 把 user 模块全部 /v1/user/* 路由注册到单体唯一 HTTP Server。
func (m *Module) RegisterHTTP(s *khttp.Server) {
	server.BindServices(server.Services{
		Auth:    m.authService,
		Profile: m.profileService,
		Group:   m.groupService,
		Role:    m.roleService,
		Message: m.messageService,
	})
	server.RegisterHTTP(s)
}

// UserBridge 返回供 core_data / agent 进程内调用的用户能力。
func (m *Module) UserBridge() contracts.UserBridge {
	return m.bridge
}

// HTTPMiddleware 返回单体 HTTP Server 的 JWT 校验中间件（1B 替换为 Session 中间件）。
// 白名单与旧 user 服务保持一致：仅登录 / 注册匿名可达。
func HTTPMiddleware(jwtSecret []byte) middleware.Middleware {
	return selector.Server(jwt.Server(func(token *jwt2.Token) (interface{}, error) {
		return jwtSecret, nil
	},
		jwt.WithSigningMethod(jwt2.SigningMethodHS256),
		jwt.WithClaims(func() jwt2.Claims { return jwt2.MapClaims{} }),
	)).Match(newWhiteListMatcher()).Build()
}

func newWhiteListMatcher() selector.MatchFunc {
	whiteList := map[string]string{
		"/api.user.v1.Auth/Login":    "",
		"/api.user.v1.Auth/Register": "",
	}
	return func(ctx context.Context, operation string) bool {
		log.Info(operation)
		if _, ok := whiteList[operation]; ok {
			return false
		}
		return true
	}
}
