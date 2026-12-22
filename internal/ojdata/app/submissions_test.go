package app

// OJD 提交分页的 limit+1 判定：末页不再多发一个 next（L2）。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"
)

type fakeSubmissionReadRepo struct {
	rows     []Submission
	gotLimit int
}

func (f *fakeSubmissionReadRepo) ListSubmissions(_ context.Context, query SubmissionQuery) ([]Submission, error) {
	f.gotLimit = query.Limit
	return f.rows, nil
}
func (f *fakeSubmissionReadRepo) GetSubmission(context.Context, string) (Submission, error) {
	return Submission{}, domain.ErrSubmissionNotFound
}
func (f *fakeSubmissionReadRepo) CareerTotals(context.Context, string) (Totals, error) {
	return Totals{}, nil
}
func (f *fakeSubmissionReadRepo) PeriodTotals(context.Context, string, time.Time, time.Time) (Totals, error) {
	return Totals{}, nil
}
func (f *fakeSubmissionReadRepo) PlatformStats(context.Context, string) ([]PlatformStatRow, error) {
	return nil, nil
}
func (f *fakeSubmissionReadRepo) PlatformSnapshotTimes(context.Context, string) (map[string]time.Time, error) {
	return nil, nil
}
func (f *fakeSubmissionReadRepo) PlatformSnapshotBaselines(context.Context, string, time.Time) (map[string]SnapshotBaseline, error) {
	return nil, nil
}
func (f *fakeSubmissionReadRepo) CountActiveDays(context.Context, string, time.Time, time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeSubmissionReadRepo) LastSubmitAt(context.Context, string) (*time.Time, error) {
	return nil, nil
}
func (f *fakeSubmissionReadRepo) AggregateSubmitDays(context.Context, string, time.Time, time.Time) (map[string]int64, error) {
	return nil, nil
}
func (f *fakeSubmissionReadRepo) AggregateACDays(context.Context, string, time.Time, time.Time) (map[string]int64, error) {
	return nil, nil
}

func TestSubmissionServiceListFetchesLimitPlusOne(t *testing.T) {
	principal := Principal{UserID: "u1", Role: "STUDENT"}
	rows := []Submission{{ID: "1"}, {ID: "2"}, {ID: "3"}, {ID: "4"}}
	repo := &fakeSubmissionReadRepo{rows: rows}
	svc := NewSubmissionService(repo)

	items, hasMore, _, err := svc.List(context.Background(), principal,
		SubmissionQuery{UserID: "u1", Limit: 3})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if repo.gotLimit != 4 {
		t.Fatalf("repo limit = %d, want 4 (limit+1)", repo.gotLimit)
	}
	if len(items) != 3 || !hasMore {
		t.Fatalf("items=%d hasMore=%v, want 3/true", len(items), hasMore)
	}

	// Exactly `limit` rows means there is no next page: next must be nil.
	repo.rows = rows[:3]
	items, hasMore, _, err = svc.List(context.Background(), principal,
		SubmissionQuery{UserID: "u1", Limit: 3})
	if err != nil {
		t.Fatalf("List exact page: %v", err)
	}
	if len(items) != 3 || hasMore {
		t.Fatalf("exact page items=%d hasMore=%v, want 3/false", len(items), hasMore)
	}

	// The HTTP layer defaults an absent limit to 20 before calling the use case;
	// an invalid limit reaching the use case is rejected (400), never silently replaced.
	for _, bad := range []int{0, -1, 101} {
		_, _, _, err = svc.List(context.Background(), principal, SubmissionQuery{UserID: "u1", Limit: bad})
		if err == nil || problem.AsError(err) == nil || problem.AsError(err).Status != 400 {
			t.Fatalf("List limit=%d err = %v, want 400 INVALID_ARGUMENT", bad, err)
		}
	}
	_, _, _, err = svc.List(context.Background(), principal, SubmissionQuery{UserID: "u1", Limit: 20})
	if err != nil {
		t.Fatalf("List default limit: %v", err)
	}
	if repo.gotLimit != 21 {
		t.Fatalf("repo limit = %d, want 21 (default 20 + 1)", repo.gotLimit)
	}
}
