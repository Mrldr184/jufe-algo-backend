package app_test

// L2: 管理端用户列表用 limit+1 判断下一页；沿 NextCursor 翻页不重不漏，
// 满页恰好到末条时不发 next。

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/authz"
)

type listFakeUsers struct {
	rows     []app.User
	gotLimit int
	gotAfter *app.ListCursor
}

func (f *listFakeUsers) List(_ context.Context, filter app.ListFilter) ([]app.User, error) {
	f.gotLimit = filter.Limit
	f.gotAfter = filter.After
	out := make([]app.User, 0, len(f.rows))
	for _, row := range f.rows {
		if filter.After != nil && !(row.CreatedAt.Before(filter.After.CreatedAt) ||
			(row.CreatedAt.Equal(filter.After.CreatedAt) && row.ID < filter.After.ID)) {
			continue
		}
		out = append(out, row)
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (f *listFakeUsers) CountByRole(context.Context, string) (int, error) { return 0, nil }

func adminListService(lister *listFakeUsers) *app.AdminUserService {
	return app.NewAdminUserService(resetFakeUsers{}, lister, &resetFakeWriter{}, resetFakeTx{},
		resetFakeHasher{}, resetFakeClock{}, &resetFakeAudit{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestAdminUserListUsesLimitPlusOne(t *testing.T) {
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rows := []app.User{
		{ID: "01920000-0000-7000-8000-000000000011", CreatedAt: base},
		{ID: "01920000-0000-7000-8000-000000000012", CreatedAt: base.Add(-time.Hour)},
		{ID: "01920000-0000-7000-8000-000000000013", CreatedAt: base.Add(-2 * time.Hour)},
	}
	lister := &listFakeUsers{rows: rows}
	page, err := adminListService(lister).List(context.Background(), actor, app.ListFilter{Limit: 2})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if lister.gotLimit != 3 {
		t.Fatalf("lister limit = %d, want 3 (limit+1)", lister.gotLimit)
	}
	if len(page.Items) != 2 || page.NextCursor == nil || page.NextCursor.ID != rows[1].ID {
		t.Fatalf("page = %d items next=%+v, want 2 items + cursor %s", len(page.Items), page.NextCursor, rows[1].ID)
	}

	// Exactly `limit` rows from the repository: no extra next page.
	lister.rows = rows[:2]
	page, err = adminListService(lister).List(context.Background(), actor, app.ListFilter{Limit: 2})
	if err != nil {
		t.Fatalf("List exact page: %v", err)
	}
	if len(page.Items) != 2 || page.NextCursor != nil {
		t.Fatalf("exact page = %d items next=%+v, want 2 items and nil cursor", len(page.Items), page.NextCursor)
	}
}

func TestAdminUserListSecondPageNoDuplicatesOrGaps(t *testing.T) {
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var rows []app.User
	for i := 0; i < 5; i++ {
		rows = append(rows, app.User{
			ID:        "01920000-0000-7000-8000-00000000002" + string(rune('1'+i)),
			Username:  "user" + string(rune('a'+i)),
			CreatedAt: base.Add(-time.Duration(i) * time.Hour),
		})
	}
	lister := &listFakeUsers{rows: rows}
	svc := adminListService(lister)
	ctx := context.Background()
	filter := app.ListFilter{Role: "STUDENT", Status: "ACTIVE", Keyword: "user", Limit: 2}

	var got []string
	pages := 0
	for {
		page, err := svc.List(ctx, actor, filter)
		if err != nil {
			t.Fatalf("List page %d: %v", pages+1, err)
		}
		if lister.gotLimit != 3 {
			t.Fatalf("lister limit = %d, want 3 on every page", lister.gotLimit)
		}
		pages++
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		if page.NextCursor == nil {
			break
		}
		if len(page.Items) == 0 {
			t.Fatal("NextCursor set with an empty page")
		}
		if filter.After != nil && lister.gotAfter == nil {
			t.Fatal("lister did not receive the previous page cursor")
		}
		filter.After = page.NextCursor
		if pages > 10 {
			t.Fatal("user pagination did not terminate")
		}
	}
	if pages != 3 || len(got) != 5 {
		t.Fatalf("pages=%d ids=%v, want 3 pages and 5 unique users", pages, got)
	}
	seen := map[string]bool{}
	for i, id := range got {
		if seen[id] {
			t.Fatalf("user %s repeated across pages", id)
		}
		seen[id] = true
		if id != rows[i].ID {
			t.Fatalf("page order[%d] = %s, want %s (created_at DESC)", i, id, rows[i].ID)
		}
	}
}
