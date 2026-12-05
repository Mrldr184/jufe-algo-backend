package server

// 二期 B4 文化板块手写路由（spec §9.5 / §12.2.1；迁移 0010）。
//
// 18 个路由全部登录态（不进登录白名单，session 鉴权由全局中间件保证）：
//
//	GET  /v1/core/culture/list            已发布文章列表（置顶优先）
//	GET  /v1/core/culture/article         文章详情（阅读数 +1 best-effort）
//	GET  /v1/core/culture/favorites       我的收藏
//	GET  /v1/core/culture/my-articles     我的投稿（含待审/驳回）
//	GET  /v1/core/culture/review/list     待审列表（教师/助教/管理员）
//	GET  /v1/core/culture/badge           待审红点（教师/助教/管理员）
//	GET  /v1/core/culture/honors          荣誉墙列表
//	POST /v1/core/culture/article/create  投稿/发布
//	POST /v1/core/culture/article/update  编辑（局部更新）
//	POST /v1/core/culture/article/delete  删除
//	POST /v1/core/culture/article/review  审核（通过/驳回）
//	POST /v1/core/culture/article/like    点赞 toggle
//	POST /v1/core/culture/article/favorite 收藏 toggle
//	POST /v1/core/culture/honors/create   荣誉记录新增（教师/管理员）
//	POST /v1/core/culture/honors/update   荣誉记录修改（教师/管理员）
//	POST /v1/core/culture/honors/delete   荣誉记录删除（教师/管理员）
//	POST /v1/core/culture/asset/upload    图片上传（multipart，≤2MB，仅 jpg/png/webp）
//	GET  /v1/core/culture/asset?id=       出图（session 鉴权 + Cache-Control private）
//
// 参数解析全部放在 ctx.Middleware(...) 回调内部：未登录时 Cookie 会话中间件先返回 401。

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	nethttp "net/http"
	"strconv"

	"jufe-algo/app/core_data/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// 文化板块手写路由 operation 常量，供 selector / 会话中间件识别。
const (
	operationCultureList        = "/v1/core/culture/list"
	operationCultureArticle     = "/v1/core/culture/article"
	operationCultureFavorites   = "/v1/core/culture/favorites"
	operationCultureMyArticles  = "/v1/core/culture/my-articles"
	operationCultureReviewList  = "/v1/core/culture/review/list"
	operationCultureBadge       = "/v1/core/culture/badge"
	operationCultureHonors      = "/v1/core/culture/honors"
	operationCultureCreate      = "/v1/core/culture/article/create"
	operationCultureUpdate      = "/v1/core/culture/article/update"
	operationCultureDelete      = "/v1/core/culture/article/delete"
	operationCultureReview      = "/v1/core/culture/article/review"
	operationCultureLike        = "/v1/core/culture/article/like"
	operationCultureFavorite    = "/v1/core/culture/article/favorite"
	operationCultureHonorCreate = "/v1/core/culture/honors/create"
	operationCultureHonorUpdate = "/v1/core/culture/honors/update"
	operationCultureHonorDelete = "/v1/core/culture/honors/delete"
	operationCultureAssetUpload = "/v1/core/culture/asset/upload"
	operationCultureAsset       = "/v1/core/culture/asset"
)

// cultureUploadMemoryLimit 是 multipart 表单内存缓存上限；文件本体由 service 再做 2MB 校验。
const cultureUploadMemoryLimit = 2 << 20

// cultureUploadFileMaxBytes 是单张图片硬上限 2MB（与 service 侧一致，这里是读取上限）。
const cultureUploadFileMaxBytes = 2 << 20

// cultureUploadBodyLimit 是 multipart 请求体硬上限（2MB 文件 + 表单/边界开销）。
const cultureUploadBodyLimit = 3 << 20

