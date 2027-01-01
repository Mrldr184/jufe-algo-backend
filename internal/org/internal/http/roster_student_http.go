// Roster student handlers (《班级与名单》): browse / correct / delete one roster row and
// the bulk cleanup. Admin-only (roster.read / roster.write), CSRF enforced by the
// private mux middleware, audit written after the transaction commits.

package http

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// GetRosterStudents implements GET /api/roster-students (keyset by student_id).
func (h *PrivateHandler) GetRosterStudents(ctx context.Context, request privateapi.GetRosterStudentsRequestObject) (privateapi.GetRosterStudentsResponseObject, error) {
	if _, err := h.authorize(ctx, authz.RosterRead); err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100。")
	if err != nil {
		return nil, err
	}
	filter, err := rosterStudentFilter(request.Params, limit)
	if err != nil {
		return nil, err
	}
	views, err := h.rosterAdmin.ListStudents(ctx, filter)
	if err != nil {
		return nil, mapDomainError(err)
	}
	hasMore := len(views) > limit
	if hasMore {
		views = views[:limit]
	}
	items := make([]privateapi.RosterStudent, 0, len(views))
	for _, view := range views {
		apiStudent, mapErr := toAPIRosterStudent(view)
		if mapErr != nil {
			return nil, mapErr
		}
		items = append(items, apiStudent)
	}
	self := rosterStudentsURL(request.Params, request.Params.Cursor)
	first := rosterStudentsURL(request.Params, nil)
	// Forward-only keyset: prev stays null; last is the empty string (unknown).
	page := privateapi.RosterStudentsPage{Items: items, Self: self, First: first}
	if hasMore && len(views) > 0 {
		last := views[len(views)-1].Student.StudentID
		nextCursor := encodeCursor(time.Time{}, last)
		next := rosterStudentsURL(request.Params, &nextCursor)
		page.Next = &next
	}
	return privateapi.GetRosterStudents200JSONResponse(page), nil
}

