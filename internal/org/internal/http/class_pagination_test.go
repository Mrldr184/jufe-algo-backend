package http

// L4: 班级列表的契约分页（limit/cursor + type/status 筛选）。next 是保留筛选的
// 完整 URL，沿它翻页不重不漏；末页 next=null；非法 limit/cursor 返回 400。

import (
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/problem"
)

func classPageHandler(classes []domain.Class) (*PrivateHandler, *classAuthFakeRepo) {
	repo := &classAuthFakeRepo{classes: classes}
	svc := orgapp.NewClassService(repo, nil, nil, nil, nil, nil)
	h := NewPrivateHandler(svc, nil, nil, nil, stubUsers{summaries: []orgapp.UserSummary{{
		ID: classAuthUserID, Username: "u_admin", Name: "测试管理员", Role: "ADMIN", Status: "ACTIVE",
	}}}, stubSession{userID: classAuthUserID})
	return h, repo
}

func classPageFixture() []domain.Class {
	return []domain.Class{
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000101", Type: "ADMIN", Name: "A班", Status: "ACTIVE"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000102", Type: "ADMIN", Name: "B班", Status: "ACTIVE"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000103", Type: "ADMIN", Name: "C班", Status: "ACTIVE"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000104", Type: "ADMIN", Name: "D班", Status: "ACTIVE"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000105", Type: "ADMIN", Name: "E班", Status: "ACTIVE"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000201", Type: "ADMIN", Name: "Z1班", Status: "ARCHIVED"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000202", Type: "ADMIN", Name: "Z2班", Status: "ARCHIVED"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000301", Type: "ELECTIVE", Name: "A选课班", Status: "ACTIVE"},
	}
}

func classPageResponse(t *testing.T, response privateapi.GetClassesResponseObject) privateapi.ClassesPage {
	t.Helper()
	body, ok := response.(privateapi.GetClasses200JSONResponse)
	if !ok {
		t.Fatalf("response = %T, want GetClasses200JSONResponse", response)
	}
	return privateapi.ClassesPage(body)
}

