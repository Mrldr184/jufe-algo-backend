package http

// Part-2 OJD handlers: rankings, contests/matrix and the contest calendar.

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// GetRankings implements GET /api/rankings (read-model snapshot).
func (h *Handler) GetRankings(ctx context.Context, request privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	principal, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	query := app.RankingQuery{Limit: 20}
	if request.Params.Scope != nil {
		query.Scope = string(*request.Params.Scope)
	}
	if request.Params.ScopeId != nil {
		query.ScopeID = request.Params.ScopeId.String()
	}
	if request.Params.Period != nil {
		query.Period = string(*request.Params.Period)
	}
	if request.Params.Limit != nil {
		query.Limit = *request.Params.Limit
	}
	if request.Params.Cursor != nil && *request.Params.Cursor != "" {
		rank, err := decodeRankCursor(*request.Params.Cursor, h.now())
		if err != nil {
			return nil, err
		}
		query.After = rank
	}
	page, err := h.rankings.Get(ctx, principal, query)
	if err != nil {
		return nil, err
	}
	result := privateapi.RankingsPage{Items: mapRankingRows(page.Items),
		Scope: privateapi.RankingScope(scopeOf(query)), Period: privateapi.RankingPeriod(periodOf(query)),
		GeneratedAt: page.GeneratedAt, ExpiresAt: page.ExpiresAt,
		Self: rankingPath(query), First: rankingFirstPath(query), Last: rankingFirstPath(query)}
	if len(page.Items) == query.Limit {
		result.Next = rankNextLink(query, page.Items[len(page.Items)-1], h.now())
	}
	return privateapi.GetRankings200JSONResponse(result), nil
}

// GetContests implements GET /api/contests.
func (h *Handler) GetContests(ctx context.Context, request privateapi.GetContestsRequestObject) (privateapi.GetContestsResponseObject, error) {
	principal, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	query := app.ContestQuery{UserID: principal.UserID, Limit: 20}
	if request.Params.UserId != nil {
		query.UserID = request.Params.UserId.String()
	}
	if request.Params.Platform != nil {
		query.Platform = strings.ToUpper(string(*request.Params.Platform))
	}
	if request.Params.Phase != nil {
		query.Phase = strings.ToUpper(string(*request.Params.Phase))
	}
	if request.Params.Limit != nil {
		query.Limit = *request.Params.Limit
	}
	if request.Params.Cursor != nil && *request.Params.Cursor != "" {
		cursor, err := decodeContestCursor(*request.Params.Cursor, h.now())
		if err != nil {
			return nil, err
		}
		query.After = cursor
	}
	page, err := h.contests.ListContests(ctx, principal, query)
	if err != nil {
		return nil, err
	}
	result := privateapi.ContestsPage{Items: mapContests(page.Items),
		Self: contestPath(query), First: contestFirstPath(query), Last: contestFirstPath(query)}
	if len(page.Items) == query.Limit {
		result.Next = contestNextLink(query, page.Items[len(page.Items)-1].Row, h.now())
	}
	return privateapi.GetContests200JSONResponse(result), nil
}

