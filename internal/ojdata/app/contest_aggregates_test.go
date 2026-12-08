package app_test

// Contest aggregate reader unit tests (OJD side): the site aggregation stays in
// ojdata, display fields come from the IAM/ORG Readers, and no write path exists.

import (
	"context"
	"errors"
	"testing"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	orgapp "jufe-algo/internal/org/app"
)

type fakeContestRepo struct {
	contest     app.ContestRow
	contestErr  error
	problems    []app.MatrixProblem
	problemsErr error
	rows        []app.MatrixRow
	rowsErr     error
	problemsHit int
	rowsHit     int
}

func (f *fakeContestRepo) ListContests(context.Context, app.ContestQuery, time.Time) ([]app.ContestRow, error) {
	return nil, nil
}

func (f *fakeContestRepo) GetContest(context.Context, string) (app.ContestRow, error) {
	return f.contest, f.contestErr
}

func (f *fakeContestRepo) ContestMatrixProblems(context.Context, string, string) ([]app.MatrixProblem, error) {
	f.problemsHit++
	return f.problems, f.problemsErr
}

func (f *fakeContestRepo) ContestMatrixRows(context.Context, string, string) ([]app.MatrixRow, error) {
	f.rowsHit++
	return f.rows, f.rowsErr
}

type fakeUserReader struct {
	users []app.UserSummary
	err   error
	calls int
}

func (f *fakeUserReader) GetUsersByIDs(context.Context, []string) ([]app.UserSummary, error) {
	f.calls++
	return f.users, f.err
}

type fakeOrgReader struct {
	orgs  map[string]app.UserOrg
	err   error
	calls int
}

func (f *fakeOrgReader) GetUserOrgs(context.Context, []string) (map[string]app.UserOrg, error) {
	f.calls++
	return f.orgs, f.err
}

func aggregateFixture() app.ContestRow {
	end := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	return app.ContestRow{
		ID: "contest-1", Platform: "CODEFORCES", ExternalContestID: "1900",
		Name: "Round 1900", StartAt: end.Add(-2 * time.Hour), EndAt: &end,
	}
}

func TestGetContestAggregatesEnrichesRows(t *testing.T) {
	class := orgapp.ClassBrief{ID: "class-1", Name: "软件2401"}
	repo := &fakeContestRepo{
		contest: aggregateFixture(),
		problems: []app.MatrixProblem{
			{ProblemKey: "1900-A", ProblemName: "A", ACCount: 2},
			{ProblemKey: "1900-B", ProblemName: "B", ACCount: 1},
		},
		rows: []app.MatrixRow{
			{UserID: "u1", ACCount: 2},
			{UserID: "u2", ACCount: 1},
			{UserID: "u3", ACCount: 0},
		},
	}
	users := &fakeUserReader{users: []app.UserSummary{
		{ID: "u1", Username: "alice", Name: "Alice"},
		{ID: "u2", Username: "bob", Name: "Bob"},
	}}
	orgs := &fakeOrgReader{orgs: map[string]app.UserOrg{
		"u1": {UserID: "u1", AdminClass: &class},
	}}
	service := app.NewContestAggregateService(repo, users, orgs)
	aggregates, err := service.GetContestAggregates(context.Background(), "contest-1")
	if err != nil {
		t.Fatalf("GetContestAggregates: %v", err)
	}
	if aggregates.Platform != "CODEFORCES" || aggregates.ExternalContestID != "1900" {
		t.Errorf("contest projection = %+v", aggregates)
	}
	if len(aggregates.Problems) != 2 || aggregates.Problems[0].ACCount != 2 {
		t.Errorf("problems = %+v", aggregates.Problems)
	}
	if len(aggregates.Rows) != 2 {
		t.Fatalf("rows = %d, want 2 (the soft-deleted/missing user disappears)", len(aggregates.Rows))
	}
	if aggregates.Rows[0].Username != "alice" || aggregates.Rows[0].Name != "Alice" {
		t.Errorf("row 0 display fields = %+v", aggregates.Rows[0])
	}
	if aggregates.Rows[0].ClassName == nil || *aggregates.Rows[0].ClassName != "软件2401" {
		t.Errorf("row 0 class = %v", aggregates.Rows[0].ClassName)
	}
	if aggregates.Rows[1].ClassName != nil {
		t.Errorf("row 1 class = %v, want nil", *aggregates.Rows[1].ClassName)
	}
	if aggregates.Rows[0].ACCount != 2 || aggregates.Rows[1].ACCount != 1 {
		t.Errorf("row AC counts = %d/%d", aggregates.Rows[0].ACCount, aggregates.Rows[1].ACCount)
	}
}

