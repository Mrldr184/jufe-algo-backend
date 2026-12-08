// Package http adapts ORG use cases to the generated private/public contracts.
//
// Handlers are thin by design (03 §1.1): decode -> use case -> response mapping.
// They never touch SQL and never import repo; domain errors are translated to
// problem+json errors and rendered by the composition root's ErrorEncoder.
package http

import (
	"bytes"
	"context"
	"strings"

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
}

// NewPrivateHandler wires the ORG private handler.
func NewPrivateHandler(classes *orgapp.ClassService, roster *orgapp.RosterService, reader *orgapp.Reader) *PrivateHandler {
	return &PrivateHandler{classes: classes, roster: roster, reader: reader}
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

// GetClassMembers implements GET /api/classes/{id}/members.
//
// TODO(W2-19): the contract returns full user summaries, which needs IAM's
// user-by-ids reader; ORG only exposes member user ids today.
func (h *PrivateHandler) GetClassMembers(_ context.Context, _ privateapi.GetClassMembersRequestObject) (privateapi.GetClassMembersResponseObject, error) {
	return nil, problem.ErrUnavailable("班级成员用户信息待 IAM Reader 接线后提供。")
}

// GetRosterImports implements GET /api/roster-imports.
//
// TODO(W2-19): keyset pagination over org.roster_batches is not part of the
// current repo surface.
func (h *PrivateHandler) GetRosterImports(_ context.Context, _ privateapi.GetRosterImportsRequestObject) (privateapi.GetRosterImportsResponseObject, error) {
	return nil, problem.ErrUnavailable("名单批次列表待仓库层补 keyset 查询后提供。")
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
