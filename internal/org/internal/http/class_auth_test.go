package http

// Handler-level authorization tests for the split class read surface (no DB):
// GET /api/classes is the logged-in public catalog list (ClassesRead), while
// detail/members stay staff-only (ClassesReadStaff) and every write stays admin-only.

import (
	"context"
	"sort"
	"testing"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/problem"
)

const (
	classAuthUserID  = "0192f0c4-7a3b-7c4d-8e9f-0000000000b1"
	classAuthClassID = "0192f0c4-7a3b-7c4d-8e9f-0000000000c1"
)

// classAuthFakeRepo satisfies ClassRepo for the list read only.
type classAuthFakeRepo struct {
	classes    []domain.Class
	lastType   string
	lastStatus string
	lastLimit  int
	lastAfter  *orgapp.ClassCursor
}

func (r *classAuthFakeRepo) Create(context.Context, domain.Class) (domain.Class, error) {
	return domain.Class{}, nil
}

func (r *classAuthFakeRepo) Get(_ context.Context, id string) (domain.Class, error) {
	for _, class := range r.classes {
		if class.ID == id {
			return class, nil
		}
	}
	return domain.Class{}, nil
}

func (r *classAuthFakeRepo) GetByTypeAndName(context.Context, string, string) (domain.Class, bool, error) {
	return domain.Class{}, false, nil
}

func (r *classAuthFakeRepo) List(_ context.Context, filter orgapp.ClassListFilter) ([]domain.Class, error) {
	r.lastType, r.lastStatus = filter.Type, filter.Status
	r.lastLimit, r.lastAfter = filter.Limit, filter.After
	out := make([]domain.Class, 0, len(r.classes))
	for _, class := range r.classes {
		if filter.Type != "" && class.Type != filter.Type {
			continue
		}
		if filter.Status != "" && class.Status != filter.Status {
			continue
		}
		if filter.After != nil && !(class.Name > filter.After.Name ||
			(class.Name == filter.After.Name && class.ID > filter.After.ID)) {
			continue
		}
		out = append(out, class)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (r *classAuthFakeRepo) Update(context.Context, string, string, string, string) (domain.Class, error) {
	return domain.Class{}, nil
}

func (r *classAuthFakeRepo) SetStatus(context.Context, string, string) (domain.Class, error) {
	return domain.Class{}, nil
}

// classAuthHandler builds the class surface around a user directory that knows
// the caller. The caller itself reaches the handler through the request context
// (see classAuthContext), exactly as the platform router delivers it.
func classAuthHandler(role, userID string) *PrivateHandler {
	repo := &classAuthFakeRepo{classes: []domain.Class{{
		ID: classAuthClassID, Type: "ADMIN", Name: "软件251", Status: "ACTIVE",
	}}}
	classes := orgapp.NewClassService(repo, nil, nil, nil, nil, nil)
	return NewPrivateHandler(classes, nil, nil, nil, stubUsers{summaries: []orgapp.UserSummary{{
		ID: userID, Username: "u_" + role, Name: "测试用户", Role: role, Status: "ACTIVE",
	}}})
}

// classAuthContext is the request context for the caller classAuthHandler knows.
func classAuthContext(role, userID string) context.Context {
	return principalContext(userID, role, "测试用户", "")
}

// TestGetClassesIsLoggedInForAllRoles: student/assistant/teacher/admin all get
// 200 with the class list; anonymous gets 401.
func TestGetClassesIsLoggedInForAllRoles(t *testing.T) {
	status := privateapi.ClassStatus("ACTIVE")
	request := privateapi.GetClassesRequestObject{Params: privateapi.GetClassesParams{Status: &status}}
	for _, role := range []string{"STUDENT", "ASSISTANT", "TEACHER", "ADMIN"} {
		t.Run(role, func(t *testing.T) {
			h := classAuthHandler(role, classAuthUserID)
			resp, err := h.GetClasses(classAuthContext(role, classAuthUserID), request)
			if err != nil {
				t.Fatalf("GetClasses(%s): %v", role, err)
			}
			page, ok := resp.(privateapi.GetClasses200JSONResponse)
			if !ok || len(page.Items) != 1 || page.Items[0].Name != "软件251" {
				t.Fatalf("GetClasses(%s) response = %#v, want one class", role, resp)
			}
		})
	}

	h := classAuthHandler("STUDENT", "")
	_, err := h.GetClasses(context.Background(), request)
	requireProblem(t, err, 401, problem.Unauthenticated)
}

// TestClassDetailAndMembersStayStaffOnly: the list opening must never widen
// class detail or the member list for a student.
func TestClassDetailAndMembersStayStaffOnly(t *testing.T) {
	h := classAuthHandler("STUDENT", classAuthUserID)
	ctx := classAuthContext("STUDENT", classAuthUserID)
	id := openapi_types.UUID(uuid.New())
	_, err := h.GetClass(ctx, privateapi.GetClassRequestObject{Id: id})
	requireProblem(t, err, 403, problem.PermissionDenied)
	_, err = h.GetClassMembers(ctx, privateapi.GetClassMembersRequestObject{Id: id})
	requireProblem(t, err, 403, problem.PermissionDenied)
}

// TestClassWritesStayAdminOnly: student/assistant/teacher are still denied all
// class write handlers before any row is touched.
func TestClassWritesStayAdminOnly(t *testing.T) {
	for _, role := range []string{"STUDENT", "ASSISTANT", "TEACHER"} {
		t.Run(role, func(t *testing.T) {
			ctx := classAuthContext(role, classAuthUserID)
			h := classAuthHandler(role, classAuthUserID)
			id := openapi_types.UUID(uuid.New())
			calls := []struct {
				name   string
				invoke func() error
			}{
				{"POST /api/classes", func() error {
					_, err := h.PostClass(ctx, privateapi.PostClassRequestObject{Body: &privateapi.PostClassJSONRequestBody{Name: "越权班"}})
					return err
				}},
				{"PATCH /api/classes/{id}", func() error {
					name := "越权改名"
					_, err := h.PatchClass(ctx, privateapi.PatchClassRequestObject{Id: id, Body: &privateapi.PatchClassJSONRequestBody{Name: &name}})
					return err
				}},
				{"DELETE /api/classes/{id}", func() error {
					_, err := h.DeleteClass(ctx, privateapi.DeleteClassRequestObject{Id: id})
					return err
				}},
				{"POST /api/class-merges", func() error {
					_, err := h.PostClassMerge(ctx, privateapi.PostClassMergeRequestObject{Body: &privateapi.PostClassMergeJSONRequestBody{}})
					return err
				}},
			}
			for _, call := range calls {
				err := call.invoke()
				requireProblem(t, err, 403, problem.PermissionDenied)
			}
		})
	}
}
