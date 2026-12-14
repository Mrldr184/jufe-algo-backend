// Package codeforces implements the CodeForces server-side fetcher through the
// public user.status API (《数据从哪里来》).
//
// Fidelity to the legacy spider:
//   - one page holds 1000 submissions and pagination starts at from=1;
//   - requests are spaced at least 2s apart (the API limit is 1 req/2s);
//   - a page is retried up to 5 times for transient failures (transport error,
//     429/502/503/504, "Call limit exceeded");
//   - verdicts are passed through untouched (OK/WRONG_ANSWER/...); OJD
//     normalizes them later;
//   - problem keys are contestId+index (problemsetName+index for acmsguru) and
//     are canonicalized with ojekit.CanonicalKey before leaving this package.
package codeforces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

// platformName is the canonical platform code stored by OJD (《数据长什么样》).
const platformName = string(ojkit.CodeForces)

const (
	defaultBaseURL        = "https://codeforces.com/api/user.status"
	defaultPageSize       = 1000
	defaultMinInterval    = 2200 * time.Millisecond
	defaultMaxAttempts    = 5
	defaultRetryBaseDelay = time.Second
	maxResponseBytes      = 8 << 20
)

// Fetcher implements fetch.Fetcher for CodeForces.
type Fetcher struct {
	baseURL        string
	doer           fetch.HTTPDoer
	pageSize       int
	maxAttempts    int
	retryBaseDelay time.Duration
	limiter        *rateLimiter
}

// Option customizes a Fetcher.
type Option func(*Fetcher)

// New builds a CodeForces fetcher with production defaults.
func New(opts ...Option) *Fetcher {
	f := &Fetcher{
		baseURL:        defaultBaseURL,
		doer:           fetch.NewHTTPClient(0),
		pageSize:       defaultPageSize,
		maxAttempts:    defaultMaxAttempts,
		retryBaseDelay: defaultRetryBaseDelay,
		limiter:        newRateLimiter(defaultMinInterval),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// WithBaseURL overrides the API endpoint (tests, proxies).
func WithBaseURL(rawURL string) Option {
	return func(f *Fetcher) {
		if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
			f.baseURL = trimmed
		}
	}
}

// WithHTTPDoer injects a custom transport; nil keeps the shared client.
func WithHTTPDoer(doer fetch.HTTPDoer) Option {
	return func(f *Fetcher) { f.doer = fetch.NewHTTPDoer(doer) }
}

// WithPageSize overrides the submissions per page (fixture tests).
func WithPageSize(size int) Option {
	return func(f *Fetcher) {
		if size > 0 {
			f.pageSize = size
		}
	}
}

// WithRateLimit sets the minimum gap between two API requests; 0 disables it.
func WithRateLimit(interval time.Duration) Option {
	return func(f *Fetcher) { f.limiter = newRateLimiter(interval) }
}

// WithRetry sets the per-page attempt budget and the base backoff delay.
func WithRetry(maxAttempts int, baseDelay time.Duration) Option {
	return func(f *Fetcher) {
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		f.maxAttempts = maxAttempts
		if baseDelay < 0 {
			baseDelay = 0
		}
		f.retryBaseDelay = baseDelay
	}
}

// Platform returns the canonical platform name stored by OJD.
func (f *Fetcher) Platform() string { return platformName }

// Fetch pulls the user's submissions.
//
// NeedAll rebuilds history from from=1. Otherwise SinceSubmitID is the newest
// already-stored CodeForces submission id (decimal); pages are read until that
// id is reached and older rows are filtered out.
func (f *Fetcher) Fetch(ctx context.Context, req fetch.Request) (fetch.Batch, error) {
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return fetch.Batch{}, errors.New("codeforces: username is empty")
	}
	since, hasSince, err := parseSince(req.SinceSubmitID)
	if err != nil {
		return fetch.Batch{}, err
	}
	rows, err := f.fetchRows(ctx, username, req.NeedAll, since, hasSince)
	if err != nil {
		return fetch.Batch{}, err
	}
	return buildBatch(rows)
}

func parseSince(raw string) (int64, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, nil
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id < 0 {
		return 0, false, fmt.Errorf("codeforces: invalid since submit id %q", raw)
	}
	return id, true, nil
}

