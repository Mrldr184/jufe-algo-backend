// Package http is OJD's thin HTTP adapter: decode -> use case -> generated types.
//
// Implements the six OJD operations of the private contract
// (getSubmissions/getSubmission/getUserStatistics/getUserStatisticsHeatmap/
// getUserStatisticsPlatforms/postProblemsResolve). No SQL, no business rules.
package http

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
)

// requestPrincipal returns the caller the platform router resolved once per private
// request; every OJD handler reads it from the request context.
func requestPrincipal(ctx context.Context) (app.Principal, error) {
	found, err := authz.FromContext(ctx)
	if err != nil {
		return app.Principal{}, err
	}
	return app.Principal{UserID: found.UserID, Role: string(found.Role)}, nil
}

// Handler implements the OJD slice of privateapi.StrictServerInterface.
type Handler struct {
	submissions *app.SubmissionService
	statistics  *app.StatisticsService
	rankings    *app.RankingService
	contests    *app.ContestService
	resolve     *app.ResolveService
	now         func() time.Time
}

// New builds the OJD HTTP handler.
func New(submissions *app.SubmissionService, statistics *app.StatisticsService,
	rankings *app.RankingService, contests *app.ContestService,
	resolve *app.ResolveService, clock clock.Clock) *Handler {
	return &Handler{submissions: submissions, statistics: statistics, rankings: rankings,
		contests: contests, resolve: resolve, now: clock.Now}
}

// GetSubmissions implements GET /api/submissions.
func (h *Handler) GetSubmissions(ctx context.Context, request privateapi.GetSubmissionsRequestObject) (privateapi.GetSubmissionsResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	query, err := submissionQuery(principal, request.Params, h.now())
	if err != nil {
		return nil, err
	}
	items, hasMore, availability, err := h.submissions.List(ctx, principal, query)
	if err != nil {
		return nil, err
	}
	rawCursor := ""
	if request.Params.Cursor != nil {
		rawCursor = *request.Params.Cursor
	}
	first := submissionPageURL(query, "")
	page := privateapi.SubmissionsPage{
		Items:        mapSubmissions(items),
		Availability: mapSubmissionAvailability(availability),
		Self:         submissionPageURL(query, rawCursor),
		First:        first,
	}
	if hasMore && len(items) > 0 {
		page.Next = submissionNextLink(query, items[len(items)-1], h.now())
	}
	return privateapi.GetSubmissions200JSONResponse(page), nil
}

