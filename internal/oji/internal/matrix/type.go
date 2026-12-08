// Package matrix implements the external sources behind the OJI contest matrix
// (08 §2.16-3, 03 §2.5).
//
// Each source is a pure HTTP reader for one OJ; it never writes ojdata and never
// opens a database. Fetching is cached in process (bounded TTL cache, built here
// and owned by the source) because the 6h/1m TTLs are an explicit exception to
// the "no cross-request cache" default: the matrix is assembled on the request
// path from public OJ endpoints that must not be hammered. A failed fetch is
// never cached, and the caller degrades to the site-only matrix.
//
// Privacy: source errors and logs never carry a handle/username. A handle is
// only used inside the request URL built by the rank source.
package matrix

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/platform/clock"
)

const (
	// maxResponseBytes rejects an oversized page instead of buffering it (CF
	// standings and the HTML pages are all well below this).
	maxResponseBytes = 8 << 20
	// maxCacheEntries bounds every per-source cache.
	maxCacheEntries = 256

	codeforcesLiveTTL     = time.Minute
	codeforcesFinishedTTL = 6 * time.Hour
	codeforcesLiveWindow  = 10 * time.Minute

	atCoderTasksTTL   = 6 * time.Hour
	atCoderHistoryTTL = 6 * time.Hour
	nowCoderTTL       = 6 * time.Hour
)

// options are the shared constructor knobs (base URL, transport, clock, cache).
type options struct {
	baseURL         string
	doer            fetch.HTTPDoer
	clock           clock.Clock
	cacheMaxEntries int
}

// Option customizes one source constructor.
type Option func(*options)

// WithBaseURL overrides the platform base URL (tests, mirrors).
func WithBaseURL(rawURL string) Option {
	return func(o *options) {
		if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
			o.baseURL = strings.TrimRight(trimmed, "/")
		}
	}
}

// WithHTTPDoer injects a transport (tests). Nil keeps the per-source default.
func WithHTTPDoer(doer fetch.HTTPDoer) Option {
	return func(o *options) {
		if doer != nil {
			o.doer = fetch.NewHTTPDoer(doer)
		}
	}
}

// WithClock injects the time source used by the cache/TTL decisions.
func WithClock(clk clock.Clock) Option {
	return func(o *options) {
		if clk != nil {
			o.clock = clk
		}
	}
}

// WithCacheMaxEntries overrides the bounded cache capacity (tests).
func WithCacheMaxEntries(entries int) Option {
	return func(o *options) {
		if entries > 0 {
			o.cacheMaxEntries = entries
		}
	}
}

// newOptions applies the caller options over per-source defaults.
func newOptions(defaultBase string, timeout time.Duration, opts []Option) options {
	cfg := options{
		baseURL:         defaultBase,
		doer:            fetch.NewHTTPClient(timeout),
		clock:           clock.System{},
		cacheMaxEntries: maxCacheEntries,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// newRequest builds a browser-like GET; every public OJ edge expects a UA.
func newRequest(ctx context.Context, endpoint string) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("matrix: build request failed")
	}
	request.Header.Set("User-Agent", fetch.BrowserUserAgent)
	request.Header.Set("Accept", "*/*")
	return request, nil
}

// fetchBody performs exactly one request. Error text never contains the URL
// (which can embed a handle) or the body: only a status/transport category.
func fetchBody(doer fetch.HTTPDoer, request *http.Request) ([]byte, error) {
	response, err := doer.Do(request)
	if err != nil {
		if ctxErr := request.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errors.New("matrix: request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10))
		return nil, fmt.Errorf("matrix: http status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, errors.New("matrix: read response failed")
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("matrix: response exceeds %d bytes", maxResponseBytes)
	}
	return body, nil
}

// rateLimiter spaces request starts at least interval apart. A buffered token
// schedules the next slot with time.AfterFunc, so no wall clock is read here
// (time.Now belongs to platform/clock).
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
