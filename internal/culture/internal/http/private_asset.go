package http

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"strings"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	cultureapp "jufe-algo/internal/culture/app"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// GetCultureAssets implements GET /api/culture/assets (the caller's own uploads).
func (h *PrivateHandler) GetCultureAssets(ctx context.Context, request privateapi.GetCultureAssetsRequestObject) (privateapi.GetCultureAssetsResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
	if err != nil {
		return nil, err
	}
	var beforeID string
	var beforeCreatedAt *time.Time
	cursorParam := httpkit.StrOr(request.Params.Cursor)
	if cursorParam != "" {
		cursor, decodeErr := decodeCreatedCursor(cursorParam)
		if decodeErr != nil {
			return nil, decodeErr
		}
		beforeID = cursor.ID
		beforeCreatedAt = cursor.CreatedAt
	}
	page, err := h.service.ListAssets(ctx, actor, limit, beforeID, beforeCreatedAt)
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	items := make([]privateapi.CultureAsset, 0, len(page.Items))
	for _, asset := range page.Items {
		items = append(items, toAsset(asset))
	}
	self := assetListURL(limit, cursorParam)
	result := privateapi.CultureAssetsPage{
		Items: items, Self: self, First: assetListURL(limit, ""),
	}
	if page.HasMore && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		created := last.CreatedAt
		next := assetListURL(limit, encodeCursor(createdCursor{CreatedAt: &created, ID: last.ID}))
		result.Next = &next
	}
	return privateapi.GetCultureAssets200JSONResponse(result), nil
}

// PostCultureAsset implements POST /api/culture/assets (multipart field "file").
func (h *PrivateHandler) PostCultureAsset(ctx context.Context, request privateapi.PostCultureAssetRequestObject) (privateapi.PostCultureAssetResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	part, err := readImagePart(request.Body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = part.Close() }()
	asset, err := h.service.UploadAsset(ctx, actor, part, part.FileName(), part.Header.Get("Content-Type"))
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	location := "/api/culture/assets/" + asset.ID
	return privateapi.PostCultureAsset201JSONResponse{
		Body:    toAsset(asset),
		Headers: privateapi.PostCultureAsset201ResponseHeaders{Location: &location},
	}, nil
}

// GetCultureAsset implements GET /api/culture/assets/{id} (binary image).
func (h *PrivateHandler) GetCultureAsset(ctx context.Context, request privateapi.GetCultureAssetRequestObject) (privateapi.GetCultureAssetResponseObject, error) {
	// 《文化与公告》: the asset bytes require a session; any logged-in role may read
	// (the contract exposes other users' assets by id to authenticated users).
	if _, err := authz.FromContext(ctx); err != nil {
		return nil, err
	}
	content, err := h.service.GetAssetContent(ctx, request.Id.String())
	if err != nil {
		return nil, cultureapp.AsProblem(err)
	}
	headers := privateapi.GetCultureAsset200ResponseHeaders{
		CacheControl:        stringPtr("private, max-age=86400"),
		ETag:                &content.ETag,
		XContentTypeOptions: stringPtr("nosniff"),
	}
	body := bytes.NewReader(content.Data)
	length := int64(len(content.Data))
	switch strings.ToLower(content.MIME) {
	case "image/jpeg":
		return privateapi.GetCultureAsset200ImagejpegResponse{Body: body, Headers: headers, ContentLength: length}, nil
	case "image/png":
		return privateapi.GetCultureAsset200ImagepngResponse{Body: body, Headers: headers, ContentLength: length}, nil
	case "image/webp":
		return privateapi.GetCultureAsset200ImagewebpResponse{Body: body, Headers: headers, ContentLength: length}, nil
	default:
		return nil, problem.ErrInternal("图片类型异常。")
	}
}

// readImagePart returns the first multipart part named "file".
func readImagePart(reader *multipart.Reader) (*multipart.Part, error) {
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, problem.ErrInvalid("缺少 file 字段。")
		}
		if err != nil {
			return nil, problem.ErrInvalid("multipart 解析失败。")
		}
		if part.FormName() == "file" {
			return part, nil
		}
	}
}