// GetSubmission implements GET /api/submissions/{id}.
func (h *Handler) GetSubmission(ctx context.Context, request privateapi.GetSubmissionRequestObject) (privateapi.GetSubmissionResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	item, err := h.submissions.Get(ctx, principal, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetSubmission200JSONResponse(mapSubmission(item)), nil
}

// GetUserStatistics implements GET /api/users/{id}/statistics.
func (h *Handler) GetUserStatistics(ctx context.Context, request privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	period := ""
	if request.Params.Period != nil {
		period = string(*request.Params.Period)
	}
	stats, err := h.statistics.Statistics(ctx, principal, request.Id.String(), period)
	if err != nil {
		return nil, err
	}
	return privateapi.GetUserStatistics200JSONResponse(mapStatistics(stats)), nil
}

// GetUserStatisticsHeatmap implements GET /api/users/{id}/statistics/heatmap.
func (h *Handler) GetUserStatisticsHeatmap(ctx context.Context, request privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	mode := "SUBMIT"
	if request.Params.Mode != nil {
		mode = string(*request.Params.Mode)
	}
	heatmap, err := h.statistics.Heatmap(ctx, principal, request.Id.String(),
		request.Params.From.Time, request.Params.To.Time, mode)
	if err != nil {
		return nil, err
	}
	return privateapi.GetUserStatisticsHeatmap200JSONResponse(mapHeatmap(heatmap)), nil
}

// GetUserStatisticsPlatforms implements GET /api/users/{id}/statistics/platforms.
func (h *Handler) GetUserStatisticsPlatforms(ctx context.Context, request privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	principal, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.statistics.Platforms(ctx, principal, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetUserStatisticsPlatforms200JSONResponse(privateapi.PlatformStatisticsList{
		Items: mapPlatforms(rows),
	}), nil
}

// PostProblemsResolve implements POST /api/problems/resolve (pure parsing).
func (h *Handler) PostProblemsResolve(ctx context.Context, request privateapi.PostProblemsResolveRequestObject) (privateapi.PostProblemsResolveResponseObject, error) {
	if _, err := requestPrincipal(ctx); err != nil {
		return nil, err
	}
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	text := ""
	if request.Body.Text != nil {
		text = *request.Body.Text
	}
	// urls is optional in the contract: nil means "not provided" and maps to no
	// inputs (text alone is a valid request). Never pass the pointer through.
	urls := []string{}
	if request.Body.Urls != nil {
		urls = *request.Body.Urls
	}
	items, err := h.resolve.Resolve(ctx, urls, text)
	if err != nil {
		return nil, err
	}
	return privateapi.PostProblemsResolve200JSONResponse(privateapi.ProblemResolveResponse{
		Items: mapResolveItems(items),
	}), nil
}

// ── helpers ───────────────────────────────────────────────────────────

// submissionQuery turns the request parameters into the app query.
func submissionQuery(principal app.Principal, params privateapi.GetSubmissionsParams, now time.Time) (app.SubmissionQuery, error) {
	query := app.SubmissionQuery{UserID: principal.UserID, Limit: 20}
	if params.UserId != nil {
		query.UserID = params.UserId.String()
	}
	if params.Platform != nil {
		query.Platform = strings.ToUpper(string(*params.Platform))
	}
	if params.Verdict != nil {
		query.Verdict = string(*params.Verdict)
	}
	if params.ContestId != nil {
		query.ContestID = *params.ContestId
	}
	query.From, query.To = params.From, params.To
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 100 {
			return app.SubmissionQuery{}, problem.ErrInvalid("limit 必须在 1..100 之间。")
		}
		query.Limit = *params.Limit
	}
	if params.Cursor != nil && *params.Cursor != "" {
		cursor, err := httpkit.DecodeCursor(*params.Cursor, now)
		if err != nil {
			return app.SubmissionQuery{}, err
		}
		at, id, ok := splitCursorKey(cursor.Key)
		if !ok {
			return app.SubmissionQuery{}, problem.ErrInvalid("参数 cursor 不合法。")
		}
		query.CursorAt, query.CursorID = &at, id
	}
	return query, nil
}

func splitCursorKey(key string) (time.Time, string, bool) {
	parts := strings.SplitN(key, "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return at, parts[1], true
}

func cursorKey(last app.Submission) string {
	return last.SubmittedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID
}

// submissionNextLink points after last within the same filters.
func submissionNextLink(query app.SubmissionQuery, last app.Submission, now time.Time) *string {
	encoded, err := httpkit.EncodeCursor(cursorKey(last), now.Add(httpkit.DefaultCursorTTL))
	if err != nil {
		return nil
	}
	link := submissionPageURL(query, encoded)
	return &link
}

// submissionPageURL rebuilds a requestable page URL preserving every filter
// (user_id, platform, verdict, contest_id, from, to) and the effective limit.
func submissionPageURL(query app.SubmissionQuery, cursor string) string {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(query.Limit))
	if query.UserID != "" {
		values.Set("user_id", query.UserID)
	}
	if query.Platform != "" {
		values.Set("platform", query.Platform)
	}
	if query.Verdict != "" {
		values.Set("verdict", query.Verdict)
	}
	if query.ContestID != "" {
		values.Set("contest_id", query.ContestID)
	}
	if query.From != nil {
		values.Set("from", query.From.UTC().Format(time.RFC3339Nano))
	}
	if query.To != nil {
		values.Set("to", query.To.UTC().Format(time.RFC3339Nano))
	}
	if cursor != "" {
		values.Set("cursor", cursor)
	}
	return "/api/submissions?" + values.Encode()
}

// mapping helpers

func mapSubmissions(items []app.Submission) []privateapi.Submission {
	out := make([]privateapi.Submission, 0, len(items))
	for _, item := range items {
		out = append(out, mapSubmission(item))
	}
	return out
}

func mapSubmission(item app.Submission) privateapi.Submission {
	id, _ := uuid.Parse(item.ID)
	userID, _ := uuid.Parse(item.UserID)
	createdAt := item.CreatedAt
	return privateapi.Submission{
		Id: openapi_types.UUID(id), UserId: openapi_types.UUID(userID),
		Platform: privateapi.Platform(item.Platform), ProblemKey: item.ProblemKey,
		ProblemName: &item.ProblemName, ExternalSubmitId: &item.ExternalSubmitID,
		Verdict: privateapi.Verdict(item.Verdict), Language: &item.Language,
		SubmittedAt: item.SubmittedAt.UTC(), ContestId: &item.ContestID, CreatedAt: &createdAt,
	}
}

// uuidOf parses a stored uuid string (ingest guarantees valid UUIDv7).
func uuidOf(raw string) openapi_types.UUID {
	parsed, _ := uuid.Parse(raw)
	return openapi_types.UUID(parsed)
}

func mapSubmissionAvailability(a domain.Availability) privateapi.SubmissionAvailability {
	return privateapi.SubmissionAvailability{HistoryAvailable: a.SubmitHistoryAvailable,
		ExcludedPlatforms: mapPlatformCodes(a.ExcludedPlatforms)}
}

func mapStatisticsAvailability(a domain.Availability) privateapi.StatisticsAvailability {
	return privateapi.StatisticsAvailability{SubmitHistoryAvailable: a.SubmitHistoryAvailable,
		AcDetailAvailable: a.ACDetailAvailable, ExcludedPlatforms: mapPlatformCodes(a.ExcludedPlatforms)}
}

func mapPlatformCodes(codes []string) []privateapi.Platform {
	out := make([]privateapi.Platform, 0, len(codes))
	for _, code := range codes {
		out = append(out, privateapi.Platform(code))
	}
	return out
}

func mapStatistics(s app.Statistics) privateapi.UserStatistics {
	return privateapi.UserStatistics{
		UserId: uuidOf(s.UserID), Period: privateapi.StatsPeriod(s.Period),
		SolvedProblems: int(s.SolvedProblems), AcSubmits: int(s.ACSubmits), Submits: int(s.Submits),
		ActiveDays: int(s.ActiveDays), LastSubmitAt: s.LastSubmitAt,
		Availability: mapStatisticsAvailability(s.Availability),
	}
}

func mapHeatmap(h app.Heatmap) privateapi.Heatmap {
	days := make([]privateapi.HeatmapDay, 0, len(h.Days))
	for _, day := range h.Days {
		item := privateapi.HeatmapDay{Date: openapi_types.Date{Time: day.Date}, Submits: int(day.Count)}
		if h.Mode == "AC" {
			count := int(day.Count)
			item.Ac = &count
		}
		days = append(days, item)
	}
	totals := &privateapi.HeatmapTotals{Submits: int(h.TotalSubmits), Ac: nil}
	if h.TotalAC != nil {
		ac := int(*h.TotalAC)
		totals.Ac = &ac
	}
	return privateapi.Heatmap{From: openapi_types.Date{Time: h.From}, To: openapi_types.Date{Time: h.To},
		Mode: privateapi.HeatmapMode(h.Mode), Days: days, Totals: totals,
		Availability: mapStatisticsAvailability(h.Availability)}
}

func mapPlatforms(rows []app.PlatformRow) []privateapi.PlatformStatistics {
	out := make([]privateapi.PlatformStatistics, 0, len(rows))
	for _, row := range rows {
		item := privateapi.PlatformStatistics{Platform: privateapi.Platform(row.Platform), Bound: row.Bound}
		if row.Solved != nil {
			value := int(*row.Solved)
			item.Solved = &value
		}
		if row.ACSubmits != nil {
			value := int(*row.ACSubmits)
			item.AcSubmits = &value
		}
		if row.Submits != nil {
			value := int(*row.Submits)
			item.Submits = &value
		}
		submitHistory, dailyAC := row.SubmitHistoryAvailable, row.DailyACAvailable
		item.SubmitHistoryAvailable, item.DailyAcAvailable = &submitHistory, &dailyAC
		item.ObservedAt = row.ObservedAt
		item.PreviousObservedAt = row.PreviousObservedAt
		if row.PreviousSolved != nil {
			value := int(*row.PreviousSolved)
			item.PreviousSolved = &value
		}
		if row.Delta24H != nil {
			value := int(*row.Delta24H)
			item.Delta24h = &value
		}
		out = append(out, item)
	}
	return out
}

func mapResolveItems(items []app.ResolveItem) []privateapi.ProblemResolveItem {
	out := make([]privateapi.ProblemResolveItem, 0, len(items))
	for _, item := range items {
		entry := privateapi.ProblemResolveItem{Input: item.Input, Recognized: item.Recognized,
			ProblemKey: item.ProblemKey, ProblemName: item.ProblemName, Url: item.URL}
		if item.Platform != "" {
			platform := privateapi.ProblemResolveItemPlatform(item.Platform)
			entry.Platform = &platform
		}
		out = append(out, entry)
	}
	return out
}
