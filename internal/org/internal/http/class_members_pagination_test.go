package http

// L4: 班级成员列表的 prev/last 语义。成员 ID 在内存中完整排序后分页，
// 因此 prev 指回上一页、last 指真实末页（不是 first/self 冒充）。

import (
	"context"
	"net/url"
	"testing"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
)

// classMembersFakeRepo implements orgapp.MembershipRepo for the member-list read.
type classMembersFakeRepo struct{ ids []string }

func (f *classMembersFakeRepo) Get(context.Context, string) (orgapp.Membership, bool, error) {
	return orgapp.Membership{}, false, nil
}
func (f *classMembersFakeRepo) Create(context.Context, string, string, string) error { return nil }
func (f *classMembersFakeRepo) SetAdmin(context.Context, string, string) error       { return nil }
func (f *classMembersFakeRepo) SetElective(context.Context, string, string) error    { return nil }
func (f *classMembersFakeRepo) MoveAdmin(context.Context, string, string) (int64, error) {
	return 0, nil
}
func (f *classMembersFakeRepo) MoveElective(context.Context, string, string) (int64, error) {
	return 0, nil
}
func (f *classMembersFakeRepo) Delete(context.Context, string) error { return nil }
func (f *classMembersFakeRepo) ListByClass(_ context.Context, _, _ string) ([]string, error) {
	return append([]string(nil), f.ids...), nil
}
func (f *classMembersFakeRepo) ListAll(context.Context) ([]orgapp.Membership, error) { return nil, nil }
func (f *classMembersFakeRepo) CountAdmin(context.Context, string) (int64, error)    { return 0, nil }
func (f *classMembersFakeRepo) CountElective(context.Context, string) (int64, error) { return 0, nil }
func (f *classMembersFakeRepo) ClearAdmin(context.Context, string) (int64, error)    { return 0, nil }
func (f *classMembersFakeRepo) ClearElective(context.Context, string) (int64, error) { return 0, nil }
func (f *classMembersFakeRepo) ClearAdminByUserIDs(context.Context, []string) (int64, error) {
	return 0, nil
}
func (f *classMembersFakeRepo) ClearElectiveByUserIDs(context.Context, []string) (int64, error) {
	return 0, nil
}

func classMembersHandler(ids []string) *PrivateHandler {
	classes := []domain.Class{{ID: classAuthClassID, Type: "ADMIN", Name: "软件251", Status: "ACTIVE"}}
	summaries := []orgapp.UserSummary{{
		ID: classAuthUserID, Username: "u_admin", Name: "测试管理员", Role: "ADMIN", Status: "ACTIVE",
	}}
	for i, id := range ids {
		summaries = append(summaries, orgapp.UserSummary{
			ID: id, Username: "member" + string(rune('a'+i)), Name: "成员" + string(rune('A'+i)), Role: "STUDENT", Status: "ACTIVE",
		})
	}
	reader := orgapp.NewReader(&classAuthFakeRepo{classes: classes}, &classMembersFakeRepo{ids: ids})
	return NewPrivateHandler(nil, nil, nil, reader, stubUsers{summaries: summaries})
}

// adminContext is the request context of the ADMIN caller the handler knows.
func adminContext() context.Context {
	return principalContext(classAuthUserID, "ADMIN", "测试管理员", "")
}

func memberPage(t *testing.T, h *PrivateHandler, limit int, cursor *string) privateapi.UsersPage {
	t.Helper()
	resp, err := h.GetClassMembers(adminContext(), privateapi.GetClassMembersRequestObject{
		Id: openapi_types.UUID(uuid.MustParse(classAuthClassID)), Params: privateapi.GetClassMembersParams{Limit: &limit, Cursor: cursor},
	})
	if err != nil {
		t.Fatalf("GetClassMembers(limit=%d cursor=%v): %v", limit, cursor, err)
	}
	return privateapi.UsersPage(resp.(privateapi.GetClassMembers200JSONResponse))
}

func cursorFromLink(t *testing.T, link *string) *string {
	t.Helper()
	if link == nil {
		t.Fatal("link = nil, want URL")
	}
	parsed, err := url.Parse(*link)
	if err != nil {
		t.Fatalf("parse link %q: %v", *link, err)
	}
	cursor := parsed.Query().Get("cursor")
	if cursor == "" {
		t.Fatalf("link %q has no cursor", *link)
	}
	return &cursor
}

