package server

import (
	"context"
	"cwxu-algo/api/core/v1/bulletin"
	"cwxu-algo/api/core/v1/contest_log"
	"cwxu-algo/api/core/v1/spider"
	statistic2 "cwxu-algo/api/core/v1/statistic"
	"cwxu-algo/api/core/v1/submit_log"
	"cwxu-algo/app/common/conf"
	authutil "cwxu-algo/app/common/utils/auth"
	"cwxu-algo/app/core_data/internal/service"
	"encoding/json"
	nethttp "net/http"
	"strconv"
	"strings"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/auth/jwt"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/middleware/selector"
	"github.com/go-kratos/kratos/v2/transport/http"
	jwt2 "github.com/golang-jwt/jwt/v5"
)

func NewWhiteListMatcher() selector.MatchFunc {
	// 0B：core_data 不再保留匿名接口，白名单为空，所有路由统一经过 jwt.Server 验签。
	whiteList := map[string]string{}
	return func(ctx context.Context, operation string) bool {
		_, ok := whiteList[operation]
		return !ok
	}
}

// 手动路由（未由 proto 生成）的 operation 常量，供 selector / jwt 中间件识别。
const (
	operationStatisticPlatformPeriod   = "/v1/core/statistic/platform-period"
	operationStatisticTeamPeriod       = "/v1/core/statistic/team-period"
	operationStatisticExplanation      = "/v1/core/statistic/explanation"
	operationStatisticPlatformDetail   = "/v1/core/statistic/platform-detail"
	operationAchievementGlobalSnapshot = "/v1/core/achievement/global-snapshot"
	operationSpiderAudit               = "/v1/core/spider/audit"
	operationStatisticCacheStatus      = "/v1/core/statistic/cache-status"
	operationStatisticCacheClear       = "/v1/core/statistic/cache-clear"
	operationSpiderHealth              = "/v1/core/spider/health"
	operationSpiderRetry               = "/v1/core/spider/retry"
	operationSpiderRebuildAll          = "/v1/core/spider/rebuild-all"
	operationOperationLogs             = "/v1/core/operation-logs"
	operationSnapshot                  = "/v1/core/snapshot"
)

// NewHTTPServer new an HTTP server.
func NewHTTPServer(c *conf.Server, logger log.Logger, submitService *service.SubmitLogService, spiderService *service.SpiderService, statisticService *service.StatisticService, contestLogService *service.ContestLogService, bulletinService *service.BulletinService) *http.Server {
	jwtSecret, err := authutil.JWTSecretBytes(c)
	if err != nil {
		panic(err)
	}
	var opts = []http.ServerOption{
		http.Middleware(
			recovery.Recovery(),
			selector.Server(jwt.Server(func(token *jwt2.Token) (interface{}, error) {
				return jwtSecret, nil
			},
				jwt.WithSigningMethod(jwt2.SigningMethodHS256),
				jwt.WithClaims(func() jwt2.Claims { return jwt2.MapClaims{} }),
			)).Match(NewWhiteListMatcher()).Build(),
		),
	}
	if c.Http.Network != "" {
		opts = append(opts, http.Network(c.Http.Network))
	}
	if c.Http.Addr != "" {
		opts = append(opts, http.Address(c.Http.Addr))
	}
	if c.Http.Timeout != nil {
		opts = append(opts, http.Timeout(c.Http.Timeout.AsDuration()))
	}
	srv := http.NewServer(opts...)
	submit_log.RegisterSubmitHTTPServer(srv, submitService)
	spider.RegisterSpiderHTTPServer(srv, spiderService)
	statistic2.RegisterStatisticHTTPServer(srv, statisticService)
	contest_log.RegisterContestHTTPServer(srv, contestLogService)
	bulletin.RegisterBulletinHTTPServer(srv, bulletinService)
	registerStatisticExtraHTTPServer(srv, statisticService)
	registerSpiderExtraHTTPServer(srv, spiderService)
	return srv
}