// registerCultureHTTPServer 注册二期 B4 文化板块的 18 个手写路由。
func registerCultureHTTPServer(s *khttp.Server, cultureService *service.CultureService) {
	if cultureService == nil {
		return
	}
	r := s.Route("/")

	r.GET("/v1/core/culture/list", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureList)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return cultureService.List(ctx, &service.CultureListRequest{
				Category: c.Query().Get("category"),
				Page:     page,
				PageSize: pageSize,
			})
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/article", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureArticle)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseQueryInt64(c, "id", 0)
			if err != nil {
				return nil, err
			}
			return cultureService.Detail(ctx, id)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/favorites", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureFavorites)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return cultureService.Favorites(ctx, page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/my-articles", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureMyArticles)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return cultureService.MyArticles(ctx, c.Query().Get("status"), page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/review/list", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureReviewList)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 10)
			if err != nil {
				return nil, err
			}
			return cultureService.ReviewList(ctx, c.Query().Get("status"), page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/badge", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureBadge)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			return cultureService.Badge(ctx)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.GET("/v1/core/culture/honors", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureHonors)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			page, err := parseQueryInt64(c, "page", 1)
			if err != nil {
				return nil, err
			}
			pageSize, err := parseQueryInt64(c, "pageSize", 20)
			if err != nil {
				return nil, err
			}
			return cultureService.Honors(ctx, page, pageSize)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/create", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureCreate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.CultureCreateRequest
			if err := decodeJSONBody(c, &in); err != nil {
				return nil, err
			}
			return cultureService.Create(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/update", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureUpdate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.CultureUpdateRequest
			if err := decodeJSONBody(c, &in); err != nil {
				return nil, err
			}
			return cultureService.Update(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/delete", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureDelete)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseBodyID(c)
			if err != nil {
				return nil, err
			}
			return cultureService.Delete(ctx, id)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/review", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureReview)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.CultureReviewRequest
			if err := decodeJSONBody(c, &in); err != nil {
				return nil, err
			}
			return cultureService.Review(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/like", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureLike)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseBodyID(c)
			if err != nil {
				return nil, err
			}
			return cultureService.ToggleLike(ctx, id)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/article/favorite", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureFavorite)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseBodyID(c)
			if err != nil {
				return nil, err
			}
			return cultureService.ToggleFavorite(ctx, id)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/honors/create", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureHonorCreate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.CultureHonorRequest
			if err := decodeJSONBody(c, &in); err != nil {
				return nil, err
			}
			return cultureService.CreateHonor(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/honors/update", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureHonorUpdate)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			var in service.CultureHonorRequest
			if err := decodeJSONBody(c, &in); err != nil {
				return nil, err
			}
			return cultureService.UpdateHonor(ctx, &in)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	r.POST("/v1/core/culture/honors/delete", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureHonorDelete)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseBodyID(c)
			if err != nil {
				return nil, err
			}
			return cultureService.DeleteHonor(ctx, id)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	// 图片上传：multipart（字段名 file）；超 2MB 返回 413，非 jpg/png/webp 返回 400。
	r.POST("/v1/core/culture/asset/upload", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureAssetUpload)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			req := c.Request()
			req.Body = nethttp.MaxBytesReader(c.Response(), req.Body, cultureUploadBodyLimit)
			if err := req.ParseMultipartForm(cultureUploadMemoryLimit); err != nil {
				var maxErr *nethttp.MaxBytesError
				if stderrors.As(err, &maxErr) {
					return nil, kerrors.New(nethttp.StatusRequestEntityTooLarge, "图片过大", "图片不能超过 2MB")
				}
				return nil, kerrors.BadRequest("文件上传失败", "请用 multipart/form-data 上传图片")
			}
			if req.MultipartForm != nil {
				defer req.MultipartForm.RemoveAll()
			}
			file, header, err := req.FormFile("file")
			if err != nil {
				return nil, kerrors.BadRequest("文件上传失败", "缺少图片文件（字段名 file）")
			}
			defer file.Close()
			content, err := io.ReadAll(io.LimitReader(file, cultureUploadFileMaxBytes+1))
			if err != nil {
				return nil, kerrors.BadRequest("文件上传失败", "读取图片失败，请重试")
			}
			return cultureService.UploadAsset(ctx, header.Filename, content)
		})
		out, err := h(c, nil)
		writeHTTPJSON(c.Response(), out, err)
		return nil
	})

	// 出图：用 query id（避免与 upload 路由冲突）；session 鉴权 + 浏览器私有缓存 24h。
	r.GET("/v1/core/culture/asset", func(c khttp.Context) error {
		khttp.SetOperation(c, operationCultureAsset)
		h := c.Middleware(func(ctx context.Context, _ interface{}) (interface{}, error) {
			id, err := parseQueryInt64(c, "id", 0)
			if err != nil {
				return nil, err
			}
			return cultureService.Asset(ctx, id)
		})
		out, err := h(c, nil)
		if err != nil {
			writeHTTPJSON(c.Response(), nil, err)
			return nil
		}
		file, ok := out.(*service.CultureAssetFile)
		if !ok || file == nil {
			writeHTTPJSON(c.Response(), nil, kerrors.InternalServer("读取图片失败", genericInternalErrorMessage))
			return nil
		}
		w := c.Response()
		w.Header().Set("Content-Type", file.Mime)
		w.Header().Set("Content-Length", strconv.Itoa(len(file.Data)))
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !file.ModTime.IsZero() {
			w.Header().Set("Last-Modified", file.ModTime.UTC().Format(nethttp.TimeFormat))
		}
		_, _ = w.Write(file.Data)
		return nil
	})
}

// decodeJSONBody 解码 JSON 请求体（空 body 视为参数错误）。
func decodeJSONBody(c khttp.Context, target any) error {
	if err := json.NewDecoder(c.Request().Body).Decode(target); err != nil {
		return kerrors.BadRequest("参数错误", "请求参数错误")
	}
	return nil
}

// parseBodyID 读取 {id} 请求体；空 body 时回退 query id（兼容前端两种传参）。
func parseBodyID(c khttp.Context) (int64, error) {
	var in service.CultureIDRequest
	err := json.NewDecoder(c.Request().Body).Decode(&in)
	if err != nil && !stderrors.Is(err, io.EOF) {
		return 0, kerrors.BadRequest("参数错误", "请求参数错误")
	}
	if in.ID <= 0 {
		queryID, queryErr := parseQueryInt64(c, "id", 0)
		if queryErr != nil {
			return 0, queryErr
		}
		in.ID = queryID
	}
	if in.ID <= 0 {
		return 0, kerrors.BadRequest("参数错误", "id 不能为空")
	}
	return in.ID, nil
}