// GetContestMatrix implements GET /api/contests/{id}/matrix.
func (h *Handler) GetContestMatrix(ctx context.Context, request privateapi.GetContestMatrixRequestObject) (privateapi.GetContestMatrixResponseObject, error) {
	principal, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	matrix, err := h.contests.Matrix(ctx, principal, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetContestMatrix200JSONResponse(mapMatrix(matrix)), nil
}

// GetContestCalendar implements GET /api/contest-calendar.
func (h *Handler) GetContestCalendar(ctx context.Context, request privateapi.GetContestCalendarRequestObject) (privateapi.GetContestCalendarResponseObject, error) {
	principal, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	view := app.CalendarQueryView{Limit: 50}
	if request.Params.From != nil {
		view.From = *request.Params.From
	}
	if request.Params.To != nil {
		view.To = *request.Params.To
	}
	if request.Params.Platform != nil {
		view.Platform = strings.ToUpper(string(*request.Params.Platform))
	}
	if request.Params.Phase != nil {
		view.Phase = strings.ToUpper(string(*request.Params.Phase))
	}
	if request.Params.Limit != nil {
		view.Limit = *request.Params.Limit
	}
	if request.Params.Cursor != nil && *request.Params.Cursor != "" {
		cursor, err := decodeCalendarCursor(*request.Params.Cursor, h.now())
		if err != nil {
			return nil, err
		}
		view.After = cursor
	}
	page, err := h.contests.ListCalendar(ctx, principal, view)
	if err != nil {
		return nil, err
	}
	result := privateapi.ContestCalendarPage{Items: mapCalendar(page.Items, h.now()),
		Self: calendarPath(view), First: calendarFirstPath(view), Last: calendarFirstPath(view)}
	if len(page.Items) == view.Limit {
		result.Next = calendarNextLink(view, page.Items[len(page.Items)-1], h.now())
	}
	return privateapi.GetContestCalendar200JSONResponse(result), nil
}

// ── cursor codecs ────────────────────────────────────────────────────

func decodeRankCursor(raw string, now time.Time) (int, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return 0, err
	}
	rank, err := strconv.Atoi(cursor.Key)
	if err != nil || rank < 0 {
		return 0, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return rank, nil
}

func encodeCursorKey(key string, now time.Time) *string {
	encoded, err := httpkit.EncodeCursor(key, now.Add(httpkit.DefaultCursorTTL))
	if err != nil {
		return nil
	}
	return &encoded
}

func decodeContestCursor(raw string, now time.Time) (*app.ContestCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, "|", 2)
	if len(parts) != 2 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	startAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &app.ContestCursor{StartAt: startAt, ID: parts[1]}, nil
}

func decodeCalendarCursor(raw string, now time.Time) (*app.CalendarCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, "|", 3)
	if len(parts) != 3 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	startAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &app.CalendarCursor{StartAt: startAt, Platform: parts[1], ExternalID: parts[2]}, nil
}

// ── link helpers ─────────────────────────────────────────────────────

func rankingPath(query app.RankingQuery) string {
	values := url.Values{}
	values.Set("scope", scopeOf(query))
	values.Set("period", periodOf(query))
	values.Set("limit", strconv.Itoa(query.Limit))
	if query.ScopeID != "" {
		values.Set("scope_id", query.ScopeID)
	}
	return "/api/rankings?" + values.Encode()
}

func rankingFirstPath(query app.RankingQuery) string {
	values := url.Values{}
	values.Set("scope", scopeOf(query))
	values.Set("period", periodOf(query))
	values.Set("limit", strconv.Itoa(query.Limit))
	if query.ScopeID != "" {
		values.Set("scope_id", query.ScopeID)
	}
	return "/api/rankings?" + values.Encode()
}

func rankNextLink(query app.RankingQuery, last app.RankingRow, now time.Time) *string {
	cursor := encodeCursorKey(strconv.Itoa(last.Rank), now)
	if cursor == nil {
		return nil
	}
	values := url.Values{}
	values.Set("scope", scopeOf(query))
	values.Set("period", periodOf(query))
	values.Set("limit", strconv.Itoa(query.Limit))
	values.Set("cursor", *cursor)
	if query.ScopeID != "" {
		values.Set("scope_id", query.ScopeID)
	}
	link := "/api/rankings?" + values.Encode()
	return &link
}

func contestPath(query app.ContestQuery) string {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(query.Limit))
	values.Set("user_id", query.UserID)
	return "/api/contests?" + values.Encode()
}

func contestFirstPath(query app.ContestQuery) string { return contestPath(query) }

func contestNextLink(query app.ContestQuery, last app.ContestRow, now time.Time) *string {
	cursor := encodeCursorKey(last.StartAt.UTC().Format(time.RFC3339Nano)+"|"+last.ID, now)
	if cursor == nil {
		return nil
	}
	values := url.Values{}
	values.Set("limit", strconv.Itoa(query.Limit))
	values.Set("cursor", *cursor)
	link := "/api/contests?" + values.Encode()
	return &link
}

func calendarPath(view app.CalendarQueryView) string {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(view.Limit))
	return "/api/contest-calendar?" + values.Encode()
}

func calendarFirstPath(view app.CalendarQueryView) string { return calendarPath(view) }

func calendarNextLink(view app.CalendarQueryView, last app.CalendarEntry, now time.Time) *string {
	key := last.StartAt.UTC().Format(time.RFC3339Nano) + "|" + last.Platform + "|" + last.ExternalContestID
	cursor := encodeCursorKey(key, now)
	if cursor == nil {
		return nil
	}
	values := url.Values{}
	values.Set("limit", strconv.Itoa(view.Limit))
	values.Set("cursor", *cursor)
	link := "/api/contest-calendar?" + values.Encode()
	return &link
}

