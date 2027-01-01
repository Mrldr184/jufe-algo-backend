// Class governance handlers (《班级与名单》): POST/GET/PATCH/DELETE /api/classes,
// GET /api/classes/{id}/members and POST /api/class-merges.
//
// The four writes read the resolved principal and call platform/authz before
// touching any row, so an unauthorized caller gets 403 without existence leaks.
package http

import (
	"context"
	"sort"
	"time"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// PostClassMerge implements POST /api/class-merges.
func (h *PrivateHandler) PostClassMerge(ctx context.Context, request privateapi.PostClassMergeRequestObject) (privateapi.PostClassMergeResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		return nil, err
	}
	sourceID, targetID := request.Body.SourceClassId.String(), request.Body.TargetClassId.String()
	moved, err := h.classes.Merge(ctx, actor, orgapp.MergeInput{SourceID: sourceID, TargetID: targetID})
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

// GetClasses implements GET /api/classes (logged-in class catalog list for the
// public overview; every role is allowed, unlike the staff-only detail/members).
func (h *PrivateHandler) GetClasses(ctx context.Context, request privateapi.GetClassesRequestObject) (privateapi.GetClassesResponseObject, error) {
	if _, err := h.authorize(ctx, authz.ClassesRead); err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
	if err != nil {
		return nil, err
	}
	query := orgapp.ListQuery{Limit: limit}
	if request.Params.Type != nil {
		query.Type = string(*request.Params.Type)
	}
	if request.Params.Status != nil {
		query.Status = string(*request.Params.Status)
	}
	current := ""
	if request.Params.Cursor != nil {
		current = *request.Params.Cursor
	}
	if current != "" {
		after, decodeErr := decodeClassCursor(current)
		if decodeErr != nil {
			return nil, decodeErr
		}
		query.After = after
	}
	page, err := h.classes.List(ctx, query)
	if err != nil {
		return nil, mapDomainError(err)
	}
	items := make([]privateapi.Class, 0, len(page.Items))
	for _, class := range page.Items {
		items = append(items, toAPIClass(class))
	}
	self := classesPageURL(query.Type, query.Status, limit, current)
	first := classesPageURL(query.Type, query.Status, limit, "")
	// Forward-only keyset: prev stays null; last is the empty string (unknown).
	out := privateapi.ClassesPage{Items: items, Self: self, First: first}
	if page.HasMore && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		next := classesPageURL(query.Type, query.Status, limit, encodeClassCursor(last.Name, last.ID))
		out.Next = &next
	}
	return privateapi.GetClasses200JSONResponse(out), nil
}

// PostClass implements POST /api/classes.
func (h *PrivateHandler) PostClass(ctx context.Context, request privateapi.PostClassRequestObject) (privateapi.PostClassResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		return nil, err
	}
	class, err := h.classes.Create(ctx, actor, orgapp.CreateClassInput{
		Type: string(request.Body.Type), Name: request.Body.Name,
		College: httpkit.TrimmedStrOr(request.Body.College), Major: httpkit.TrimmedStrOr(request.Body.Major),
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
	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		return nil, err
	}
	if _, err := h.classes.Archive(ctx, actor, request.Id.String()); err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.DeleteClass204Response{}, nil
}

// GetClass implements GET /api/classes/{id} (staff catalog detail; STUDENT 403).
func (h *PrivateHandler) GetClass(ctx context.Context, request privateapi.GetClassRequestObject) (privateapi.GetClassResponseObject, error) {
	if _, err := h.authorize(ctx, authz.ClassesReadStaff); err != nil {
		return nil, err
	}
	class, err := h.classes.Get(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.GetClass200JSONResponse(toAPIClass(class)), nil
}

// PatchClass implements PATCH /api/classes/{id}.
func (h *PrivateHandler) PatchClass(ctx context.Context, request privateapi.PatchClassRequestObject) (privateapi.PatchClassResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		return nil, err
	}
	current, err := h.classes.Get(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	class, err := h.classes.Update(ctx, actor, orgapp.UpdateClassInput{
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

// GetClassMembers implements GET /api/classes/{id}/members (staff only; member
// details stay behind ClassesReadStaff and never follow the public list).
func (h *PrivateHandler) GetClassMembers(ctx context.Context, request privateapi.GetClassMembersRequestObject) (privateapi.GetClassMembersResponseObject, error) {
	if _, err := h.authorize(ctx, authz.ClassesReadStaff); err != nil {
		return nil, err
	}
	class, err := h.reader.GetClassBrief(ctx, request.Id.String())
	if err != nil {
		return nil, mapDomainError(err)
	}
	memberIDs, err := h.reader.ListClassMembers(ctx, class.ID, class.Type)
	if err != nil {
		return nil, err
	}
	sort.Strings(memberIDs)
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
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
	items, err := h.classMemberUsers(ctx, pageIDs)
	if err != nil {
		return nil, err
	}
	self := classMembersURL(class.ID, limit, request.Params.Cursor)
	first := classMembersURL(class.ID, limit, nil)
	page := privateapi.UsersPage{Items: items, Self: self, First: first}
	if end < len(memberIDs) {
		nextCursor := encodeCursor(time.Time{}, pageIDs[len(pageIDs)-1])
		next := classMembersURL(class.ID, limit, &nextCursor)
		page.Next = &next
	}
	page.Prev, page.Last = classMemberLinks(class.ID, limit, memberIDs, start, first)
	return privateapi.GetClassMembers200JSONResponse(page), nil
}

// classMemberLinks computes real prev/last URLs from the fully sorted member
// ids (members are enumerated before slicing, so the last page is known).
func classMemberLinks(classID string, limit int, memberIDs []string, start int, first string) (prev *string, last string) {
	if start > 0 {
		prevStart := start - limit
		if prevStart <= 0 {
			value := first
			prev = &value
		} else {
			prevCursor := encodeCursor(time.Time{}, memberIDs[prevStart-1])
			value := classMembersURL(classID, limit, &prevCursor)
			prev = &value
		}
	}
	if len(memberIDs) <= limit {
		return prev, first
	}
	lastStart := ((len(memberIDs) - 1) / limit) * limit
	lastCursor := encodeCursor(time.Time{}, memberIDs[lastStart-1])
	return prev, classMembersURL(classID, limit, &lastCursor)
}

// classMemberUsers renders one member page; a nil user reader fails closed.
func (h *PrivateHandler) classMemberUsers(ctx context.Context, ids []string) ([]privateapi.User, error) {
	if h.users == nil {
		return nil, problem.ErrUnavailable("用户读取端口未接线。")
	}
	items := make([]privateapi.User, 0, len(ids))
	if len(ids) == 0 {
		return items, nil
	}
	summaries, err := h.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]orgapp.UserSummary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	for _, id := range ids {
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
	return items, nil
}
