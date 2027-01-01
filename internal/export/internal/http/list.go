package http

// GET /api/export-jobs (keyset, created_at DESC, id DESC) and the cursor codec.

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// GetExportJobs returns one page of the requester's jobs.
func (h *PrivateHandler) GetExportJobs(ctx context.Context, request requestGetExportJobs) (responseGetExportJobs, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptional(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	before, err := h.decodeCursor(stringValue(request.Params.Cursor))
	if err != nil {
		return nil, err
	}
	page, err := h.service.List(ctx, actor, before, limit)
	if err != nil {
		return nil, err
	}
	body := privateapi.ExportJobsPage{Items: make([]privateapi.ExportJob, 0, len(page.Items))}
	for _, view := range page.Items {
		body.Items = append(body.Items, toExportJob(view))
	}
	self := exportJobsPath + "?limit=" + strconv.Itoa(limit)
	if raw := stringValue(request.Params.Cursor); raw != "" {
		self += "&cursor=" + url.QueryEscape(raw)
	}
	body.First = exportJobsPath + "?limit=" + strconv.Itoa(limit)
	body.Self = self
	if page.Next != nil {
		next, err := h.cursorLink(limit, page.Next)
		if err != nil {
			return nil, err
		}
		body.Next = &next
	}
	return privateapi.GetExportJobs200JSONResponse(body), nil
}

// cursorLink renders the next page URL from the keyset position.
func (h *PrivateHandler) cursorLink(limit int, next *app.Cursor) (string, error) {
	encoded, err := h.encodeCursor(next)
	if err != nil {
		return "", err
	}
	return exportJobsPath + "?limit=" + strconv.Itoa(limit) + "&cursor=" + url.QueryEscape(encoded), nil
}

// encodeCursor encodes "<RFC3339Nano>|<uuid>" with the shared cursor TTL.
func (h *PrivateHandler) encodeCursor(cursor *app.Cursor) (string, error) {
	key := cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeCursor parses the opaque keyset cursor (nil/empty = first page).
func (h *PrivateHandler) decodeCursor(raw string) (*app.Cursor, error) {
	if raw == "" {
		return nil, nil
	}
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, "|", 2)
	if len(parts) != 2 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &app.Cursor{CreatedAt: createdAt, ID: id}, nil
}

// intValue dereferences an optional int parameter.
func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

// stringValue dereferences an optional string parameter.
func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
