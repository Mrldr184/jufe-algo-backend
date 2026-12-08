// Package http adapts ORG use cases to the generated private/public contracts.
//
// Handlers are thin by design (03 §1.1): decode -> use case -> response mapping.
// They never touch SQL and never import repo; domain errors are translated to
// problem+json errors and rendered by the composition root's ErrorEncoder.
package http

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// PrivateHandler implements exactly the class/roster operations of the private
// contract (IAM keeps the user/password operations).
type PrivateHandler struct {
	classes *orgapp.ClassService
	roster  *orgapp.RosterService
	reader  *orgapp.Reader
	users   orgapp.UserReader
}

// NewPrivateHandler wires the ORG private handler.
func NewPrivateHandler(classes *orgapp.ClassService, roster *orgapp.RosterService, reader *orgapp.Reader, users orgapp.UserReader) *PrivateHandler {
	return &PrivateHandler{classes: classes, roster: roster, reader: reader, users: users}
}

// The composition root embeds this handler next to IAM's; per-domain handlers
// only implement their own operations, so no full-interface assertion here.
// PostClassMerge implements POST /api/class-merges.
func (h *PrivateHandler) PostClassMerge(ctx context.Context, request privateapi.PostClassMergeRequestObject) (privateapi.PostClassMergeResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	sourceID, targetID := request.Body.SourceClassId.String(), request.Body.TargetClassId.String()
	moved, err := h.classes.Merge(ctx, actorFrom(ctx), orgapp.MergeInput{SourceID: sourceID, TargetID: targetID})
	if err != nil {
		return nil, mapDomainError(err)
	}
	source, err := h.classes.Get(ctx, sourceID)
	if err != nil {
		return nil, mapDomainError(err)
	}
	target, err := h.classes.Get(ctx, targetID)
	if err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.PostClassMerge200JSONResponse(privateapi.ClassMergeResponse{
		MovedMembers: int(moved),
		SourceClass:  toAPIClass(source),
		TargetClass:  toAPIClass(target),
	}), nil
}

// GetClasses implements GET /api/classes.
func (h *PrivateHandler) GetClasses(ctx context.Context, request privateapi.GetClassesRequestObject) (privateapi.GetClassesResponseObject, error) {
	query := orgapp.ListQuery{}
	if request.Params.Type != nil {
		query.Type = string(*request.Params.Type)
	}
	if request.Params.Status != nil {
		query.Status = string(*request.Params.Status)
	}
	classes, err := h.classes.List(ctx, query)
	if err != nil {
		return nil, mapDomainError(err)
	}
	items := make([]privateapi.Class, 0, len(classes))
	for _, class := range classes {
		items = append(items, toAPIClass(class))
	}
	const self = "/api/classes"
	return privateapi.GetClasses200JSONResponse(privateapi.ClassesPage{
		Items: items, Self: self, First: self, Last: self,
	}), nil
}