func TestGetClassesPaginatesWithFiltersAndCursor(t *testing.T) {
	h, repo := classPageHandler(classPageFixture())
	limit2 := 2
	adminType := privateapi.ClassType("ADMIN")
	ctx := context.Background()

	resp, err := h.GetClasses(ctx, privateapi.GetClassesRequestObject{Params: privateapi.GetClassesParams{
		Limit: &limit2, Type: &adminType,
	}})
	if err != nil {
		t.Fatalf("GetClasses page 1: %v", err)
	}
	page1 := classPageResponse(t, resp)
	if len(page1.Items) != 2 || page1.Items[0].Name != "A班" || page1.Items[1].Name != "B班" {
		t.Fatalf("page1 = %+v, want A班/B班", page1.Items)
	}
	if repo.lastLimit != 3 {
		t.Fatalf("repo limit = %d, want 3 (limit+1 lookahead)", repo.lastLimit)
	}
	if page1.Next == nil {
		t.Fatal("page1 next = nil, want continuation URL")
	}
	parsed, err := url.Parse(*page1.Next)
	if err != nil || parsed.Path != "/api/classes" {
		t.Fatalf("next = %q (%v), want /api/classes URL", *page1.Next, err)
	}
	q := parsed.Query()
	if q.Get("limit") != "2" || q.Get("type") != "ADMIN" || q.Get("cursor") == "" {
		t.Fatalf("next query = %v, want limit=2/type=ADMIN/cursor", q)
	}
	if page1.First == "" || strings.Contains(page1.First, "cursor=") {
		t.Fatalf("first = %q, want filters without cursor", page1.First)
	}
	if page1.Prev != nil {
		t.Fatalf("prev = %q, want nil on first page", *page1.Prev)
	}
	decoded, err := decodeClassCursor(q.Get("cursor"))
	if err != nil || decoded.Name != "B班" || decoded.ID != "0192f0c4-7a3b-7c4d-8e9f-000000000102" {
		t.Fatalf("next cursor = %+v (%v), want last row B班", decoded, err)
	}

	// Follow the next URL verbatim (its cursor + filters), collecting every page.
	names := []string{page1.Items[0].Name, page1.Items[1].Name}
	current := page1
	pages := 1
	for current.Next != nil {
		nextURL, parseErr := url.Parse(*current.Next)
		if parseErr != nil {
			t.Fatalf("parse next: %v", parseErr)
		}
		nextQuery := nextURL.Query()
		cursor := nextQuery.Get("cursor")
		typeValue := privateapi.ClassType(nextQuery.Get("type"))
		resp, err = h.GetClasses(ctx, privateapi.GetClassesRequestObject{Params: privateapi.GetClassesParams{
			Limit: &limit2, Type: &typeValue, Cursor: &cursor,
		}})
		if err != nil {
			t.Fatalf("GetClasses page %d: %v", pages+1, err)
		}
		current = classPageResponse(t, resp)
		pages++
		for _, item := range current.Items {
			names = append(names, item.Name)
		}
		if pages > 10 {
			t.Fatal("class pagination did not terminate")
		}
	}
	if pages != 3 || strings.Join(names, ",") != "A班,B班,C班,D班,E班" {
		t.Fatalf("pages=%d names=%v, want 3 pages without gaps/duplicates", pages, names)
	}
	if repo.lastAfter == nil || repo.lastAfter.ID != "0192f0c4-7a3b-7c4d-8e9f-000000000104" {
		t.Fatalf("last repo cursor = %+v, want D班 before the final page", repo.lastAfter)
	}

	// status filter is preserved on next/self/first; archived classes never leak in.
	limit1 := 1
	archived := privateapi.ClassStatus("ARCHIVED")
	resp, err = h.GetClasses(ctx, privateapi.GetClassesRequestObject{Params: privateapi.GetClassesParams{
		Limit: &limit1, Type: &adminType, Status: &archived,
	}})
	if err != nil {
		t.Fatalf("GetClasses archived page 1: %v", err)
	}
	archivedPage := classPageResponse(t, resp)
	if len(archivedPage.Items) != 1 || archivedPage.Items[0].Name != "Z1班" || archivedPage.Next == nil {
		t.Fatalf("archived page1 = %+v, want Z1班 + next", archivedPage)
	}
	parsed, err = url.Parse(*archivedPage.Next)
	if err != nil {
		t.Fatalf("parse archived next: %v", err)
	}
	q = parsed.Query()
	if q.Get("status") != "ARCHIVED" || q.Get("type") != "ADMIN" || q.Get("limit") != "1" || q.Get("cursor") == "" {
		t.Fatalf("archived next query = %v, want status/type/limit/cursor preserved", q)
	}
	if !strings.Contains(archivedPage.First, "status=ARCHIVED") || strings.Contains(archivedPage.First, "cursor=") {
		t.Fatalf("archived first = %q, want filters without cursor", archivedPage.First)
	}
	cursor := q.Get("cursor")
	resp, err = h.GetClasses(ctx, privateapi.GetClassesRequestObject{Params: privateapi.GetClassesParams{
		Limit: &limit1, Type: &adminType, Status: &archived, Cursor: &cursor,
	}})
	if err != nil {
		t.Fatalf("GetClasses archived page 2: %v", err)
	}
	archivedPage2 := classPageResponse(t, resp)
	if len(archivedPage2.Items) != 1 || archivedPage2.Items[0].Name != "Z2班" || archivedPage2.Next != nil {
		t.Fatalf("archived last page = %+v, want Z2班 and next=null", archivedPage2)
	}
}

func TestGetClassesRejectsBadLimitAndCursor(t *testing.T) {
	h, _ := classPageHandler(classPageFixture())
	ctx := context.Background()
	requireInvalid := func(name string, params privateapi.GetClassesParams) {
		t.Helper()
		_, err := h.GetClasses(ctx, privateapi.GetClassesRequestObject{Params: params})
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}
		if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
			t.Fatalf("%s: error = %d/%s, want 400/INVALID_ARGUMENT", name, payload.Status, payload.Code)
		}
	}
	zero, over := 0, 101
	requireInvalid("limit=0", privateapi.GetClassesParams{Limit: &zero})
	requireInvalid("limit=101", privateapi.GetClassesParams{Limit: &over})
	badCursor := "not-base64"
	requireInvalid("bad cursor", privateapi.GetClassesParams{Cursor: &badCursor})
	missingName := base64.RawURLEncoding.EncodeToString([]byte(`{"id":"0192f0c4-7a3b-7c4d-8e9f-000000000101"}`))
	requireInvalid("cursor without name", privateapi.GetClassesParams{Cursor: &missingName})
	badType := privateapi.ClassType("NOPE")
	requireInvalid("bad type", privateapi.GetClassesParams{Type: &badType})
}
