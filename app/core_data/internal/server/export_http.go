package server

// 导出功能的手写 HTTP handler（03 §6；PR1 同步单人导出 + PR2 异步 ZIP / 状态 / 列表 / 下载）。
//
// 独立成文件是为了让 http.go 的改动收敛到「CoreServices 注入 + 一行注册」：
// 所有导出路由（含 PR2 的 4 条异步路由）都在 registerExportHTTPServer 内注册。
//
// 鉴权全部在 ctx.Middleware(...) 回调内部完成：未登录时 Cookie 会话中间件先返回 401，
// 不会被非法参数抢先返回 400；参数合法性由 service 层统一校验。
// 错误统一走 writeExportJSONError：业务码 40001/40301/... 与 HTTP 状态码分离（401 等中间件
// 错误回落 writeHTTPJSON 的统一脱敏规则）。

import (
	"context"
	"encoding/json"
	stderrors "errors"
	nethttp "net/http"
	"strconv"
	"strings"

	"jufe-algo/app/core_data/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// 导出路由 operation（登录态、不进登录白名单）。
const (
	operationExportRecords = "/v1/core/export/records"
	operationExportJob     = "/v1/core/export/job"
	operationExportJobFile = "/v1/core/export/job/file"
	operationExportJobs    = "/v1/core/export/jobs"
)

// exportRequestMaxBytes 是异步导出创建请求体上限（只有 scope/targetId/时间/平台/格式，16KB 足够）。
const exportRequestMaxBytes = 16 << 10

// registerExportHTTPServer 注册导出相关手写路由 5 条：
//
//	GET  /v1/core/export/records     同步单人导出（CSV/TXT）
//	POST /v1/core/export/job         班级/队伍异步导出（202 + jobId）
//	GET  /v1/core/export/job         任务状态（仅发起人）
//	GET  /v1/core/export/job/file    下载 ZIP（仅发起人，24h 内）
//	GET  /v1/core/export/jobs        我的导出列表（24h 内，仅发起人）
func registerExportHTTPServer(s *khttp.Server, exportService *service.ExportService) {
	if exportService == nil {
		return
	}
	r := s.Route("/")

	r.GET("/v1/core/export/records", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportRecords)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			from, err := exportQueryInt64(c, "from", 0)
			if err != nil {
				return nil, err
			}
			to, err := exportQueryInt64(c, "to", 0)
			if err != nil {
				return nil, err
			}
			userID, err := exportQueryInt64(c, "userId", 0)
			if err != nil {
				return nil, err
			}
			onlyAc, err := parseQueryBool(c, "onlyAc", false)
			if err != nil {
				return nil, err
			}
			return exportService.ExportRecords(ctx, &service.ExportRecordsRequest{
				Scope:        c.Query().Get("scope"),
				UserID:       userID,
				From:         from,
				To:           to,
				PlatformsCSV: c.Query().Get("platforms"),
				OnlyAc:       onlyAc,
				Format:       c.Query().Get("format"),
			})
		})
		out, err := h(c, nil)
		if err != nil {
			writeExportJSONError(c.Response(), err)
			return nil
		}
		file, ok := out.(*service.ExportFile)
		if !ok || file == nil {
			writeExportJSONError(c.Response(), kerrors.InternalServer("导出失败", "导出失败，请稍后重试"))
			return nil
		}
		w := c.Response()
		w.Header().Set("Content-Type", file.ContentType)
		w.Header().Set("Content-Disposition", file.ContentDisposition())
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Jufe-Export-Rows", strconv.Itoa(file.Rows))
		w.Header().Set("X-Jufe-Export-Students", strconv.Itoa(file.Students))
		if _, writeErr := w.Write(file.Content); writeErr != nil {
			log.Errorf("core_data export records: 写响应正文失败: %v", writeErr)
		}
		return nil
	})

	r.POST("/v1/core/export/job", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportJob)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.ExportCreateJobRequest
			decoder := json.NewDecoder(nethttp.MaxBytesReader(c.Response(), c.Request().Body, exportRequestMaxBytes))
			if err := decoder.Decode(&in); err != nil {
				return nil, service.NewExportParamError("请求体解析失败")
			}
			return exportService.CreateJob(ctx, &in)
		})
		out, err := h(c, nil)
		if err != nil {
			writeExportJSONError(c.Response(), err)
			return nil
		}
		writeExportJSON(c.Response(), nethttp.StatusAccepted, out)
		return nil
	})

	r.GET("/v1/core/export/job", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportJob)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return exportService.GetJob(ctx, c.Query().Get("id"))
		})
		out, err := h(c, nil)
		if err != nil {
			writeExportJSONError(c.Response(), err)
			return nil
		}
		writeExportJSON(c.Response(), nethttp.StatusOK, out)
		return nil
	})

	r.GET("/v1/core/export/job/file", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportJobFile)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return exportService.OpenJobFile(ctx, c.Query().Get("id"))
		})
		out, err := h(c, nil)
		if err != nil {
			writeExportJSONError(c.Response(), err)
			return nil
		}
		download, ok := out.(*service.ExportDownload)
		if !ok || download == nil || download.File == nil {
			writeExportJSONError(c.Response(), kerrors.InternalServer("导出失败", "导出失败，请稍后重试"))
			return nil
		}
		defer func() {
			if closeErr := download.File.Close(); closeErr != nil {
				log.Warnf("core_data export download: 关闭文件失败: %v", closeErr)
			}
		}()
		w := c.Response()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", download.ContentDisposition())
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// http.ServeContent 负责 Content-Length / Range / 流式返回（03 §6.3/§7.9）。
		nethttp.ServeContent(w, c.Request(), "", download.ModTime, download.File)
		return nil
	})

	r.GET("/v1/core/export/jobs", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportJobs)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			limit, err := exportQueryInt64(c, "limit", 0)
			if err != nil {
				return nil, err
			}
			return exportService.ListJobs(ctx, limit)
		})
		out, err := h(c, nil)
		if err != nil {
			writeExportJSONError(c.Response(), err)
			return nil
		}
		writeExportJSON(c.Response(), nethttp.StatusOK, out)
		return nil
	})
}

