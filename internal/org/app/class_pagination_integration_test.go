package app_test

// L3: 班级目录分页在真 PostgreSQL 上的 keyset 行为（(name,id) 排序、游标独占、
// limit+1 判定末页、type/status 过滤）。无 DSN 时由 NewOrgStack 自动 skip。

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/internal/org/app"
	"jufe-algo/test/testutil"
)

func TestIntegrationClassListPaginatesByKeyset(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	names := []string{"PG班E", "PG班C", "PG班A", "PG班D", "PG班B"}
	for _, name := range names {
		if _, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ADMIN", Name: name}); err != nil {
			t.Fatalf("create class %s: %v", name, err)
		}
	}
	if _, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ELECTIVE", Name: "PG选课班"}); err != nil {
		t.Fatalf("create elective class: %v", err)
	}
	archived, err := st.Org.Classes.Create(ctx, adminActor(), app.CreateClassInput{Type: "ADMIN", Name: "PG归档班"})
	if err != nil {
		t.Fatalf("create archived class: %v", err)
	}
	if _, err := st.Org.Classes.Archive(ctx, adminActor(), archived.ID); err != nil {
		t.Fatalf("archive class: %v", err)
	}

	var got []string
	seen := map[string]bool{}
	var after *app.ClassCursor
	pages := 0
	for {
		page, listErr := st.Org.Classes.List(ctx, app.ListQuery{Type: "ADMIN", Limit: 2, After: after})
		if listErr != nil {
			t.Fatalf("List page %d: %v", pages+1, listErr)
		}
		pages++
		for _, class := range page.Items {
			if seen[class.ID] {
				t.Fatalf("class %s repeated across pages", class.ID)
			}
			seen[class.ID] = true
			got = append(got, class.Name)
		}
		if !page.HasMore {
			break
		}
		last := page.Items[len(page.Items)-1]
		after = &app.ClassCursor{Name: last.Name, ID: last.ID}
		if pages > 10 {
			t.Fatal("class pagination did not terminate")
		}
	}
	want := []string{"PG班A", "PG班B", "PG班C", "PG班D", "PG班E"}
	if pages != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pages=%d names=%v, want 3 pages %v without gaps/duplicates", pages, got, want)
	}

	archivedPage, err := st.Org.Classes.List(ctx, app.ListQuery{Type: "ADMIN", Status: "ARCHIVED", Limit: 100})
	if err != nil || len(archivedPage.Items) != 1 || archivedPage.Items[0].ID != archived.ID || archivedPage.HasMore {
		t.Fatalf("archived page = %+v (%v), want only %s", archivedPage, err, archived.ID)
	}
	electivePage, err := st.Org.Classes.List(ctx, app.ListQuery{Type: "ELECTIVE", Limit: 100})
	if err != nil || len(electivePage.Items) != 1 || electivePage.Items[0].Name != "PG选课班" {
		t.Fatalf("elective page = %+v (%v), want only PG选课班", electivePage, err)
	}
}
