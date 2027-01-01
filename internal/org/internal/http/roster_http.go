// Roster import handlers (《班级与名单》): POST/GET /api/roster-imports and the
// xlsx template download.
//
// The write authorizes before reading the multipart body, so an unauthorized
// caller is rejected without the server buffering an upload.
package http

import (
	"context"
	"strings"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// GetRosterImports implements GET /api/roster-imports (keyset, newest first).
func (h *PrivateHandler) GetRosterImports(ctx context.Context, request privateapi.GetRosterImportsRequestObject) (privateapi.GetRosterImportsResponseObject, error) {
	if _, err := h.authorize(ctx, authz.RosterRead); err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
	if err != nil {
		return nil, err
	}
	filter := orgapp.RosterImportFilter{Limit: limit + 1}
	if request.Params.Kind != nil {
		filter.Kind = string(*request.Params.Kind)
	}
	if request.Params.Status != nil {
		filter.Status = string(*request.Params.Status)
	}
	if request.Params.Cursor != nil && *request.Params.Cursor != "" {
		createdAt, id, decodeErr := decodeCursor(*request.Params.Cursor)
		if decodeErr != nil {
			return nil, decodeErr
		}
		filter.BeforeCreatedAt = &createdAt
		filter.BeforeID = id
	}
	imports, err := h.roster.ListImports(ctx, filter)
	if err != nil {
		return nil, mapDomainError(err)
	}
	hasMore := len(imports) > limit
	if hasMore {
		imports = imports[:limit]
	}
	items := make([]privateapi.RosterImport, 0, len(imports))
	for _, log := range imports {
		apiImport, mapErr := toAPIRosterImport(log)
		if mapErr != nil {
			return nil, mapErr
		}
		items = append(items, apiImport)
	}
	self := rosterImportsURL(request.Params, request.Params.Cursor)
	first := rosterImportsURL(request.Params, nil)
	// Forward-only keyset: prev stays null; last is the empty string (unknown).
	page := privateapi.RosterImportsPage{Items: items, Self: self, First: first}
	if hasMore && len(imports) > 0 {
		last := imports[len(imports)-1]
		nextCursor := encodeCursor(last.CreatedAt, last.ID)
		next := rosterImportsURL(request.Params, &nextCursor)
		page.Next = &next
	}
	return privateapi.GetRosterImports200JSONResponse(page), nil
}

// PostRosterImport implements POST /api/roster-imports (multipart upload).
func (h *PrivateHandler) PostRosterImport(ctx context.Context, request privateapi.PostRosterImportRequestObject) (privateapi.PostRosterImportResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	kind, source, fileName, data, err := readRosterMultipart(request.Body)
	if err != nil {
		return nil, err
	}
	result, err := h.roster.Import(ctx, actor, orgapp.ImportInput{
		Kind: kind, Source: source, FileName: fileName, Data: data,
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiImport, err := toAPIRosterImport(result.Import)
	if err != nil {
		return nil, err
	}
	// No Location: the import log has no single-record GET endpoint.
	return privateapi.PostRosterImport201JSONResponse(apiImport), nil
}

// GetRosterTemplate implements GET /api/roster-templates (xlsx download).
//
// The workbook is regenerated per request, so the conditional request compares
// the stable template validator (roster_template.go) instead of the bytes: a
// match returns 304 without building the file, a miss returns the custom 200
// object that carries the ETag the contract's 200 response does not declare.
func (h *PrivateHandler) GetRosterTemplate(ctx context.Context, request privateapi.GetRosterTemplateRequestObject) (privateapi.GetRosterTemplateResponseObject, error) {
	if _, err := h.authorize(ctx, authz.RosterRead); err != nil {
		return nil, err
	}
	kind := string(request.Params.Kind)
	etag := rosterTemplateETag(kind)
	if etag != "" && httpkit.IfNoneMatch(request.Params.IfNoneMatch, etag) {
		return privateapi.GetRosterTemplate304Response{}, nil
	}
	data, err := rosterTemplateXLSX(kind)
	if err != nil {
		return nil, err
	}
	fileName := "roster-" + strings.ToLower(kind) + ".xlsx"
	return &rosterTemplateResponse{
		data:               data,
		contentDisposition: httpkit.ContentDisposition(fileName),
		etag:               etag,
	}, nil
}
