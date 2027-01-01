package http

// Part-2 OJD handlers: rankings, contests/matrix and the contest calendar.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/httpkit"
)

// GetRankings implements GET /api/rankings (read-model snapshot).
func (h *Handler) GetRankings(ctx context.Context, request privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	principal, err := requestPrincipal(ctx)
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
	limit, err := httpkit.DefaultLimits().ResolveOptional(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	query.Limit = limit
	rawCursor := ""
	if request.Params.Cursor != nil {
		rawCursor = *request.Params.Cursor
	}
	if rawCursor != "" {
		cursor, err := decodeRankCursor(rawCursor, h.now())
		if err != nil {
			return nil, err
		}
		query.Cursor = cursor
	}
	page, err := h.rankings.Get(ctx, principal, query)
	if err != nil {
		return nil, err
	}
	var myRank *privateapi.RankingRow
	if page.MyRank != nil {
		mapped := mapRankingRow(*page.MyRank)
		myRank = &mapped
	}
	result := privateapi.RankingsPage{Items: mapRankingRows(page.Items),
		Scope: privateapi.RankingScope(scopeOf(query)), Period: privateapi.RankingPeriod(periodOf(query)),
		GeneratedAt: page.GeneratedAt, ExpiresAt: page.ExpiresAt,
		Self: rankingSelfPath(query, rawCursor), First: rankingFirstPath(query),
		Prev: rankPrevLink(query, page, h.now()), Next: rankNextLink(query, page, h.now()),
		Last: rankingLastPath(query, page, h.now()), MyRank: myRank}
	return privateapi.GetRankings200JSONResponse(result), nil
}

// GetContests implements GET /api/contests.
func (h *Handler) GetContests(ctx context.Context, request privateapi.GetContestsRequestObject) (privateapi.GetContestsResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	rawCursor := ""
	if request.Params.Cursor != nil {
		rawCursor = *request.Params.Cursor
	}
	query, err := contestQueryFromRequest(principal, request.Params, rawCursor, h.now())
	if err != nil {
		return nil, err
	}
	page, err := h.contests.ListContests(ctx, principal, query)
	if err != nil {
		return nil, err
	}
	result := privateapi.ContestsPage{Items: mapContests(page.Items),
		Self: contestPath(query, rawCursor), First: contestFirstPath(query)}
	if page.HasMore && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		result.Next = contestNextLink(query, last, page.Snapshot, h.now())
	}
	return privateapi.GetContests200JSONResponse(result), nil
}

// contestQueryFromRequest decodes and normalizes GET /api/contests parameters.
func contestQueryFromRequest(principal app.Principal, params privateapi.GetContestsParams,
	rawCursor string, now time.Time) (app.ContestQuery, error) {
	query := app.ContestQuery{UserID: principal.UserID, Limit: 20}
	if params.UserId != nil {
		query.UserID = params.UserId.String()
	}
	if params.Platform != nil {
		query.Platform = strings.ToUpper(string(*params.Platform))
	}
	if params.Phase != nil {
		query.Phase = strings.ToUpper(string(*params.Phase))
	}
	if params.Scope != nil {
		query.Scope = string(*params.Scope)
	}
	if params.Q != nil {
		query.Q = *params.Q
	}
	query.From, query.To = params.From, params.To
	if params.Joined != nil {
		query.Joined = *params.Joined
	}
	limit, err := httpkit.DefaultLimits().ResolveOptional(params.Limit)
	if err != nil {
		return app.ContestQuery{}, err
	}
	query.Limit = limit
	if rawCursor != "" {
		cursor, decodeErr := decodeContestCursor(rawCursor, now)
		if decodeErr != nil {
			return app.ContestQuery{}, decodeErr
		}
		query.After = cursor
	}
	return app.NormalizeContestQuery(principal, query)
}

// resolveCalendarLimit validates the requested page size against the contract
// bound for GET /api/contest-calendar (limit 1..200, default 50). Out-of-range
// values (including an explicit 0) are rejected, never clamped or treated as
// absent (Zalando 160; R30-6); only nil (omitted) takes the default.
func resolveCalendarLimit(raw *int) (int, error) {
	limits := httpkit.Limits{Default: app.CalendarDefaultLimit, Max: app.CalendarMaxLimit}
	return limits.ResolveOptional(raw)
}

// GetContestCalendar implements GET /api/contest-calendar.
func (h *Handler) GetContestCalendar(ctx context.Context, request privateapi.GetContestCalendarRequestObject) (privateapi.GetContestCalendarResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	view := app.CalendarQueryView{}
	limit, err := resolveCalendarLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	view.Limit = limit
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
	rawCursor := ""
	if request.Params.Cursor != nil {
		rawCursor = *request.Params.Cursor
	}
	if rawCursor != "" {
		cursor, err := decodeCalendarCursor(rawCursor, h.now())
		if err != nil {
			return nil, err
		}
		view.After = cursor
	}
	page, err := h.contests.ListCalendar(ctx, principal, view)
	if err != nil {
		return nil, err
	}
	result := privateapi.ContestCalendarPage{Items: mapCalendar(page.Items, page.Snapshot),
		Self: calendarPath(view, rawCursor), First: calendarFirstPath(view)}
	if page.HasMore && len(page.Items) > 0 {
		result.Next = calendarNextLink(view, page.Items[len(page.Items)-1], page.Snapshot, h.now())
	}
	return privateapi.GetContestCalendar200JSONResponse(result), nil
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
		out = append(out, mapRankingRow(row))
	}
	return out
}

func mapRankingRow(row app.RankingRow) privateapi.RankingRow {
	item := privateapi.RankingRow{Rank: row.Rank, UserId: httpkit.MustUUID(row.UserID),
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
	return item
}

func ptrUUID(value uuid.UUID) *openapi_types.UUID {
	parsed := openapi_types.UUID(value)
	return &parsed
}

func mapContests(items []app.ContestItem) []privateapi.Contest {
	out := make([]privateapi.Contest, 0, len(items))
	for _, item := range items {
		row := item.Row
		contest := privateapi.Contest{Id: httpkit.MustUUID(row.ID), Platform: privateapi.Platform(row.Platform),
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

func mapCalendar(entries []app.CalendarEntry, now time.Time) []privateapi.CalendarEntry {
	out := make([]privateapi.CalendarEntry, 0, len(entries))
	for _, entry := range entries {
		duration := int(entry.DurationSeconds)
		out = append(out, privateapi.CalendarEntry{Id: httpkit.MustUUID(entry.ID),
			Platform:          privateapi.Platform(entry.Platform),
			ExternalContestId: entry.ExternalContestID, Title: entry.Title, Url: &entry.URL,
			StartAt: entry.StartAt, EndAt: entry.EndAt, DurationSeconds: &duration,
			Phase:    privateapi.ContestPhase(domain.CalendarPhase(entry.StartAt, entry.EndAt, now)),
			RuleType: &entry.RuleType, Kind: &entry.Kind, LastSeenAt: &entry.LastSeenAt})
	}
	return out
}

var _ = fmt.Sprint