// registerStatisticExtraHTTPServer 注册统计/成就/操作日志/快照等手动路由。
// 全部走 ctx.Middleware，经 recovery + jwt 中间件后再进入 service。
func registerStatisticExtraHTTPServer(s *http.Server, statisticService *service.StatisticService) {
	r := s.Route("/")
	r.GET("/v1/core/statistic/platform-period", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticPlatformPeriod)
		userId := int64(-1)
		if raw := ctx.Query().Get("userId"); raw != "" {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userId参数错误")
				return nil
			}
			userId = parsed
		}
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.PlatformPeriod(ctx, userId)
		})
		out, err := h(ctx, nil)
		w := ctx.Response()
		if err != nil {
			writeHTTPJSON(w, nil, err)
			return nil
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": out})
		return nil
	})
	r.GET("/v1/core/statistic/team-period", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticTeamPeriod)
		userIds, err := parseIntCSVQuery(ctx.Request(), "userIds")
		if err != nil || len(userIds) == 0 {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userIds参数错误")
			return nil
		}
		if len(userIds) > 100 {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "团队成员数量过多")
			return nil
		}
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.TeamPeriod(ctx, userIds)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/explanation", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticExplanation)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.Explanation(), nil
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/platform-detail", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticPlatformDetail)
		userId, err := parseIntQuery(ctx.Request(), "userId", 0)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userId参数错误")
			return nil
		}
		page, err := parseIntQuery(ctx.Request(), "page", 1)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "page参数错误")
			return nil
		}
		pageSize, err := parseIntQuery(ctx.Request(), "pageSize", 30)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "pageSize参数错误")
			return nil
		}
		platform := ctx.Query().Get("platform")
		mode := ctx.Query().Get("mode")
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.PlatformDetail(ctx, userId, platform, mode, page, pageSize)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/achievement/global-snapshot", func(ctx http.Context) error {
		http.SetOperation(ctx, operationAchievementGlobalSnapshot)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.GetAchievementGlobalSnapshot(ctx)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/spider/audit", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSpiderAudit)
		userId, err := parseIntQuery(ctx.Request(), "userId", 0)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userId参数错误")
			return nil
		}
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.SpiderAudit(ctx, userId)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/cache-status", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticCacheStatus)
		userId, err := parseIntQuery(ctx.Request(), "userId", -1)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userId参数错误")
			return nil
		}
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.CacheStatus(ctx, userId)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/statistic/cache-clear", func(ctx http.Context) error {
		http.SetOperation(ctx, operationStatisticCacheClear)
		var req struct {
			UserID int64 `json:"userId"`
		}
		_ = json.NewDecoder(ctx.Request().Body).Decode(&req)
		h := ctx.Middleware(func(ctx context.Context, in interface{}) (interface{}, error) {
			return statisticService.ClearCache(ctx, req.UserID)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/operation-logs", func(ctx http.Context) error {
		http.SetOperation(ctx, operationOperationLogs)
		page, err := parseIntQuery(ctx.Request(), "page", 1)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "page参数错误")
			return nil
		}
		pageSize, err := parseIntQuery(ctx.Request(), "pageSize", 30)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "pageSize参数错误")
			return nil
		}
		action := ctx.Query().Get("action")
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.OperationLogs(ctx, page, pageSize, action)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/snapshot", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSnapshot)
		userId, err := parseIntQuery(ctx.Request(), "userId", 0)
		if err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "userId参数错误")
			return nil
		}
		kind := ctx.Query().Get("kind")
		sourceHash := ctx.Query().Get("sourceHash")
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.GetFeatureSnapshot(ctx, userId, kind, sourceHash)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/snapshot", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSnapshot)
		var in service.SaveFeatureSnapshotRequest
		if err := json.NewDecoder(ctx.Request().Body).Decode(&in); err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "请求参数错误")
			return nil
		}
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return statisticService.SaveFeatureSnapshot(ctx, *req.(*service.SaveFeatureSnapshotRequest))
		})
		out, err := h(ctx, &in)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
}

// registerSpiderExtraHTTPServer 注册爬虫健康检查/重试/全量重建手动路由。
func registerSpiderExtraHTTPServer(s *http.Server, spiderService *service.SpiderService) {
	r := s.Route("/")
	r.GET("/v1/core/spider/health", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSpiderHealth)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return spiderService.Health(ctx)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/spider/retry", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSpiderRetry)
		var req struct {
			JobId int64 `json:"jobId"`
		}
		if err := json.NewDecoder(ctx.Request().Body).Decode(&req); err != nil {
			writeHTTPError(ctx.Response(), nethttp.StatusBadRequest, "请求参数错误")
			return nil
		}
		h := ctx.Middleware(func(ctx context.Context, in interface{}) (interface{}, error) {
			return spiderService.Retry(ctx, req.JobId)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/spider/rebuild-all", func(ctx http.Context) error {
		http.SetOperation(ctx, operationSpiderRebuildAll)
		h := ctx.Middleware(func(ctx context.Context, req interface{}) (interface{}, error) {
			return spiderService.RebuildAll(ctx)
		})
		out, err := h(ctx, nil)
		writeHTTPJSON(ctx.Response(), out, err)
		return nil
	})
}

func parseIntQuery(r *nethttp.Request, key string, fallback int64) (int64, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return fallback, nil
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseIntCSVQuery(r *nethttp.Request, key string) ([]int64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return nil, nil
	}
	seen := make(map[int64]bool)
	result := make([]int64, 0)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		value, err := strconv.ParseInt(part, 10, 64)
		if err != nil || value <= 0 {
			return nil, err
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, nil
}

func writeHTTPError(w nethttp.ResponseWriter, statusCode int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": statusCode, "message": message})
}

func writeHTTPJSON(w nethttp.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		statusCode := nethttp.StatusInternalServerError
		if se := kerrors.FromError(err); se != nil {
			statusCode = int(se.Code)
		}
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": statusCode, "message": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(data)
}