func TestGetContestAggregatesEmptyContestSkipsReaders(t *testing.T) {
	repo := &fakeContestRepo{contest: aggregateFixture()}
	users := &fakeUserReader{}
	orgs := &fakeOrgReader{}
	aggregates, err := app.NewContestAggregateService(repo, users, orgs).
		GetContestAggregates(context.Background(), "contest-1")
	if err != nil {
		t.Fatalf("GetContestAggregates: %v", err)
	}
	if len(aggregates.Rows) != 0 || len(aggregates.Problems) != 0 {
		t.Fatalf("empty contest = %+v", aggregates)
	}
	if users.calls != 0 || orgs.calls != 0 {
		t.Fatalf("readers called for an empty contest: users=%d orgs=%d", users.calls, orgs.calls)
	}
}

func TestGetContestAggregatesNotFound(t *testing.T) {
	repo := &fakeContestRepo{contestErr: domain.ErrContestNotFound}
	_, err := app.NewContestAggregateService(repo, &fakeUserReader{}, &fakeOrgReader{}).
		GetContestAggregates(context.Background(), "missing")
	if !errors.Is(err, domain.ErrContestNotFound) {
		t.Fatalf("err = %v, want ErrContestNotFound", err)
	}
	if repo.problemsHit != 0 {
		t.Errorf("problems were read after a missing contest")
	}
}

func TestGetContestAggregatesPropagatesErrors(t *testing.T) {
	t.Run("problems", func(t *testing.T) {
		repo := &fakeContestRepo{contest: aggregateFixture(), problemsErr: errors.New("db down")}
		if _, err := app.NewContestAggregateService(repo, &fakeUserReader{}, &fakeOrgReader{}).
			GetContestAggregates(context.Background(), "contest-1"); err == nil {
			t.Fatalf("expected the problems error")
		}
	})
	t.Run("rows", func(t *testing.T) {
		repo := &fakeContestRepo{contest: aggregateFixture(), rowsErr: errors.New("db down")}
		if _, err := app.NewContestAggregateService(repo, &fakeUserReader{}, &fakeOrgReader{}).
			GetContestAggregates(context.Background(), "contest-1"); err == nil {
			t.Fatalf("expected the rows error")
		}
	})
	t.Run("users", func(t *testing.T) {
		repo := &fakeContestRepo{contest: aggregateFixture(),
			rows: []app.MatrixRow{{UserID: "u1", ACCount: 1}}}
		users := &fakeUserReader{err: errors.New("iam down")}
		orgs := &fakeOrgReader{}
		if _, err := app.NewContestAggregateService(repo, users, orgs).
			GetContestAggregates(context.Background(), "contest-1"); err == nil {
			t.Fatalf("expected the IAM reader error")
		}
		if orgs.calls != 0 {
			t.Errorf("ORG reader ran after the IAM reader failed")
		}
	})
	t.Run("orgs", func(t *testing.T) {
		repo := &fakeContestRepo{contest: aggregateFixture(),
			rows: []app.MatrixRow{{UserID: "u1", ACCount: 1}}}
		users := &fakeUserReader{users: []iamapp.UserSummary{{ID: "u1", Username: "a", Name: "A"}}}
		orgs := &fakeOrgReader{err: errors.New("org down")}
		if _, err := app.NewContestAggregateService(repo, users, orgs).
			GetContestAggregates(context.Background(), "contest-1"); err == nil {
			t.Fatalf("expected the ORG reader error")
		}
	})
}
