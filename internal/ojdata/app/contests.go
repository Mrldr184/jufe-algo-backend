package app

// Contests, the site matrix and the contest calendar (08 §2.16/§2.20).

import (
	"context"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// ContestService serves contests/matrix/calendar.
type ContestService struct {
	contests ContestRepo
	calendar CalendarRepo
	now      func() time.Time
}

// NewContestService builds the contest/calendar use case.
func NewContestService(contests ContestRepo, calendar CalendarRepo, clock Clock) *ContestService {
	return &ContestService{contests: contests, calendar: calendar, now: clock.Now}
}

// ContestItem is one API contest row (phase computed, not stored).
type ContestItem struct {
	Row   ContestRow
	Phase string
}

// ContestPage is one keyset page.
type ContestPage struct {
	Items []ContestItem
}

// ListContests returns the user's contests ordered by start_at DESC.
func (s *ContestService) ListContests(ctx context.Context, principal Principal, query ContestQuery) (ContestPage, error) {
	if err := requireSelfOrStaff(principal, query.UserID); err != nil {
		return ContestPage{}, err
	}
	if query.Limit <= 0 || query.Limit > 100 {
		query.Limit = 20
	}
	if query.Phase != "" && !domain.ValidPhase(query.Phase) {
		return ContestPage{}, problem.ErrInvalid("phase 必须是 UPCOMING/RUNNING/FINISHED。")
	}
	now := s.now()
	rows, err := s.contests.ListContests(ctx, query, now)
	if err != nil {
		return ContestPage{}, err
	}
	items := make([]ContestItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, ContestItem{Row: row, Phase: domain.ContestPhase(row.StartAt, row.EndAt, now)})
	}
	return ContestPage{Items: items}, nil
}

// MatrixProblemView is one problem column.
type MatrixProblemView struct {
	ProblemKey  string
	ProblemName string
	ACCount     int64
}

// MatrixRowView is one ranked member row.
type MatrixRowView struct {
	MatrixRow
	Rank int
}

// ContestMatrix is the computed site matrix (never persisted).
type ContestMatrix struct {
	ContestID             string
	Platform              string
	Problems              []MatrixProblemView
	Rows                  []MatrixRowView
	OfficialRankAvailable bool
	GeneratedAt           time.Time
}

// Matrix computes the site leaderboard for one contest from stored submissions.
func (s *ContestService) Matrix(ctx context.Context, principal Principal, contestID string) (ContestMatrix, error) {
	if principal.UserID == "" {
		return ContestMatrix{}, problem.ErrUnauthenticated("请先登录。")
	}
	contest, err := s.contests.GetContest(ctx, contestID)
	if err != nil {
		return ContestMatrix{}, domain.ErrSubmissionNotFound
	}
	problems, err := s.contests.ContestMatrixProblems(ctx, contest.Platform, contest.ExternalContestID)
	if err != nil {
		return ContestMatrix{}, err
	}
	rows, err := s.contests.ContestMatrixRows(ctx, contest.Platform, contest.ExternalContestID)
	if err != nil {
		return ContestMatrix{}, err
	}
	problemViews := make([]MatrixProblemView, 0, len(problems))
	for _, p := range problems {
		problemViews = append(problemViews, MatrixProblemView{ProblemKey: p.ProblemKey,
			ProblemName: p.ProblemName, ACCount: p.ACCount})
	}
	rowViews := make([]MatrixRowView, 0, len(rows))
	for i, row := range rows {
		rowViews = append(rowViews, MatrixRowView{MatrixRow: row, Rank: i + 1})
	}
	return ContestMatrix{ContestID: contest.ID, Platform: contest.Platform, Problems: problemViews,
		Rows: rowViews, OfficialRankAvailable: false, GeneratedAt: s.now()}, nil
}

// CalendarQueryView is the validated calendar request.
type CalendarQueryView struct {
	From     time.Time
	To       time.Time
	Platform string
	Phase    string
	Limit    int
	After    *CalendarCursor
}

// CalendarPage is one keyset page (newest rows retained, never deleted).
type CalendarPage struct {
	Items []CalendarEntry
}

// ListCalendar returns the calendar between from/to ordered by start_at ASC.
func (s *ContestService) ListCalendar(ctx context.Context, principal Principal, view CalendarQueryView) (CalendarPage, error) {
	if principal.UserID == "" {
		return CalendarPage{}, problem.ErrUnauthenticated("请先登录。")
	}
	now := s.now()
	from := view.From
	if from.IsZero() {
		from = now.Add(-7 * 24 * time.Hour)
	}
	to := view.To
	if to.IsZero() {
		to = now.Add(30 * 24 * time.Hour)
	}
	if to.Before(from) {
		return CalendarPage{}, problem.ErrInvalid("区间非法：to 必须不早于 from。")
	}
	if view.Phase != "" && !domain.ValidPhase(view.Phase) {
		return CalendarPage{}, problem.ErrInvalid("phase 必须是 UPCOMING/RUNNING/FINISHED。")
	}
	limit := view.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	entries, err := s.calendar.ListCalendar(ctx, CalendarQuery{
		From: from, To: to, Platform: strings.ToUpper(view.Platform),
		Phase: strings.ToUpper(view.Phase), After: view.After, Limit: limit,
	}, now)
	if err != nil {
		return CalendarPage{}, err
	}
	return CalendarPage{Items: entries}, nil
}

// UpsertCalendar upserts fetched calendar rows; it never deletes (08 §2.16:
// 旧赛程保留 is a business requirement, so add is safe by design).
func (s *ContestService) UpsertCalendar(ctx context.Context, entries []CalendarEntry) error {
	now := s.now()
	for _, entry := range entries {
		if err := s.calendar.UpsertCalendarEntry(ctx, entry, now); err != nil {
			return err
		}
	}
	return nil
}
