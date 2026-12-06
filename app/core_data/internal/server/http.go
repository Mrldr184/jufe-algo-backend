package server

import (
	"context"
	"encoding/csv"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"jufe-algo/api/core/v1/bulletin"
	"jufe-algo/api/core/v1/contest_log"
	"jufe-algo/api/core/v1/spider"
	statistic2 "jufe-algo/api/core/v1/statistic"
	"jufe-algo/api/core/v1/submit_log"
	authutil "jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/service"
	nethttp "net/http"
	"strconv"
	"strings"
	"sync/atomic"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// 手动路由（未由 proto 生成）的 operation 常量，供 selector / 会话中间件识别。
const (
	operationStatisticPlatformPeriod = "/v1/core/statistic/platform-period"
	operationStatisticTeamPeriod     = "/v1/core/statistic/team-period"
	operationStatisticExplanation    = "/v1/core/statistic/explanation"
	operationStatisticPlatformDetail = "/v1/core/statistic/platform-detail"
	operationStatisticRanking        = "/v1/core/statistic/ranking"
	operationStatisticClassDetail    = "/v1/core/statistic/class-detail"
	operationStatisticClassTeams     = "/v1/core/statistic/class-teams"
	// C3：平台赛历（contest_calendar）查询，登录态、不进白名单。
	operationContestCalendar           = "/v1/core/contest/calendar"
	operationAchievementGlobalSnapshot = "/v1/core/achievement/global-snapshot"
	operationSpiderAudit               = "/v1/core/spider/audit"
	operationStatisticCacheStatus      = "/v1/core/statistic/cache-status"
	operationStatisticCacheClear       = "/v1/core/statistic/cache-clear"
	operationSpiderHealth              = "/v1/core/spider/health"
	operationSpiderRetry               = "/v1/core/spider/retry"
	operationSpiderRebuildAll          = "/v1/core/spider/rebuild-all"
	operationSpiderUnbind              = "/v1/core/spider/unbind"
	operationSpiderLuoguResolveUser    = "/v1/core/spider/luogu/resolve-user"
	operationOperationLogs             = "/v1/core/operation-logs"
	operationSnapshot                  = "/v1/core/snapshot"
	// 二期 B3 任务系统（手写路由，全部要求登录态；不新增登录白名单）。
	operationTaskList          = "/v1/core/task/list"
	operationTaskDetail        = "/v1/core/task/detail"
	operationTaskCreate        = "/v1/core/task/create"
	operationTaskUpdate        = "/v1/core/task/update"
	operationTaskArchive       = "/v1/core/task/archive"
	operationTaskManualCheck   = "/v1/core/task/manual-check"
	operationTaskStats         = "/v1/core/task/stats"
	operationTaskExport        = "/v1/core/task/export"
	operationTaskBadge         = "/v1/core/task/badge"
	operationTaskArchiveDetail = "/v1/core/task/archive/detail"
	// 二期 B7：班级/团队任务完成情况汇总（登录可读）。
	operationTaskTargetSummary = "/v1/core/task/target-summary"
	operationAdminTaskList     = "/v1/core/admin/task/list"
	// Phase 2：题目链接/题号批量解析（登录态，不进登录白名单）。
	operationProblemResolve = "/v1/core/problem/resolve"
)

// CoreServices 汇总 core_data 模块对外暴露的 HTTP 服务实现。
// 由 app/core_data/module.go 装配完成后交给 BindCoreServices，再由 RegisterHTTP 注册路由。
type CoreServices struct {
	SubmitLog       *service.SubmitLogService
	Spider          *service.SpiderService
	Statistic       *service.StatisticService
	ContestLog      *service.ContestLogService
	Bulletin        *service.BulletinService
	ClientSync      *service.ClientSyncService
	Task            *service.TaskService
	Culture         *service.CultureService
	ContestCalendar *service.ContestCalendarService
	Export          *service.ExportService
}

// boundCoreServices 保存模块装配好的 HTTP 服务集合，供单体启动时调用 RegisterHTTP 使用。
var boundCoreServices atomic.Pointer[CoreServices]

// BindCoreServices 登记 core_data 的 HTTP 服务集合；必须在 RegisterHTTP 之前调用。
// 它是 RegisterHTTP(s *khttp.Server) 固定签名下注入服务实例的唯一入口。
func BindCoreServices(services CoreServices) {
	boundCoreServices.Store(&services)
}

// RegisterHTTP 在单体唯一的 Kratos HTTP Server 上注册 core_data 的全部路由
// （proto 生成路由 + 全部手写路由，含新增的 POST /v1/core/spider/unbind），
// 路径与 1A 之前完全一致，供 app/core_data/module.go 调用。
//
// 中间件（recovery + Cookie 会话中间件）由 cmd/server 创建 Server 时统一挂载，本函数只负责路由注册。
func RegisterHTTP(s *khttp.Server) {
	services := boundCoreServices.Load()
	if services == nil {
		panic("core_data: 调用 server.RegisterHTTP 之前必须先 server.BindCoreServices(server.CoreServices{...})")
	}
	registerCoreHTTPRoutes(s, *services)
}

// registerCoreHTTPRoutes 注册 proto 生成路由与全部手写路由。
func registerCoreHTTPRoutes(s *khttp.Server, services CoreServices) {
	submit_log.RegisterSubmitHTTPServer(s, services.SubmitLog)
	spider.RegisterSpiderHTTPServer(s, services.Spider)
	statistic2.RegisterStatisticHTTPServer(s, services.Statistic)
	contest_log.RegisterContestHTTPServer(s, services.ContestLog)
	bulletin.RegisterBulletinHTTPServer(s, services.Bulletin)
	registerStatisticExtraHTTPServer(s, services.Statistic)
	registerSpiderExtraHTTPServer(s, services.Spider)
	registerClientSyncHTTPServer(s, services.ClientSync)
	registerTaskHTTPServer(s, services.Task)
	registerCultureHTTPServer(s, services.Culture)
	registerContestCalendarHTTPServer(s, services.ContestCalendar)
	registerExportHTTPServer(s, services.Export)
}

// registerStatisticExtraHTTPServer 注册统计/成就/操作日志/快照等手动路由。
//
// 全部参数解析都放在 ctx.Middleware(...) 回调内部：未登录时 Cookie 会话中间件先返回 401，
// 不会因为非法参数提前返回 400；解析/解码过程中即便 panic 也处在 recovery 中间件保护范围内。
func registerStatisticExtraHTTPServer(s *khttp.Server, statisticService *service.StatisticService) {
	r := s.Route("/")
	r.GET("/v1/core/statistic/platform-period", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticPlatformPeriod)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userId, err := parseQueryInt64(c, "userId", -1)
			if err != nil {
				return nil, err
			}
			return statisticService.PlatformPeriod(ctx, userId)
		})
		out, err := h(c, nil)
		w := c.Response()
		if err != nil {
			writeHTTPJSON(w, nil, err)
			return nil
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": out})
		return nil
	})
	r.GET("/v1/core/statistic/team-period", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticTeamPeriod)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userIds, err := parseQueryInt64CSV(c, "userIds")
			if err != nil || len(userIds) == 0 {
				return nil, kerrors.BadRequest("参数错误", "userIds参数错误")
			}
			if len(userIds) > 100 {
				return nil, kerrors.BadRequest("参数错误", "团队成员数量过多")
			}
			return statisticService.TeamPeriod(ctx, userIds)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/explanation", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticExplanation)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return statisticService.Explanation(), nil
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/platform-detail", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticPlatformDetail)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userId, err := parseQueryInt64(c, "userId", 0)
			if err != nil {
				return nil, err
			}
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 30)
			if err != nil {
				return nil, err
			}
			platform := c.Query().Get("platform")
			mode := c.Query().Get("mode")
			return statisticService.PlatformDetail(ctx, userId, platform, mode, page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/ranking", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticRanking)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			mode := c.Query().Get("mode")
			sortWindow := c.Query().Get("sort")
			classID, err := parseQueryInt64(c, "classId", 0)
			if err != nil {
				return nil, err
			}
			teamID, err := parseQueryInt64(c, "teamId", 0)
			if err != nil {
				return nil, err
			}
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return statisticService.Ranking(ctx, mode, sortWindow, classID, teamID, page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/class-detail", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticClassDetail)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			classID, err := parseQueryInt64(c, "classId", 0)
			if err != nil {
				return nil, err
			}
			return statisticService.ClassDetail(ctx, classID)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/class-teams", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticClassTeams)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			classID, err := parseQueryInt64(c, "classId", 0)
			if err != nil {
				return nil, err
			}
			return statisticService.ClassTeams(ctx, classID)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/achievement/global-snapshot", func(c khttp.Context) error {
		khttp.SetOperation(c, operationAchievementGlobalSnapshot)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return statisticService.GetAchievementGlobalSnapshot(ctx)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/spider/audit", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderAudit)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userId, err := parseQueryInt64(c, "userId", 0)
			if err != nil {
				return nil, err
			}
			return statisticService.SpiderAudit(ctx, userId)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/statistic/cache-status", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticCacheStatus)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userId, err := parseQueryInt64(c, "userId", -1)
			if err != nil {
				return nil, err
			}
			return statisticService.CacheStatus(ctx, userId)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/statistic/cache-clear", func(c khttp.Context) error {
		khttp.SetOperation(c, operationStatisticCacheClear)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var req struct {
				UserID int64 `json:"userId"`
			}
			// 空 body 视为清全站缓存（userId=0），保持 1A 之前的行为。
			if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil && !stderrors.Is(err, io.EOF) {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return statisticService.ClearCache(ctx, req.UserID)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/operation-logs", func(c khttp.Context) error {
		khttp.SetOperation(c, operationOperationLogs)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 30)
			if err != nil {
				return nil, err
			}
			action := c.Query().Get("action")
			return statisticService.OperationLogs(ctx, page, pageSize, action)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/snapshot", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSnapshot)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			userId, err := parseQueryInt64(c, "userId", 0)
			if err != nil {
				return nil, err
			}
			kind := c.Query().Get("kind")
			sourceHash := c.Query().Get("sourceHash")
			return statisticService.GetFeatureSnapshot(ctx, userId, kind, sourceHash)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/snapshot", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSnapshot)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.SaveFeatureSnapshotRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return statisticService.SaveFeatureSnapshot(ctx, in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
}

// registerSpiderExtraHTTPServer 注册爬虫健康检查/重试/全量重建/解绑手动路由。
func registerSpiderExtraHTTPServer(s *khttp.Server, spiderService *service.SpiderService) {
	r := s.Route("/")
	r.GET("/v1/core/spider/health", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderHealth)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return spiderService.Health(ctx)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/spider/retry", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderRetry)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var req struct {
				JobId int64 `json:"jobId"`
			}
			if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return spiderService.Retry(ctx, req.JobId)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/spider/rebuild-all", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderRebuildAll)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return spiderService.RebuildAll(ctx)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	// 解绑：本人或教练/管理员可调（权限在 service.Unbind 内校验）。
	// 支持 JSON body {"userId":1,"platform":"CodeForces"}，缺省字段回退 query 参数。
	r.POST("/v1/core/spider/unbind", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderUnbind)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.UnbindRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil && !stderrors.Is(err, io.EOF) {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			if in.Platform == "" {
				in.Platform = c.Query().Get("platform")
			}
			if in.UserID <= 0 {
				userId, err := parseQueryInt64(c, "userId", 0)
				if err != nil {
					return nil, err
				}
				in.UserID = userId
			}
			return spiderService.Unbind(ctx, in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	// 洛谷用户名/UID 解析：登录态保护，供前端绑定预览与校验。
	r.GET("/v1/core/spider/luogu/resolve-user", func(c khttp.Context) error {
		khttp.SetOperation(c, operationSpiderLuoguResolveUser)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return spiderService.ResolveLuoguUser(ctx, c.Query().Get("query"))
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
}

// parseQueryInt64 读取整型 query 参数，解析失败返回 400 参数错误。
// 只允许在 ctx.Middleware(...) 回调内部调用，确保未登录时先返回 401。
func parseQueryInt64(c khttp.Context, key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(c.Query().Get(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, kerrors.BadRequest("参数错误", key+"参数错误")
	}
	return value, nil
}

// parseQueryInt64CSV 读取逗号分隔的 id 列表 query 参数（去重、要求正整数）。
func parseQueryInt64CSV(c khttp.Context, key string) ([]int64, error) {
	raw := strings.TrimSpace(c.Query().Get(key))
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
			return nil, kerrors.BadRequest("参数错误", key+"参数错误")
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, nil
}

// genericInternalErrorMessage 是对外统一的内部错误文案（SEC-17）：原始错误文本只进日志。
const genericInternalErrorMessage = "服务器内部错误，请稍后重试"

// writeHTTPJSON 统一写出 JSON 响应（手动路由专用）：
//   - kratos 语义错误：沿用其 HTTP code 与已脱敏 message；
//   - 非 kratos 错误（可能夹带 DB/内部细节，如 sql 错误原文）：记内部日志并返回 500 通用文案，
//     绝不把 err.Error() 写进响应体（SEC-17）。
func writeHTTPJSON(w nethttp.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		statusCode := nethttp.StatusInternalServerError
		message := genericInternalErrorMessage
		var kerr *kerrors.Error
		if stderrors.As(err, &kerr) {
			if kerr.Code >= 400 && kerr.Code <= 599 {
				statusCode = int(kerr.Code)
			}
			if kerr.Message != "" {
				message = kerr.Message
			}
		} else {
			log.Errorf("core_data http: non-kratos error: %v", err)
		}
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": statusCode, "message": message})
		return
	}
	_ = json.NewEncoder(w).Encode(data)
}

// registerClientSyncHTTPServer 注册阶段 2 浏览器插件同步的 3 个无 Cookie 接口：
//   - POST /v1/core/spider/luogu-sync/start    Header X-Jufe-Plugin-Token
//   - GET  /v1/core/spider/luogu-sync/status   Header X-Jufe-Sync-Session
//   - POST /v1/core/spider/luogu-sync/page     Header X-Jufe-Sync-Session
//
// 三个 operation 已在 cmd/server 的登录白名单（恰好 7 项）里；start/page 的 CSRF 精确豁免
// 见 cmd/server/app.go 的 csrfBypassPatterns（写后端真实 /v1/... 路径）。
func registerClientSyncHTTPServer(s *khttp.Server, clientSync *service.ClientSyncService) {
	r := s.Route("/")
	r.POST("/v1/core/spider/luogu-sync/start", func(c khttp.Context) error {
		khttp.SetOperation(c, authutil.OperationClientSyncStart)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			token := c.Request().Header.Get(service.ClientSyncPluginTokenHeader)
			var in service.ClientSyncStartRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return clientSync.Start(ctx, token, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.GET("/v1/core/spider/luogu-sync/status", func(c khttp.Context) error {
		khttp.SetOperation(c, authutil.OperationClientSyncStatus)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			session := c.Request().Header.Get(service.ClientSyncSessionHeader)
			return clientSync.Status(ctx, session)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
	r.POST("/v1/core/spider/luogu-sync/page", func(c khttp.Context) error {
		khttp.SetOperation(c, authutil.OperationClientSyncPage)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			session := c.Request().Header.Get(service.ClientSyncSessionHeader)
			var in service.ClientSyncPageRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return clientSync.Page(ctx, session, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
}

// registerTaskHTTPServer 注册二期 B3 任务系统的 12 个手写路由（全部登录态，不进白名单）：
//
//	GET  /v1/core/task/list            我收到的 / 我布置的
//	GET  /v1/core/task/detail          任务详情（items/targets/我的进度）
//	POST /v1/core/task/create          建任务（多 targets + 三类 item）
//	POST /v1/core/task/update          修改 = 旧任务归档 + 新建任务
//	POST /v1/core/task/archive         归档（写快照）
//	POST /v1/core/task/manual-check    人工确认/覆盖（撤销后回自动判定）
//	GET  /v1/core/task/stats           完成率/未完成名单/分项/分对象
//	GET  /v1/core/task/export          CSV 流（UTF-8 BOM）
//	GET  /v1/core/task/badge           未完成红点（排除自建/归档）
//	GET  /v1/core/task/target-summary  班级/团队任务完成情况汇总（B7；登录可读，60s 缓存）
//	GET  /v1/core/task/archive/detail  归档快照（转班/离校后旧记录可查）
//	GET  /v1/core/admin/task/list      后台全站任务（管理员）
//
// 参数解析全部放在 ctx.Middleware(...) 回调内部：未登录时 Cookie 会话中间件先返回 401。
func registerTaskHTTPServer(s *khttp.Server, taskService *service.TaskService) {
	if taskService == nil {
		return
	}
	r := s.Route("/")

	r.GET("/v1/core/task/list", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskList)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return taskService.List(ctx, &service.TaskListRequest{
				Scope:    c.Query().Get("scope"),
				Status:   c.Query().Get("status"),
				Page:     page,
				PageSize: pageSize,
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/task/detail", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskDetail)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			taskID, err := parseQueryInt64(c, "id", 0)
			if err != nil {
				return nil, err
			}
			return taskService.Detail(ctx, &service.TaskDetailRequest{ID: taskID})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/task/create", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskCreate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.TaskCreateRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return taskService.Create(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/task/update", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskUpdate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.TaskUpdateRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return taskService.Update(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/task/archive", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskArchive)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.TaskArchiveRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil && !stderrors.Is(err, io.EOF) {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return taskService.Archive(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/task/manual-check", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskManualCheck)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.TaskManualCheckRequest
			if err := json.NewDecoder(c.Request().Body).Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return taskService.ManualCheck(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/task/stats", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskStats)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			taskID, err := parseQueryInt64(c, "taskId", 0)
			if err != nil {
				return nil, err
			}
			targetID, err := parseQueryInt64(c, "targetId", 0)
			if err != nil {
				return nil, err
			}
			return taskService.Stats(ctx, &service.TaskStatsRequest{
				TaskID:     taskID,
				TargetType: c.Query().Get("targetType"),
				TargetID:   targetID,
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/task/export", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskExport)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			taskID, err := parseQueryInt64(c, "taskId", 0)
			if err != nil {
				return nil, err
			}
			targetID, err := parseQueryInt64(c, "targetId", 0)
			if err != nil {
				return nil, err
			}
			return taskService.Export(ctx, &service.TaskExportRequest{
				TaskID:     taskID,
				TargetType: c.Query().Get("targetType"),
				TargetID:   targetID,
			})
		})
		out, err := h(c, nil)
		if err != nil {
			writeHTTPJSON(c.Response(), nil, err)
			return nil
		}
		export, ok := out.(*service.TaskExportData)
		if !ok || export == nil {
			writeHTTPJSON(c.Response(), nil, kerrors.InternalServer("导出失败", "服务器内部错误，请稍后重试"))
			return nil
		}
		w := c.Response()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", export.Filename))
		w.Header().Set("Cache-Control", "no-store")
		// UTF-8 BOM：Excel 直接双击打开不乱码（spec §8.6）。
		if _, writeErr := w.Write([]byte{0xEF, 0xBB, 0xBF}); writeErr != nil {
			return nil
		}
		writer := csv.NewWriter(w)
		if writeErr := writer.Write(export.Header); writeErr != nil {
			log.Errorf("core_data task export: 写 CSV 表头失败: %v", writeErr)
			return nil
		}
		for i := range export.Rows {
			if writeErr := writer.Write(export.Rows[i]); writeErr != nil {
				log.Errorf("core_data task export: 写 CSV 行失败 row=%d: %v", i, writeErr)
				return nil
			}
			writer.Flush()
		}
		writer.Flush()
		return nil
	})

	r.GET("/v1/core/task/badge", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskBadge)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return taskService.Badge(ctx)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/task/target-summary", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskTargetSummary)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			targetType := c.Query().Get("targetType")
			targetID, err := parseQueryInt64(c, "targetId", 0)
			if err != nil {
				return nil, err
			}
			return taskService.TargetSummary(ctx, &service.TaskTargetSummaryRequest{
				TargetType: targetType,
				TargetID:   targetID,
				Status:     c.Query().Get("status"),
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/task/archive/detail", func(c khttp.Context) error {
		khttp.SetOperation(c, operationTaskArchiveDetail)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			taskID, err := parseQueryInt64(c, "id", 0)
			if err != nil {
				return nil, err
			}
			return taskService.ArchiveDetail(ctx, &service.TaskArchiveDetailRequest{ID: taskID})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/admin/task/list", func(c khttp.Context) error {
		khttp.SetOperation(c, operationAdminTaskList)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return taskService.AdminList(ctx, &service.TaskAdminListRequest{
				Status:   c.Query().Get("status"),
				Keyword:  c.Query().Get("keyword"),
				Page:     page,
				PageSize: pageSize,
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	// Phase 2：批量解析题目链接/题号（前端「粘贴链接自动填充」用；登录态、不进白名单）。
	r.POST("/v1/core/problem/resolve", func(c khttp.Context) error {
		khttp.SetOperation(c, operationProblemResolve)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.ResolveProblemRequest
			decoder := json.NewDecoder(nethttp.MaxBytesReader(c.Response(), c.Request().Body, 16<<10))
			if err := decoder.Decode(&in); err != nil {
				return nil, kerrors.BadRequest("参数错误", "请求参数错误")
			}
			return taskService.ResolveProblem(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
}

// registerContestCalendarHTTPServer 注册 C3 平台赛历查询路由（登录态；不进登录白名单）。
//
// 参数解析全部放在 ctx.Middleware(...) 回调内部：未登录时 Cookie 会话中间件先返回 401，
// 不会被非法参数抢先返回 400；参数合法性（phase/platform/limit/offset/from/to）由
// service.NormalizeContestCalendarQuery 统一校验并返回 400。
func registerContestCalendarHTTPServer(s *khttp.Server, calendarService *service.ContestCalendarService) {
	r := s.Route("/")
	r.GET("/v1/core/contest/calendar", func(c khttp.Context) error {
		khttp.SetOperation(c, operationContestCalendar)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			from, err := parseQueryInt64(c, "from", 0)
			if err != nil {
				return nil, err
			}
			to, err := parseQueryInt64(c, "to", 0)
			if err != nil {
				return nil, err
			}
			limit, err := parseQueryInt64(c, "limit", 50)
			if err != nil {
				return nil, err
			}
			offset, err := parseQueryInt64(c, "offset", 0)
			if err != nil {
				return nil, err
			}
			return calendarService.List(ctx, service.ContestCalendarQuery{
				From:        from,
				To:          to,
				PlatformCSV: c.Query().Get("platform"),
				Phase:       c.Query().Get("phase"),
				Limit:       limit,
				Offset:      offset,
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})
}