func (f *Fetcher) fetchRows(ctx context.Context, username string, needAll bool, since int64, hasSince bool) ([]apiSubmission, error) {
	from := 1
	seen := make(map[int64]struct{})
	rows := make([]apiSubmission, 0, f.pageSize)
	for {
		page, err := f.fetchPage(ctx, username, from, f.pageSize)
		if err != nil {
			return nil, err
		}
		for _, row := range page {
			if _, ok := seen[row.ID]; ok {
				continue
			}
			seen[row.ID] = struct{}{}
			rows = append(rows, row)
		}
		if !f.hasMore(page, needAll, hasSince, since) {
			break
		}
		from += len(page)
	}
	if !needAll && hasSince {
		rows = keepAfter(rows, since)
	}
	return rows, nil
}

// hasMore reports whether another page can still contain unseen rows.
func (f *Fetcher) hasMore(page []apiSubmission, needAll, hasSince bool, since int64) bool {
	if len(page) < f.pageSize {
		return false
	}
	if needAll {
		return true
	}
	if !hasSince {
		return false
	}
	for _, row := range page {
		if row.ID <= since {
			return false
		}
	}
	return true
}

func keepAfter(rows []apiSubmission, since int64) []apiSubmission {
	kept := rows[:0]
	for _, row := range rows {
		if row.ID > since {
			kept = append(kept, row)
		}
	}
	return kept
}

func (f *Fetcher) fetchPage(ctx context.Context, username string, from, count int) ([]apiSubmission, error) {
	var lastErr error
	for attempt := 1; attempt <= f.maxAttempts; attempt++ {
		page, err := f.fetchPageOnce(ctx, username, from, count)
		if err == nil {
			return page, nil
		}
		lastErr = err
		if !isTransient(err) || attempt == f.maxAttempts {
			break
		}
		if waitErr := sleepContext(ctx, time.Duration(attempt*attempt)*f.retryBaseDelay); waitErr != nil {
			return nil, waitErr
		}
	}
	return nil, lastErr
}

func (f *Fetcher) fetchPageOnce(ctx context.Context, username string, from, count int) ([]apiSubmission, error) {
	endpoint, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, fmt.Errorf("codeforces: parse base url: %w", err)
	}
	query := endpoint.Query()
	query.Set("handle", username)
	query.Set("from", strconv.Itoa(from))
	query.Set("count", strconv.Itoa(count))
	endpoint.RawQuery = query.Encode()

	if err := f.limiter.wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("codeforces: build request: %w", err)
	}
	resp, err := f.doer.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &apiError{cause: fetch.NewFailure(fetch.FailureTransport, platformName, err), retryable: true}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &apiError{cause: fetch.NewFailure(fetch.FailureTransport, platformName, err)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &apiError{
			statusCode: resp.StatusCode,
			body:       errorPreview(body),
			cause:      failureForStatus(resp.StatusCode, body),
			retryable:  retryableStatus(resp.StatusCode),
		}
	}
	var decoded apiResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, &apiError{cause: fetch.NewFailure(fetch.FailureParse, platformName, err)}
	}
	if decoded.Status != "OK" {
		comment := strings.TrimSpace(decoded.Comment)
		if comment == "" {
			comment = decoded.Status
		}
		return nil, &apiError{body: "api status: " + comment, cause: statusFailureFromComment(comment), retryable: retryableComment(comment)}
	}
	return decoded.Result, nil
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isTransient(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.retryable
}

func errorPreview(body []byte) string {
	const limit = 512
	text := strings.TrimSpace(string(body))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// rateLimiter spaces request starts at least interval apart. A buffered token
// schedules the next slot with time.AfterFunc, so no wall-clock read is needed
// (time.Now is reserved for platform/clock).
type rateLimiter struct {
	interval time.Duration
	tokens   chan struct{}
}

func newRateLimiter(interval time.Duration) *rateLimiter {
	limiter := &rateLimiter{interval: interval, tokens: make(chan struct{}, 1)}
	limiter.tokens <- struct{}{}
	return limiter
}

func (l *rateLimiter) wait(ctx context.Context) error {
	if l.interval <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.tokens:
	}
	time.AfterFunc(l.interval, func() { l.tokens <- struct{}{} })
	return nil
}

// apiError keeps the retry decision (retryable) and the bounded body preview for
// logs; cause carries the structured classification the worker maps to error_code.
type apiError struct {
	statusCode int
	body       string
	cause      *fetch.FetchError
	retryable  bool
}

func (e *apiError) Error() string {
	switch {
	case e.statusCode > 0:
		return fmt.Sprintf("codeforces: http %d: %s", e.statusCode, e.body)
	case e.body != "":
		return "codeforces: " + e.body
	case e.cause != nil:
		return e.cause.Error()
	default:
		return "codeforces: request failed"
	}
}

func (e *apiError) Unwrap() error {
	if e.cause == nil {
		return nil
	}
	return e.cause
}
