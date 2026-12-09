// Roster import handlers (08 §2.4): POST/GET/PATCH /api/roster-imports and the
// xlsx template download.
//
// The two writes authorize before parsing the multipart body or touching a batch.
package http

import (
	"context"
	"strings"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// GetRosterImports implements GET /api/roster-imports (keyset, newest first).
func (h *PrivateHandler) GetRosterImports(ctx context.Context, request privateapi.GetRosterImportsRequestObject) (privateapi.GetRosterImportsResponseObject, error) {
	if _, err := h.authorize(ctx, authz.RosterRead); err != nil {
		return nil, err
	}
	limit, err := paginationLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	filter := orgapp.BatchFilter{Limit: limit + 1}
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
	batches, err := h.roster.ListBatches(ctx, filter)
	if err != nil {
		return nil, mapDomainError(err)
	}
	hasMore := len(batches) > limit
	if hasMore {
		batches = batches[:limit]
	}
	items := make([]privateapi.RosterImport, 0, len(batches))
	for _, batch := range batches {
		apiBatch, mapErr := toAPIRosterImport(batch)
		if mapErr != nil {
			return nil, mapErr
		}
		items = append(items, apiBatch)
	}
	self := rosterImportsURL(request.Params, request.Params.Cursor)
	page := privateapi.RosterImportsPage{Items: items, Self: self, First: self, Last: self}
	if hasMore && len(batches) > 0 {
		last := batches[len(batches)-1]
		nextCursor := encodeCursor(last.CreatedAt, last.ID)
		next := rosterImportsURL(request.Params, &nextCursor)
		page.Next = &next
	}
	return privateapi.GetRosterImports200JSONResponse(page), nil
}

// GetRosterImport implements GET /api/roster-imports/{id}.
func (h *PrivateHandler) GetRosterImport(ctx context.Context, request privateapi.GetRosterImportRequestObject) (privateapi.GetRosterImportResponseObject, error) {
	if _, err := h.authorize(ctx, authz.RosterRead); err != nil {
		return nil, err
	}
	batch, err := h.roster.GetBatch(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiBatch, err := toAPIRosterImport(batch)
	if err != nil {
		return nil, err
	}
	return privateapi.GetRosterImport200JSONResponse(apiBatch), nil
}

// PatchRosterImport implements PATCH /api/roster-imports/{id} (commit CAS).
func (h *PrivateHandler) PatchRosterImport(ctx context.Context, request privateapi.PatchRosterImportRequestObject) (privateapi.PatchRosterImportResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	if request.Body.Status != privateapi.RosterImportCommitStatusCOMMITTED {
		return nil, problem.ErrInvalid("status 只允许 COMMITTED。")
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	result, err := h.roster.Commit(ctx, actor, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiBatch, err := toAPIRosterImport(result.Batch)
	if err != nil {
		return nil, err
	}
	return privateapi.PatchRosterImport200JSONResponse(apiBatch), nil
}

// PostRosterImport implements POST /api/roster-imports (multipart upload).
func (h *PrivateHandler) PostRosterImport(ctx context.Context, request privateapi.PostRosterImportRequestObject) (privateapi.PostRosterImportResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	kind, fileName, data, err := readRosterMultipart(request.Body)
	if err != nil {
		return nil, err
	}
	result, err := h.roster.Preview(ctx, actor, orgapp.PreviewInput{
		Kind: kind, FileName: fileName, Data: data,
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiBatch, err := toAPIRosterImport(result.Batch)
	if err != nil {
		return nil, err
	}
	location := "/api/roster-imports/" + result.Batch.ID
	return privateapi.PostRosterImport201JSONResponse{
		Body:    apiBatch,
		Headers: privateapi.PostRosterImport201ResponseHeaders{Location: &location},
	}, nil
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