// PostRosterStudent implements POST /api/roster-students: one new roster row.
//
// 201 mirrors the PUT body (there is no single-row GET, so no Location). The row
// never creates an account; a student number that already belongs to an account
// gets its membership projection restored instead.
func (h *PrivateHandler) PostRosterStudent(ctx context.Context, request privateapi.PostRosterStudentRequestObject) (privateapi.PostRosterStudentResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	view, err := h.rosterAdmin.CreateStudent(ctx, actor, orgapp.StudentEdit{
		StudentID: request.Body.StudentId, Name: request.Body.Name,
		College: request.Body.College, Major: request.Body.Major,
		AdminClassID:    optionalUUIDString(request.Body.AdminClassId),
		ElectiveClassID: optionalUUIDString(request.Body.ElectiveClassId),
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiStudent, err := toAPIRosterStudent(view)
	if err != nil {
		return nil, err
	}
	return privateapi.PostRosterStudent201JSONResponse(apiStudent), nil
}

// PutRosterStudent implements PUT /api/roster-students/{studentId} (whole row).
func (h *PrivateHandler) PutRosterStudent(ctx context.Context, request privateapi.PutRosterStudentRequestObject) (privateapi.PutRosterStudentResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	view, err := h.rosterAdmin.UpdateStudent(ctx, actor, orgapp.StudentEdit{
		StudentID: request.StudentId, Name: request.Body.Name,
		College: request.Body.College, Major: request.Body.Major,
		AdminClassID:    optionalUUIDString(request.Body.AdminClassId),
		ElectiveClassID: optionalUUIDString(request.Body.ElectiveClassId),
	})
	if err != nil {
		return nil, mapDomainError(err)
	}
	apiStudent, err := toAPIRosterStudent(view)
	if err != nil {
		return nil, err
	}
	return privateapi.PutRosterStudent200JSONResponse(apiStudent), nil
}

// DeleteRosterStudent implements DELETE /api/roster-students/{studentId}: the row
// goes away, the claimed account survives detached.
func (h *PrivateHandler) DeleteRosterStudent(ctx context.Context, request privateapi.DeleteRosterStudentRequestObject) (privateapi.DeleteRosterStudentResponseObject, error) {
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	if err := h.rosterAdmin.DeleteStudent(ctx, actor, request.StudentId); err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.DeleteRosterStudent204Response{}, nil
}

// PostRosterClear implements POST /api/roster-clear (bulk detach or row delete).
func (h *PrivateHandler) PostRosterClear(ctx context.Context, request privateapi.PostRosterClearRequestObject) (privateapi.PostRosterClearResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := h.authorize(ctx, authz.RosterWrite)
	if err != nil {
		return nil, err
	}
	result, err := h.rosterAdmin.Clear(ctx, actor, clearInput(request.Body))
	if err != nil {
		return nil, mapDomainError(err)
	}
	return privateapi.PostRosterClear200JSONResponse(toAPIRosterClearResult(result)), nil
}

// clearInput maps the decoded body to the use-case input.
func clearInput(body *privateapi.PostRosterClearJSONRequestBody) orgapp.ClearInput {
	in := orgapp.ClearInput{Kind: string(body.Kind), Mode: string(body.Mode),
		ClassID: optionalUUIDString(body.ClassId)}
	if body.Keyword != nil {
		in.Keyword = *body.Keyword
	}
	if body.DryRun != nil {
		in.DryRun = *body.DryRun
	}
	return in
}

// rosterStudentFilter maps the query string to the browse filter. A blank keyword
// is a malformed request, not "no filter" (it would silently match everything).
func rosterStudentFilter(params privateapi.GetRosterStudentsParams, limit int) (orgapp.RosterStudentFilter, error) {
	filter := orgapp.RosterStudentFilter{Limit: limit + 1}
	if params.Kind != nil {
		filter.Kind = string(*params.Kind)
	}
	if params.ClassId != nil {
		filter.ClassID = params.ClassId.String()
	}
	if params.Keyword != nil {
		if strings.TrimSpace(*params.Keyword) == "" {
			return orgapp.RosterStudentFilter{}, problem.ErrInvalid("keyword 不能为空白。")
		}
		filter.Keyword = *params.Keyword
	}
	if params.Cursor != nil && *params.Cursor != "" {
		_, id, err := decodeCursor(*params.Cursor)
		if err != nil {
			return orgapp.RosterStudentFilter{}, err
		}
		filter.BeforeStudentID = id
	}
	return filter, nil
}

// toAPIRosterStudent maps one roster view to the contract schema.
func toAPIRosterStudent(view orgapp.RosterStudentView) (privateapi.RosterStudent, error) {
	out := privateapi.RosterStudent{
		StudentId: view.Student.StudentID, Name: view.Student.Name,
		College: view.Student.College, Major: view.Student.Major,
		AdminClass: toAPIClassRef(view.AdminClass), ElectiveClass: toAPIClassRef(view.ElectiveClass),
		Claimed: view.Claimed, CreatedAt: view.Student.CreatedAt, UpdatedAt: view.Student.UpdatedAt,
	}
	if view.Account == nil {
		return out, nil
	}
	id, err := uuid.Parse(view.Account.ID)
	if err != nil {
		return privateapi.RosterStudent{}, problem.ErrInternal("账号 ID 非法。")
	}
	out.Account = &privateapi.RosterStudentAccount{Id: id, Username: view.Account.Username}
	return out, nil
}

// toAPIClassRef renders a class reference (class ids come from org.classes).
func toAPIClassRef(class *orgapp.ClassBrief) *privateapi.ClassRef {
	if class == nil {
		return nil
	}
	id, err := uuid.Parse(class.ID)
	if err != nil {
		return nil
	}
	return &privateapi.ClassRef{Id: id, Name: class.Name}
}

// toAPIRosterClearResult maps the cleanup counts to the contract schema.
func toAPIRosterClearResult(result orgapp.ClearResult) privateapi.RosterClearResult {
	scope := privateapi.RosterClearScope{Kind: privateapi.RosterKind(result.Kind)}
	if result.ClassID != "" {
		if id, err := uuid.Parse(result.ClassID); err == nil {
			scope.ClassId = &id
		}
	}
	if result.Keyword != "" {
		keyword := result.Keyword
		scope.Keyword = &keyword
	}
	return privateapi.RosterClearResult{
		Scope: scope, DryRun: result.DryRun,
		MatchedRows: result.MatchedRows, DetachedRows: result.DetachedRows,
		DeletedRows: result.DeletedRows, MembershipsCleared: int(result.MembershipsCleared),
		ClaimedRows: result.ClaimedRows,
	}
}

// optionalUUIDString renders a nullable uuid request field (nil -> "").
func optionalUUIDString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// rosterStudentsURL builds the self/first/next links for the roster page.
func rosterStudentsURL(params privateapi.GetRosterStudentsParams, cursor *string) string {
	var b strings.Builder
	b.WriteString("/api/roster-students?limit=")
	limit := 20
	if params.Limit != nil {
		limit = *params.Limit
	}
	b.WriteString(strconv.Itoa(limit))
	if params.Kind != nil && *params.Kind != "" {
		b.WriteString("&kind=")
		b.WriteString(url.QueryEscape(string(*params.Kind)))
	}
	if params.ClassId != nil {
		b.WriteString("&class_id=")
		b.WriteString(url.QueryEscape(params.ClassId.String()))
	}
	if params.Keyword != nil && *params.Keyword != "" {
		b.WriteString("&keyword=")
		b.WriteString(url.QueryEscape(*params.Keyword))
	}
	if cursor != nil && *cursor != "" {
		b.WriteString("&cursor=")
		b.WriteString(url.QueryEscape(*cursor))
	}
	return b.String()
}
