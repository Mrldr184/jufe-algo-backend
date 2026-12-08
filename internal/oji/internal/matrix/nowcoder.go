package matrix

// NowCoder matrix source (08 §2.16-3).
//
// NowCoder publishes no official-rank API, so this source only provides the
// problem list (and validates the contest page); official_rank_available is
// always false for NowCoder. The page is regular HTML but the contest metadata is
// embedded JSON, so the metadata is matched with the same compact patterns the
// legacy crawler used. A login/permission page (the "没有查看题目的权限" variant
// documented in 08 §5.1) must fail the fetch instead of being mistaken for a
// contest without problems.
//
// Problem keys use the contest problem index (canonicalized with
// ojkit.CanonicalKey). NowCoder submission keys are practice problem ids, so the
// two may not align; when they do not, mergeProblems appends the site columns
// (zero fake rows, no synthetic problems).

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

const (
	nowCoderDefaultBaseURL = "https://ac.nowcoder.com"
	nowCoderTimeout        = 10 * time.Second
	nowCoderPermissionMark = "没有查看题目的权限"
)

var (
	nowCoderNameRe         = regexp.MustCompile(`"name"\s*:\s*"([^"]+)"`)
	nowCoderStartTimeRe    = regexp.MustCompile(`"startTime"\s*:\s*(\d+)`)
	nowCoderEndTimeRe      = regexp.MustCompile(`"endTime"\s*:\s*(\d+)`)
	nowCoderProblemLinkRe  = regexp.MustCompile(`<a[^>]+href=["'](/acm/contest/(\d+)/([^"'/?#]+))["'][^>]*>([^<]*)</a>`)
	nowCoderProblemIndexRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*$`)
)

// NowCoderSource implements app.MatrixSource for NowCoder.
type NowCoderSource struct {
	baseURL string
	doer    fetch.HTTPDoer
	cache   *TTLCache[app.MatrixSnapshot]
}

// NewNowCoderSource builds the source.
func NewNowCoderSource(opts ...Option) *NowCoderSource {
	cfg := newOptions(nowCoderDefaultBaseURL, nowCoderTimeout, opts)
	return &NowCoderSource{baseURL: cfg.baseURL, doer: cfg.doer,
		cache: NewTTLCache[app.MatrixSnapshot](cfg.clock, cfg.cacheMaxEntries)}
}

// Platform returns the canonical platform name.
func (s *NowCoderSource) Platform() string { return app.PlatformNowCoder }

// TTL for the contest page (6h).
func (s *NowCoderSource) TTL(time.Time, app.MatrixContest) time.Duration { return nowCoderTTL }

// Fetch returns the cached problem list or pulls the contest page once.
func (s *NowCoderSource) Fetch(ctx context.Context, contest app.MatrixContest) (app.MatrixSnapshot, error) {
	contestID := strings.TrimSpace(contest.ExternalContestID)
	if contestID == "" {
		return app.MatrixSnapshot{}, errors.New("nowcoder matrix: empty contest id")
	}
	return s.cache.GetOrLoad(ctx, "nc:"+contestID, nowCoderTTL,
		func(loadCtx context.Context) (app.MatrixSnapshot, error) {
			return s.fetch(loadCtx, contestID)
		})
}

func (s *NowCoderSource) fetch(ctx context.Context, contestID string) (app.MatrixSnapshot, error) {
	endpoint := s.baseURL + "/acm/contest/" + url.PathEscape(contestID)
	request, err := newRequest(ctx, endpoint)
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	body, err := fetchBody(s.doer, request)
	if err != nil {
		return app.MatrixSnapshot{}, fmt.Errorf("nowcoder matrix: %w", err)
	}
	problems, err := parseNowCoderContest(body, contestID)
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	return app.MatrixSnapshot{Problems: problems, OfficialAvailable: false}, nil
}

// parseNowCoderContest validates the page and extracts its problem links.
func parseNowCoderContest(body []byte, contestID string) ([]app.MatrixProblem, error) {
	raw := string(body)
	if strings.Contains(raw, nowCoderPermissionMark) {
		return nil, errors.New("nowcoder matrix: contest page requires permission")
	}
	if !nowCoderNameRe.MatchString(raw) || !nowCoderStartTimeRe.MatchString(raw) ||
		!nowCoderEndTimeRe.MatchString(raw) {
		return nil, errors.New("nowcoder matrix: unexpected contest page")
	}
	problems := parseNowCoderProblems(raw, contestID)
	if len(problems) == 0 {
		return nil, errors.New("nowcoder matrix: page has no problem links")
	}
	return problems, nil
}

// parseNowCoderProblems keeps the contest's own problem links in page order.
func parseNowCoderProblems(raw, contestID string) []app.MatrixProblem {
	matches := nowCoderProblemLinkRe.FindAllStringSubmatch(raw, -1)
	problems := make([]app.MatrixProblem, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		if len(match) < 5 || strings.TrimSpace(match[2]) != contestID {
			continue
		}
		index := strings.TrimSpace(html.UnescapeString(match[3]))
		if !nowCoderProblemIndexRe.MatchString(index) {
			continue
		}
		key, ok := ojkit.CanonicalKey(ojkit.NowCoder, index)
		if !ok {
			continue
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		name := strings.TrimSpace(html.UnescapeString(match[4]))
		if name == "" {
			name = key
		}
		problems = append(problems, app.MatrixProblem{Key: key, Name: name})
	}
	return problems
}
