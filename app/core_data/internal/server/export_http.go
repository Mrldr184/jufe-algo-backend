package server

// 导出功能的手写 HTTP handler（03 §6.1/§6.2；PR1 只有同步单人导出 1 条路由）。
//
// 独立成文件是为了让 http.go 的改动收敛到「CoreServices 注入 + 一行注册」，
// 后续 PR2 的 4 条异步路由也直接加在这里。
//
// 鉴权全部在 ctx.Middleware(...) 回调内部完成：未登录时 Cookie 会话中间件先返回 401，
// 不会被非法参数抢先返回 400；参数合法性由 service.normalizeExportQuery 统一校验。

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

// operationExportRecords 是同步单人导出的 operation（登录态、不进登录白名单）。
const operationExportRecords = "/v1/core/export/records"

// registerExportHTTPServer 注册导出相关手写路由。
// PR1 只注册同步单人导出；班级/队伍异步 ZIP 的 4 条路由在 PR2 追加。
func registerExportHTTPServer(s *khttp.Server, exportService *service.ExportService) {
	if exportService == nil {
		return
	}
	r := s.Route("/")
	r.GET("/v1/core/export/records", func(c khttp.Context) error {
		khttp.SetOperation(c, operationExportRecords)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			from, err := parseQueryInt64(c, "from", 0)
			if err != nil {
				return nil, err
			}
			to, err := parseQueryInt64(c, "to", 0)
			if err != nil {
				return nil, err
			}
			userID, err := parseQueryInt64(c, "userId", 0)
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

// parseQueryBool 读取布尔 query 参数（缺省回退 fallback）；接受 strconv.ParseBool 的写法
// （1/0/t/f/true/false/TRUE/FALSE/True/False），非法值返回 400。
// 与其他手写路由一致，只允许在 ctx.Middleware(...) 回调内部调用。
func parseQueryBool(c khttp.Context, key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(c.Query().Get(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, kerrors.BadRequest("参数错误", key+"参数错误")
	}
	return value, nil
}
