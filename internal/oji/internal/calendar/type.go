// Package calendar contains the pure platform-calendar fetchers used by the OJI
// contest-calendar sync (《数据从哪里来》, 《数据长什么样》).
//
// A fetcher is a pure HTTP reader: it never opens the database, never enqueues a
// River job and never retries. The caller upserts the returned rows
// (ojdata.contest_calendar is upsert-only; expired rows are kept) and keeps the
// previous snapshot when a fetch fails.
//
// Determinism: parsing the same fixture twice must yield identical slices, so
// fetchers normalize every time to UTC and use a stable order (Codeforces sorts by
// start time then id; the other platforms keep source order after de-duplication).
package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/platform/clock"
)

// Platform values are the ojdata.contest_calendar CHECK enum (《数据长什么样》) and the
// OpenAPI Platform enum, so a fetched row can be persisted without a mapping.
const (
	PlatformCodeForces = ojcatalog.CodeForces
	PlatformAtCoder    = ojcatalog.AtCoder
	PlatformLeetCode   = ojcatalog.LeetCode
)

// Contest is one platform calendar entry that has not been persisted yet.
//
// EndAt is computed by each platform fetcher from the advertised duration; the
// persistence layer stores duration_seconds = EndAt - StartAt.
type Contest struct {
	PlatformContestID string
	Title             string
	URL               string
	StartAt           time.Time
	EndAt             time.Time
	RuleType          string
	Source            string
}

// Fetcher pulls the calendar currently visible on one platform.
//
// One request per call and no retry: the scheduler calls it once per round and, on
// error, logs and keeps the previous data (《数据从哪里来》). Fetch never writes anything.
type Fetcher interface {
	Platform() string
	Fetch(ctx context.Context) ([]Contest, error)
}

// HTTPDoer is the subset of *http.Client the fetchers need, so tests can inject an
// httptest server client (or a custom transport) without touching the network.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

const (
	// DefaultTimeout bounds one calendar request (30s, matching the other OJ clients).
	DefaultTimeout = 30 * time.Second
	// BrowserUserAgent is sent on every request: some platform edges reject the
	// default Go user agent.
	BrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	// maxResponseBytes caps one response body (CF contest.list is ~400KB); an
	// oversized body is treated as an abnormal page, not buffered.
	maxResponseBytes = 8 << 20
)

// ErrUpstreamStatus means the platform answered a non-2xx status.
var ErrUpstreamStatus = errors.New("calendar: upstream returned a non-2xx status")

// orDefaultDoer supplies a 30s client when the caller injects none.
func orDefaultDoer(client HTTPDoer) HTTPDoer {
	if client == nil {
		return &http.Client{Timeout: DefaultTimeout}
	}
	return client
}

// orDefaultBase strips the trailing slash and applies the platform's official URL.
func orDefaultBase(baseURL, fallback string) string {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return fallback
	}
	return strings.TrimRight(trimmed, "/")
}

// orDefaultClock makes the production clock explicit at the composition root
// (business code never calls time.Now directly).
func orDefaultClock(clk clock.Clock) clock.Clock {
	if clk == nil {
		return clock.System{}
	}
	return clk
}

// endpoint joins an injected base URL with a platform path.
func endpoint(baseURL, path string) string {
	return strings.TrimRight(baseURL, "/") + path
}

// newRequest builds one browser-like request; no retry logic lives here.
func newRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", BrowserUserAgent)
	request.Header.Set("Accept", "*/*")
	return request, nil
}

// fetchBody performs exactly one request and returns the body. Non-2xx answers
// ErrUpstreamStatus; oversized bodies are rejected instead of buffered.
func fetchBody(client HTTPDoer, request *http.Request) ([]byte, error) {
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		return nil, fmt.Errorf("%w: HTTP %d", ErrUpstreamStatus, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("calendar: response exceeds %d bytes", maxResponseBytes)
	}
	return body, nil
}