func scopeOf(query app.RankingQuery) string {
	if query.Scope == "" {
		return "GLOBAL"
	}
	return query.Scope
}

func periodOf(query app.RankingQuery) string {
	if query.Period == "" {
		return "CAREER"
	}
	return query.Period
}

// ── mappers ─────────────────────────────────────────────────────────

func mapRankingRows(rows []app.RankingRow) []privateapi.RankingRow {
	out := make([]privateapi.RankingRow, 0, len(rows))
	for _, row := range rows {
		item := privateapi.RankingRow{Rank: row.Rank, UserId: uuidOf(row.UserID),
			Username: row.Username, Name: row.Name, Role: privateapi.UserRole(row.Role),
			Score: int(row.Score), ClassName: row.ClassName, TeamName: row.TeamName,
			LastSubmitAt: row.LastSubmit}
		if row.ClassID != nil {
			parsed, _ := uuid.Parse(*row.ClassID)
			item.ClassId = ptrUUID(parsed)
		}
		if row.TeamID != nil {
			parsed, _ := uuid.Parse(*row.TeamID)
			item.TeamId = ptrUUID(parsed)
		}
		weekScore := int(row.WeekScore)
		item.WeekScore = &weekScore
		out = append(out, item)
	}
	return out
}

func ptrUUID(value uuid.UUID) *openapi_types.UUID {
	parsed := openapi_types.UUID(value)
	return &parsed
}

func mapContests(items []app.ContestItem) []privateapi.Contest {
	out := make([]privateapi.Contest, 0, len(items))
	for _, item := range items {
		row := item.Row
		contest := privateapi.Contest{Id: uuidOf(row.ID), Platform: privateapi.Platform(row.Platform),
			ExternalContestId: &row.ExternalContestID, Name: row.Name, Url: &row.URL,
			StartAt: row.StartAt, EndAt: row.EndAt, Phase: privateapi.ContestPhase(item.Phase),
			OfficialRankAvailable: false}
		total := int(row.TotalCount)
		contest.TotalCount = &total
		if row.Rank != nil {
			rank := int(*row.Rank)
			contest.Rank = &rank
		}
		if row.ACCount != nil {
			ac := int(*row.ACCount)
			contest.AcCount = &ac
		}
		out = append(out, contest)
	}
	return out
}

func mapMatrix(matrix app.ContestMatrix) privateapi.ContestMatrix {
	problems := make([]privateapi.ContestMatrixProblem, 0, len(matrix.Problems))
	for _, problem := range matrix.Problems {
		problems = append(problems, privateapi.ContestMatrixProblem{ProblemKey: problem.ProblemKey,
			ProblemName: &problem.ProblemName, AcCount: int(problem.ACCount)})
	}
	rows := make([]privateapi.ContestMatrixRow, 0, len(matrix.Rows))
	for _, row := range matrix.Rows {
		rank := row.Rank
		rows = append(rows, privateapi.ContestMatrixRow{UserId: uuidOf(row.UserID),
			Username: row.Username, Name: row.Name, ClassName: row.ClassName,
			AcCount: int(row.ACCount), Rank: &rank})
	}
	return privateapi.ContestMatrix{ContestId: uuidOf(matrix.ContestID),
		Platform: privateapi.Platform(matrix.Platform), Problems: problems, Rows: rows,
		OfficialRankAvailable: matrix.OfficialRankAvailable, GeneratedAt: matrix.GeneratedAt}
}

func mapCalendar(entries []app.CalendarEntry, now time.Time) []privateapi.CalendarEntry {
	out := make([]privateapi.CalendarEntry, 0, len(entries))
	for _, entry := range entries {
		duration := int(entry.DurationSeconds)
		out = append(out, privateapi.CalendarEntry{Id: uuidOf(entry.ID),
			Platform:          privateapi.Platform(entry.Platform),
			ExternalContestId: entry.ExternalContestID, Title: entry.Title, Url: &entry.URL,
			StartAt: entry.StartAt, EndAt: entry.EndAt, DurationSeconds: &duration,
			Phase:    privateapi.ContestPhase(domain.CalendarPhase(entry.StartAt, entry.EndAt, now)),
			RuleType: &entry.RuleType, Kind: &entry.Kind, LastSeenAt: &entry.LastSeenAt})
	}
	return out
}

var _ = fmt.Sprint