// writeExportJSON 写出导出接口成功响应（POST 202 / GET 200）；不参与任何缓存。
func writeExportJSON(w nethttp.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeExportJSONError 写出导出接口错误：ExportError 按 HTTPStatus/Code/Message 输出 {code,message}，
// 其他错误（会话中间件的 401 等 kratos 错误）沿用 writeHTTPJSON 的统一脱敏规则。
func writeExportJSONError(w nethttp.ResponseWriter, err error) {
	var exportErr *service.ExportError
	if stderrors.As(err, &exportErr) && exportErr != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if exportErr.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(exportErr.RetryAfter))
		}
		w.WriteHeader(exportErr.HTTPStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    exportErr.Code,
			"message": exportErr.Message,
		})
		return
	}
	writeHTTPJSON(w, nil, err)
}

// exportQueryInt64 解析整型 query 参数；失败统一包装为导出业务错误 40001
// （不包装会退化成 kratos 400，body code=HTTP 状态码，破坏导出错误码契约）。
func exportQueryInt64(c khttp.Context, key string, fallback int64) (int64, error) {
	value, err := parseQueryInt64(c, key, fallback)
	if err != nil {
		return 0, wrapExportQueryParamError(key)
	}
	return value, nil
}

// parseQueryBool 读取布尔 query 参数（缺省回退 fallback）；接受 strconv.ParseBool 的写法
// （1/0/t/f/true/false/TRUE/FALSE/True/False），非法值包装为导出业务错误 40001。
// 与其他手写路由一致，只允许在 ctx.Middleware(...) 回调内部调用。
func parseQueryBool(c khttp.Context, key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(c.Query().Get(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, wrapExportQueryParamError(key)
	}
	return value, nil
}

// wrapExportQueryParamError 把 query 参数解析失败包装成 40001（保持 {code,message} 业务码契约）。
func wrapExportQueryParamError(key string) *service.ExportError {
	return service.NewExportParamError(key + " 参数错误")
}