func TestClassMembersPrevLastAreRealLinks(t *testing.T) {
	ids := []string{
		"0192f0c4-7a3b-7c4d-8e9f-000000000101",
		"0192f0c4-7a3b-7c4d-8e9f-000000000102",
		"0192f0c4-7a3b-7c4d-8e9f-000000000103",
		"0192f0c4-7a3b-7c4d-8e9f-000000000104",
		"0192f0c4-7a3b-7c4d-8e9f-000000000105",
	}
	h := classMembersHandler(ids)

	first := memberPage(t, h, 2, nil)
	if len(first.Items) != 2 || first.Next == nil {
		t.Fatalf("first page = %d items next=%v, want 2 + next", len(first.Items), first.Next)
	}
	if first.Prev != nil {
		t.Fatalf("first page prev = %q, want nil", *first.Prev)
	}
	if first.Last == "" {
		t.Fatal("first page last = empty string, want real last-page URL")
	}
	lastCursor := cursorFromLast(t, first.Last)
	if first.Last == first.Self {
		t.Fatalf("last = self (%q); must not alias the current page", first.Last)
	}

	second := memberPage(t, h, 2, cursorFromLink(t, first.Next))
	if len(second.Items) != 2 || second.Next == nil {
		t.Fatalf("second page = %d items next=%v, want 2 + next", len(second.Items), second.Next)
	}
	if second.Prev == nil {
		t.Fatal("second page prev = nil, want link back to the first page")
	}
	prev := cursorFromLinkOrEmpty(t, second.Prev)
	if prev != "" {
		t.Fatalf("second page prev cursor = %q, want the first page without cursor", prev)
	}
	if second.Last != first.Last {
		t.Fatalf("second page last = %q, want the same real last page %q", second.Last, first.Last)
	}

	third := memberPage(t, h, 2, cursorFromLink(t, second.Next))
	if len(third.Items) != 1 || third.Next != nil {
		t.Fatalf("third page = %d items next=%v, want 1 item and next=null", len(third.Items), third.Next)
	}
	if third.Prev == nil || third.Last != second.Last {
		t.Fatalf("third page prev/last = %v/%q, want prev back to page 2 and the real last page", third.Prev, third.Last)
	}
	back := memberPage(t, h, 2, cursorFromLink(t, third.Prev))
	if len(back.Items) != 2 || back.Items[0].Id.String() != ids[2] {
		t.Fatalf("prev from last page returned %d items starting %v, want page 2 starting %s", len(back.Items), back.Items, ids[2])
	}
	// last cursor points at the last page, not at an empty trailing page.
	if lastPage := memberPage(t, h, 2, lastCursor); len(lastPage.Items) != 1 || lastPage.Items[0].Id.String() != ids[4] {
		t.Fatalf("last link returned %d items, want the single last member %s", len(lastPage.Items), ids[4])
	}
}

func TestClassMembersSinglePageLastIsFirst(t *testing.T) {
	h := classMembersHandler([]string{"0192f0c4-7a3b-7c4d-8e9f-000000000101"})
	page := memberPage(t, h, 2, nil)
	if page.Last != page.First || page.Prev != nil || page.Next != nil {
		t.Fatalf("single page links = prev:%v next:%v last:%q first:%q, want nil/nil/first", page.Prev, page.Next, page.Last, page.First)
	}
}

func cursorFromLinkOrEmpty(t *testing.T, link *string) string {
	t.Helper()
	if link == nil {
		t.Fatal("link = nil, want URL")
	}
	parsed, err := url.Parse(*link)
	if err != nil {
		t.Fatalf("parse link %q: %v", *link, err)
	}
	return parsed.Query().Get("cursor")
}

// cursorFromLast parses the non-null string last URL (empty string = unknown).
func cursorFromLast(t *testing.T, link string) *string {
	t.Helper()
	if link == "" {
		t.Fatal("last = empty string, want a real last-page URL")
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatalf("parse last %q: %v", link, err)
	}
	cursor := parsed.Query().Get("cursor")
	if cursor == "" {
		t.Fatalf("last %q has no cursor", link)
	}
	return &cursor
}
