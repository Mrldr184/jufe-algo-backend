//go:build integration

package repo_test

// Matrix must not persist; the calendar only upserts (old rows survive).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

func TestIntegrationMatrixDoesNotWrite(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, domain.Shanghai)
	_, store, pool, _ := newStackWithDB(t, now)
	ctx := context.Background()
	userID := newUser(t, pool)
	contestID := uuid.New()
	extID := "c-" + contestID.String()[:8]
	if _, err := pool.Exec(ctx,
		"INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at) VALUES ($1, 'CODEFORCES', $2, 'IT contest', $3, $4)",
		contestID, extID, now.Add(-time.Hour), now); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	if _, err := pool.Exec(ctx,
		"INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at, contest_id) VALUES ($1, $2, 'CODEFORCES', 'm1', '1-A', 'AC', $3, $4)",
		uuid.New(), userID, now.Add(-30*time.Minute), extID); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
	counts := func() [2]int {
		var result [2]int
		_ = pool.QueryRow(ctx, "SELECT count(*) FROM ojdata.contests").Scan(&result[0])
		_ = pool.QueryRow(ctx, "SELECT count(*) FROM ojdata.submissions").Scan(&result[1])
		return result
	}
	before := counts()
	service := app.NewContestAggregateService(store, itUserReader{}, itOrgReader{})
	for i := 0; i < 2; i++ {
		if _, err := service.GetContestAggregates(ctx, contestID.String()); err != nil {
			t.Fatalf("aggregates: %v", err)
		}
	}
	if after := counts(); after != before {
		t.Fatalf("aggregates wrote to the database: before=%v after=%v", before, after)
	}
}

// itUserReader returns one public summary per requested id (the fixture users
// were inserted by newUser, so the projection is always present).
type itUserReader struct{}

func (itUserReader) GetUsersByIDs(_ context.Context, userIDs []string) ([]app.UserSummary, error) {
	out := make([]app.UserSummary, 0, len(userIDs))
	for _, userID := range userIDs {
		out = append(out, app.UserSummary{ID: userID, Username: "it", Name: "IT"})
	}
	return out, nil
}

// itOrgReader returns no organization so class_name stays null.
type itOrgReader struct{}

func (itOrgReader) GetUserOrgs(context.Context, []string) (map[string]app.UserOrg, error) {
	return map[string]app.UserOrg{}, nil
}

func TestIntegrationCalendarUpsertKeepsOldRows(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, domain.Shanghai)
	_, store, _, _ := newStackWithDB(t, now)
	ctx := context.Background()
	service := app.NewContestService(nil, store, part2Clock{now: now})
	principal := app.Principal{UserID: uuid.New().String(), Role: "STUDENT"}
	makeEntry := func(ext string) app.CalendarEntry {
		start := now.Add(24 * time.Hour)
		return app.CalendarEntry{ID: uuid.New().String(), Platform: "CODEFORCES",
			ExternalContestID: ext, Title: "C " + ext, StartAt: start,
			DurationSeconds: 7200, EndAt: start.Add(2 * time.Hour),
			RuleType: "CF", Kind: "other", Source: "api"}
	}
	if err := service.UpsertCalendar(ctx, []app.CalendarEntry{makeEntry("old-contest")}); err != nil {
		t.Fatalf("upsert old: %v", err)
	}
	if err := service.UpsertCalendar(ctx, []app.CalendarEntry{makeEntry("new-contest")}); err != nil {
		t.Fatalf("upsert new: %v", err)
	}
	page, err := service.ListCalendar(ctx, principal, app.CalendarQueryView{
		From: now.Add(-time.Hour), To: now.Add(72 * time.Hour), Limit: 10})
	if err != nil {
		t.Fatalf("list calendar: %v", err)
	}
	found := map[string]bool{}
	for _, entry := range page.Items {
		found[entry.ExternalContestID] = true
	}
	if !found["old-contest"] || !found["new-contest"] {
		t.Fatalf("calendar lost rows after upsert: %v", found)
	}
}
