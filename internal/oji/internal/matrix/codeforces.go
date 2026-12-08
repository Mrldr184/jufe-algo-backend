package matrix

// CodeForces matrix source: the public contest.standings API (08 §2.16-3).
//
// The official API allows an anonymous request for a regular contest only when it
// carries exactly contestId, and returns the complete public standings in one
// response: the problem list and every official rank. Problem keys are
// canonicalized with ojkit.CanonicalKey, so they match OJD's stored submission
// keys.
//
// Anonymous standings are unavailable for Gym/mashups (HTTP 400): that failure is
// returned, the caller degrades to the site-only matrix, and nothing is cached.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/clock"
)

const (
	codeforcesDefaultBaseURL = "https://codeforces.com/api/contest.standings"
	codeforcesTimeout        = 10 * time.Second
	codeforcesMinInterval    = 2 * time.Second
)

// CodeforcesSource implements app.MatrixSource for CodeForces.
type CodeforcesSource struct {
	baseURL string
	doer    fetch.HTTPDoer
	limiter *rateLimiter
	cache   *TTLCache[app.MatrixSnapshot]
	clock   clock.Clock
}

// NewCodeforcesSource builds the source with production defaults.
func NewCodeforcesSource(opts ...Option) *CodeforcesSource {
	cfg := newOptions(codeforcesDefaultBaseURL, codeforcesTimeout, opts)
	return &CodeforcesSource{
		baseURL: cfg.baseURL,
		doer:    cfg.doer,
		limiter: newRateLimiter(codeforcesMinInterval),
		cache:   NewTTLCache[app.MatrixSnapshot](cfg.clock, cfg.cacheMaxEntries),
		clock:   cfg.clock,
	}
}

// Platform returns the canonical platform name.
func (s *CodeforcesSource) Platform() string { return app.PlatformCodeforces }

// TTL is 1m while the contest is running (plus a 10m cooling tail, so late
// standings settle) and 6h afterwards. TTL lives on the single snapshot: the
// problem list and the rank map come from the same response, so they can never
// diverge (the legacy implementation nested a 6h meta cache above it).
func (s *CodeforcesSource) TTL(now time.Time, contest app.MatrixContest) time.Duration {
	if contest.StartAt.IsZero() || contest.EndAt == nil {
		return codeforcesFinishedTTL
	}
	liveUntil := contest.EndAt.Add(codeforcesLiveWindow)
	if !now.Before(contest.StartAt) && !now.After(liveUntil) {
		return codeforcesLiveTTL
	}
	return codeforcesFinishedTTL
}

// Fetch returns the cached snapshot or pulls contest.standings once.
func (s *CodeforcesSource) Fetch(ctx context.Context, contest app.MatrixContest) (app.MatrixSnapshot, error) {
	contestID, err := codeforcesContestID(contest.ExternalContestID)
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	ttl := s.TTL(s.clock.Now(), contest)
	return s.cache.GetOrLoad(ctx, "cf:"+contestID, ttl, func(loadCtx context.Context) (app.MatrixSnapshot, error) {
		return s.fetch(loadCtx, contestID)
	})
}

// fetch performs the one anonymous request and parses the standings.
func (s *CodeforcesSource) fetch(ctx context.Context, contestID string) (app.MatrixSnapshot, error) {
	endpoint, err := url.Parse(s.baseURL)
	if err != nil {
		return app.MatrixSnapshot{}, errors.New("codeforces matrix: invalid base url")
	}
	query := endpoint.Query()
	query.Set("contestId", contestID)
	endpoint.RawQuery = query.Encode()

	if err := s.limiter.wait(ctx); err != nil {
		return app.MatrixSnapshot{}, err
	}
	request, err := newRequest(ctx, endpoint.String())
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	body, err := fetchBody(s.doer, request)
	if err != nil {
		return app.MatrixSnapshot{}, fmt.Errorf("codeforces matrix: %w", err)
	}
	return parseCodeforcesStandings(body, contestID)
}

// codeforcesContestID validates the external id accepted by the API.
func codeforcesContestID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return "", errors.New("codeforces matrix: contest id is not numeric")
	}
	return strconv.FormatInt(id, 10), nil
}

type codeforcesStandings struct {
	Status  string `json:"status"`
	Comment string `json:"comment"`
	Result  struct {
		Problems []codeforcesProblem `json:"problems"`
		Rows     []codeforcesRow     `json:"rows"`
	} `json:"result"`
}

type codeforcesProblem struct {
	ContestID      int64  `json:"contestId"`
	ProblemsetName string `json:"problemsetName"`
	Index          string `json:"index"`
	Name           string `json:"name"`
}

type codeforcesRow struct {
	Rank  int `json:"rank"`
	Party struct {
		Members []struct {
			Handle string `json:"handle"`
		} `json:"members"`
	} `json:"party"`
}

// parseCodeforcesStandings maps one API response onto a matrix snapshot.
func parseCodeforcesStandings(body []byte, contestID string) (app.MatrixSnapshot, error) {
	var decoded codeforcesStandings
	if err := json.Unmarshal(body, &decoded); err != nil {
		return app.MatrixSnapshot{}, errors.New("codeforces matrix: decode standings failed")
	}
	if !strings.EqualFold(strings.TrimSpace(decoded.Status), "OK") {
		return app.MatrixSnapshot{}, errors.New("codeforces matrix: standings status is not OK")
	}
	problems := make([]app.MatrixProblem, 0, len(decoded.Result.Problems))
	seen := make(map[string]struct{}, len(decoded.Result.Problems))
	for _, problem := range decoded.Result.Problems {
		key, ok := codeforcesProblemKey(contestID, problem)
		if !ok {
			continue
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		name := strings.TrimSpace(problem.Name)
		if name == "" {
			name = key
		}
		problems = append(problems, app.MatrixProblem{Key: key, Name: name})
	}
	if len(problems) == 0 {
		return app.MatrixSnapshot{}, errors.New("codeforces matrix: standings has no problems")
	}
	return app.MatrixSnapshot{Problems: problems,
		OfficialRanks: codeforcesRankMap(decoded), OfficialAvailable: true}, nil
}

// codeforcesProblemKey mirrors the submission fetch key rule (contestId-index),
// with the official problemset name prefix when the API supplies one.
func codeforcesProblemKey(contestID string, problem codeforcesProblem) (string, bool) {
	parts := make([]string, 0, 3)
	if nameset := strings.TrimSpace(problem.ProblemsetName); nameset != "" {
		parts = append(parts, nameset)
	}
	if problem.ContestID > 0 {
		parts = append(parts, strconv.FormatInt(problem.ContestID, 10))
	} else {
		parts = append(parts, contestID)
	}
	if index := strings.TrimSpace(problem.Index); index != "" {
		parts = append(parts, index)
	}
	return ojkit.CanonicalKey(ojkit.CodeForces, strings.Join(parts, "-"))
}

// codeforcesRankMap keeps the first (best) rank per handle, lowercased so a
// binding's casing never misses the standings row.
func codeforcesRankMap(decoded codeforcesStandings) map[string]int {
	ranks := make(map[string]int, len(decoded.Result.Rows))
	for _, row := range decoded.Result.Rows {
		if row.Rank <= 0 {
			continue
		}
		for _, member := range row.Party.Members {
			handle := strings.ToLower(strings.TrimSpace(member.Handle))
			if handle == "" {
				continue
			}
			if _, exists := ranks[handle]; exists {
				continue
			}
			ranks[handle] = row.Rank
		}
	}
	return ranks
}