// PostClass implements POST /api/classes.
func (h *PrivateHandler) PostClass(ctx context.Context, request privateapi.PostClassRequestObject) (privateapi.PostClassResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	class, err := h.classes.Create(ctx, actorFrom(ctx), orgapp.CreateClassInput{
		Type: string(request.Body.Type), Name: request.Body.Name,
		College: derefString(request.Body.College), Major: derefString(request.Body.Major),
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	location := "/api/classes/" + class.ID
	return privateapi.PostClass201JSONResponse{
		Body:    toAPIClass(class),
		Headers: privateapi.PostClass201ResponseHeaders{Location: &location},
	}, nil
}

// DeleteClass implements DELETE /api/classes/{id} (archive, never physical).
func (h *PrivateHandler) DeleteClass(ctx context.Context, request privateapi.DeleteClassRequestObject) (privateapi.DeleteClassResponseObject, error) {
	if _, err := h.classes.Archive(ctx, actorFrom(ctx), request.Id.String()); err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.DeleteClass204Response{}, nil
}

// GetClass implements GET /api/classes/{id}.
func (h *PrivateHandler) GetClass(ctx context.Context, request privateapi.GetClassRequestObject) (privateapi.GetClassResponseObject, error) {
	class, err := h.classes.Get(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.GetClass200JSONResponse(toAPIClass(class)), nil
}

// PatchClass implements PATCH /api/classes/{id}.
func (h *PrivateHandler) PatchClass(ctx context.Context, request privateapi.PatchClassRequestObject) (privateapi.PatchClassResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	current, err := h.classes.Get(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	class, err := h.classes.Update(ctx, actorFrom(ctx), orgapp.UpdateClassInput{
		ID:      current.ID,
		Name:    firstNonEmpty(request.Body.Name, current.Name),
		College: firstNonEmpty(request.Body.College, current.College),
		Major:   firstNonEmpty(request.Body.Major, current.Major),
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.PatchClass200JSONResponse(toAPIClass(class)), nil
}

// GetClassMembers implements GET /api/classes/{id}/members (keyset by user id).
func (h *PrivateHandler) GetClassMembers(ctx context.Context, request privateapi.GetClassMembersRequestObject) (privateapi.GetClassMembersResponseObject, error) {
	class, err := h.reader.GetClassBrief(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	memberIDs, err := h.reader.ListClassMembers(ctx, class.ID, class.Type)
	if err != nil {
		return nil, err
	}
	sort.Strings(memberIDs)
	limit, err := paginationLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	start, err := cursorStart(memberIDs, request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	end := start + limit
	if end > len(memberIDs) {
		end = len(memberIDs)
	}
	pageIDs := memberIDs[start:end]
	items := make([]privateapi.User, 0, len(pageIDs))
	if h.users == nil {
		return nil, problem.ErrUnavailable("用户读取端口未接线。")
	}
	if len(pageIDs) > 0 {
		summaries, err := h.users.GetUsersByIDs(ctx, pageIDs)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]orgapp.UserSummary, len(summaries))
		for _, summary := range summaries {
			byID[summary.ID] = summary
		}
		for _, id := range pageIDs {
			summary, ok := byID[id]
			if !ok {
				continue
			}
			user, mapErr := toAPIUser(summary)
			if mapErr != nil {
				return nil, mapErr
			}
			items = append(items, user)
		}
	}
	self := classMembersURL(class.ID, limit, request.Params.Cursor)
	page := privateapi.UsersPage{Items: items, Self: self, First: self, Last: self}
	if end < len(memberIDs) {
		nextCursor := encodeCursor(time.Time{}, pageIDs[len(pageIDs)-1])
		next := classMembersURL(class.ID, limit, &nextCursor)
		page.Next = &next
	}
	return privateapi.GetClassMembers200JSONResponse(page), nil
}

// GetRosterImports implements GET /api/roster-imports (keyset, newest first).
func (h *PrivateHandler) GetRosterImports(ctx context.Context, request privateapi.GetRosterImportsRequestObject) (privateapi.GetRosterImportsResponseObject, error) {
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
	result, err := h.roster.Commit(ctx, actorFrom(ctx), request.Id.String())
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
	kind, fileName, data, err := readRosterMultipart(request.Body)
	if err != nil {
		return nil, err
	}
	result, err := h.roster.Preview(ctx, actorFrom(ctx), orgapp.PreviewInput{
		Kind: kind, FileName: fileName, UploadedBy: newUploadedBy(), Data: data,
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
func (h *PrivateHandler) GetRosterTemplate(_ context.Context, request privateapi.GetRosterTemplateRequestObject) (privateapi.GetRosterTemplateResponseObject, error) {
	data, err := rosterTemplateXLSX(string(request.Params.Kind))
	if err != nil {
		return nil, err
	}
	fileName := "roster-" + strings.ToLower(string(request.Params.Kind)) + ".xlsx"
	disposition := httpkit.ContentDisposition(fileName)
	return privateapi.GetRosterTemplate200ApplicationvndOpenxmlformatsOfficedocumentSpreadsheetmlSheetResponse{
		Body:          bytes.NewReader(data),
		Headers:       privateapi.GetRosterTemplate200ResponseHeaders{ContentDisposition: &disposition},
		ContentLength: int64(len(data)),
	}, nil
}

// paginationLimit clamps the contract limit (1..100, default 20).
func paginationLimit(raw *privateapi.Limit) (int, error) {
	if raw == nil {
		return 20, nil
	}
	limit := int(*raw)
	if limit < 1 || limit > 100 {
		return 0, problem.ErrInvalid("limit 必须在 1..100。")
	}
	return limit, nil
}

// cursorStart resolves the member-list cursor to a slice offset.
func cursorStart(sortedIDs []string, cursor *privateapi.Cursor) (int, error) {
	if cursor == nil || *cursor == "" {
		return 0, nil
	}
	_, id, err := decodeCursor(*cursor)
	if err != nil {
		return 0, err
	}
	idx := sort.SearchStrings(sortedIDs, id)
	if idx < len(sortedIDs) && sortedIDs[idx] == id {
		return idx + 1, nil
	}
	return idx, nil
}
