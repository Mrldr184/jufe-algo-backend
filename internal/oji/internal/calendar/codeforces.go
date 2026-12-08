package calendar

// Codeforces calendar: official contest.list API (source=api).
//
// Filter (legacy operator rule, 08 §2.16): keep every BEFORE/CODING contest plus
// FINISHED contests whose start is within the last 180 days; drop PENDING_SYSTEM_TEST
// and SYSTEM_TEST transitional phases (they reappear as FINISHED next round).
//
// Field mapping: platform_contest_id=contest.id, title=name,
// url=https://codeforces.com/contest/<id>, start_at=startTimeSeconds,
// end_at=start+durationSeconds, rule_type=type (CF/ICPC/IOI).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/platform/clock"
)

const (
	codeforcesBaseURL          = "https://codeforces.com"
	codeforcesContestListPath  = "/api/contest.list?gym=false"
	codeforcesContestURLPrefix = "https://codeforces.com/contest/"
	// codeforcesFinishedWindow keeps recently finished contests (by start time).
	codeforcesFinishedWindow = 180 * 24 * time.Hour
)

// CodeforcesFetcher is the Codeforces official-API calendar fetcher.
type CodeforcesFetcher struct {
	client  HTTPDoer
	baseURL string
	clock   clock.Clock
}

// NewCodeforcesFetcher builds the fetcher. client/baseURL/clock may be nil/empty,
// in which case the official endpoint and the system clock are used.
func NewCodeforcesFetcher(client HTTPDoer, baseURL string, clk clock.Clock) *CodeforcesFetcher {
	return &CodeforcesFetcher{
		client:  orDefaultDoer(client),
		baseURL: orDefaultBase(baseURL, codeforcesBaseURL),
		clock:   orDefaultClock(clk),
	}
}

// Platform implements Fetcher.
func (f *CodeforcesFetcher) Platform() string { return PlatformCodeForces }

// Fetch pulls contest.list once and parses it (no retry).
func (f *CodeforcesFetcher) Fetch(ctx context.Context) ([]Contest, error) {
	request, err := newRequest(ctx, http.MethodGet,
		endpoint(f.baseURL, codeforcesContestListPath), nil)
	if err != nil {
		return nil, err
	}
	body, err := fetchBody(f.client, request)
	if err != nil {
		return nil, err
	}
	return ParseCodeforcesContests(body, f.clock.Now())
}

// codeforcesContest mirrors the fields used from the API's Contest object.
type codeforcesContest struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Phase            string `json:"phase"`
	DurationSeconds  int64  `json:"durationSeconds"`
	StartTimeSeconds int64  `json:"startTimeSeconds"`
}

type codeforcesContestList struct {
	Status  string              `json:"status"`
	Comment string              `json:"comment"`
	Result  []codeforcesContest `json:"result"`
}

// ParseCodeforcesContests parses a contest.list response. It returns an error when
// the API reports failure, so a broken upstream never looks like an empty calendar.
func ParseCodeforcesContests(body []byte, now time.Time) ([]Contest, error) {
	var response codeforcesContestList
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("codeforces calendar: decode contest.list: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(response.Status), "OK") {
		comment := strings.TrimSpace(response.Comment)
		if comment == "" {
			comment = "unknown error"
		}
		return nil, fmt.Errorf("codeforces contest.list failed: %s", comment)
	}
	threshold := now.Add(-codeforcesFinishedWindow).Unix()
	contests := make([]Contest, 0, len(response.Result))
	seen := make(map[string]struct{}, len(response.Result))
	for _, row := range response.Result {
		contest, ok := codeforcesContestOf(row, threshold)
		if !ok {
			continue
		}
		if _, duplicate := seen[contest.PlatformContestID]; duplicate {
			continue
		}
		seen[contest.PlatformContestID] = struct{}{}
		contests = append(contests, contest)
	}
	sort.SliceStable(contests, func(i, j int) bool {
		if !contests[i].StartAt.Equal(contests[j].StartAt) {
			return contests[i].StartAt.Before(contests[j].StartAt)
		}
		return contests[i].PlatformContestID < contests[j].PlatformContestID
	})
	return contests, nil
}

// codeforcesContestOf applies the phase/window filter to one API row.
func codeforcesContestOf(row codeforcesContest, finishedThreshold int64) (Contest, bool) {
	switch strings.ToUpper(strings.TrimSpace(row.Phase)) {
	case "BEFORE", "CODING":
		// Keep every future/running contest regardless of start time.
	case "FINISHED":
		if row.StartTimeSeconds < finishedThreshold {
			return Contest{}, false
		}
	default:
		return Contest{}, false
	}
	if row.ID <= 0 || row.StartTimeSeconds <= 0 {
		return Contest{}, false
	}
	contestID := strconv.FormatInt(row.ID, 10)
	duration := time.Duration(row.DurationSeconds) * time.Second
	if duration < 0 {
		duration = 0
	}
	startAt := time.Unix(row.StartTimeSeconds, 0).UTC()
	return Contest{
		PlatformContestID: contestID,
		Title:             strings.TrimSpace(row.Name),
		URL:               codeforcesContestURLPrefix + contestID,
		StartAt:           startAt,
		EndAt:             startAt.Add(duration),
		RuleType:          strings.TrimSpace(row.Type),
		Source:            "api",
	}, true
}
