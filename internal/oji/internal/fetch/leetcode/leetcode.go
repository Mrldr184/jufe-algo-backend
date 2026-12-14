// Package leetcode implements the LeetCode China (leetcode.cn) server-side
// fetcher. Only the China site is supported; a leetcode.com username is rejected
// explicitly (《数据从哪里来》).
//
// # Public surface
//
// Two anonymous HTTP calls are used (the noj-go fallback path is
// legacy-observed; 《数据从哪里来》 names the fields but not the URLs):
//
//   - POST {base}/graphql/ with one merged GraphQL document:
//     userProfilePublicProfile(userSlug).submissionProgress
//     {acTotal,totalSubmissions,acSubmissions} plus recentSubmissions (30 rows,
//     all statuses, with id/status/lang/submitTime/question{titleSlug,title,
//     translatedTitle,questionFrontendId});
//   - POST {base}/graphql/noj-go/ recentACSubmissions (15 accepted rows) only
//     when the recent-submission window is unavailable.
//
// The recent windows are capped at their documented sizes (30 all-status rows,
// 15 accepted rows): rows beyond the cap are ignored, never synthesized.
//
// 《数据从哪里来》 warns that this is not a public contract: when the recent window is
// unusable the fetcher degrades to the AC-only endpoint and records the actual
// source in Aggregate.RecentLogsSource ("recent_submissions" or "recent_ac").
// It never pads or forges rows to reach 30 (zero-fake-row rule). Status enum
// values are passed through verbatim (OJD normalizes verdicts); language ids are
// mapped to their display names, with unknown ids passed through unchanged.
//
// # Aggregates and checkpoints
//
// Batch.FullHistory is false: LeetCode exposes lifetime aggregates and a recent
// window, but never the historical submission stream. Aggregate carries total AC
// (acTotal), total submissions (totalSubmissions) and AC submissions
// (acSubmissions). There is no per-day aggregate: LeetCode does not participate
// in the window metrics, the heatmap, the recent-submission list or the WEEK
// ranking (《统计怎么算》), so no daily count is fetched or stored.
//
// LeetCode has no incremental checkpoint: Request.NeedAll and
// Request.SinceSubmitID are ignored. Every run reads the same fixed snapshot and
// replay is idempotent (OJD appends one platform snapshot and the view takes the
// max). A "full" run cannot retrieve older submissions because the platform does
// not expose them, so the fetcher must not synthesize them.
//
// # Time
//
// Submission times are Unix seconds and are returned as UTC instants.
//
// # Failure and traffic policy
//
// leetcode.cn is rate limited and non-public. The fetcher spaces its own requests
// (200ms) and retries 429/403 (plus transport errors) up to three times with a
// deterministic backoff; every other failure aborts the whole fetch so the worker
// keeps the previous data (《数据从哪里来》). A cross-user global limit belongs to the
// worker: package-level mutable state is forbidden (《测试怎么做》).
package leetcode

import (
	"context"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

// platformName is the canonical platform code stored by OJD (《数据长什么样》).
const platformName = string(ojkit.LeetCode)

const (
	// defaultBaseURL is the China site root; tests/proxies override it.
	defaultBaseURL = "https://leetcode.cn"
	// graphQLPath is the main public GraphQL endpoint.
	graphQLPath = "/graphql/"
	// graphQLNojPath is the endpoint serving the degraded recent-AC query.
	graphQLNojPath = "/graphql/noj-go/"
	// defaultMinInterval spaces two requests from the same fetcher.
	defaultMinInterval = 200 * time.Millisecond
	// defaultMaxAttempts is the total attempt budget (initial call included).
	defaultMaxAttempts = 3
	// defaultRetryBaseDelay is the first backoff step (1s, then 2s, ...).
	defaultRetryBaseDelay = time.Second
	// maxRetryDelay caps the deterministic backoff.
	maxRetryDelay = 4 * time.Second
	// maxResponseBytes rejects an oversized response instead of buffering it.
	maxResponseBytes = 8 << 20
)

// Fetcher implements fetch.Fetcher for LeetCode China.
type Fetcher struct {
	baseURL        string
	doer           fetch.HTTPDoer
	maxAttempts    int
	retryBaseDelay time.Duration
	limiter        *requestLimiter
}

// Option customizes a Fetcher.
type Option func(*Fetcher)

// New builds a LeetCode fetcher with production defaults.
func New(opts ...Option) *Fetcher {
	f := &Fetcher{
		baseURL:        defaultBaseURL,
		doer:           fetch.NewHTTPClient(0),
		maxAttempts:    defaultMaxAttempts,
		retryBaseDelay: defaultRetryBaseDelay,
		limiter:        newRequestLimiter(defaultMinInterval),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// WithBaseURL overrides the site root (tests, mirrors).
func WithBaseURL(rawURL string) Option {
	return func(f *Fetcher) {
		if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
			f.baseURL = strings.TrimRight(trimmed, "/")
		}
	}
}

// WithHTTPDoer injects a custom transport; nil keeps the shared client.
func WithHTTPDoer(doer fetch.HTTPDoer) Option {
	return func(f *Fetcher) { f.doer = fetch.NewHTTPDoer(doer) }
}

// WithRetry sets the attempt budget and the backoff base; 0 disables the delay.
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

// WithRateLimit sets the minimum gap between two requests; 0 disables it.
func WithRateLimit(interval time.Duration) Option {
	return func(f *Fetcher) { f.limiter = newRequestLimiter(interval) }
}

// Platform returns the canonical platform name stored by OJD.
func (f *Fetcher) Platform() string { return platformName }

// Fetch pulls the lifetime aggregate and the recent window.
//
// Request.NeedAll/Request.SinceSubmitID have no effect on LeetCode (see the
// package comment): the platform publishes no history cursor.
func (f *Fetcher) Fetch(ctx context.Context, req fetch.Request) (fetch.Batch, error) {
	slug, err := normalizeUsername(req.Username)
	if err != nil {
		return fetch.Batch{}, err
	}
	snapshot, err := f.fetchSnapshot(ctx, slug)
	if err != nil {
		return fetch.Batch{}, err
	}
	return buildBatch(snapshot)
}

// normalizeUsername validates the China-site user slug and rejects the
// international site explicitly (leetcode.com must never be silently queried).
//
// A rejected slug is an InvalidHandleError: the stored binding can never be fetched,
// so the worker must answer FETCH_HANDLE_INVALID (re-bind) instead of retrying. The
// hints are compile-time constants, never the user's input.
func normalizeUsername(raw string) (string, error) {
	slug := strings.TrimSpace(raw)
	if slug == "" {
		return "", &fetch.InvalidHandleError{Platform: platformName,
			Hint: "力扣绑定需要一个用户昵称（个人主页链接 /u/ 后面那段），请解绑后重新绑定。"}
	}
	if strings.Contains(strings.ToLower(slug), "leetcode.com") {
		return "", &fetch.InvalidHandleError{Platform: platformName,
			Hint: "力扣只支持中国站 leetcode.cn，请解绑后重新绑定。"}
	}
	if strings.ContainsAny(slug, " \t\r\n/?#") {
		return "", &fetch.InvalidHandleError{Platform: platformName,
			Hint: "力扣昵称不能包含空格或 / ? # 等字符，请解绑后重新绑定。"}
	}
	return slug, nil
}

// endpoint joins the configured base URL with a platform path.
func (f *Fetcher) endpoint(path string) string {
	return strings.TrimRight(f.baseURL, "/") + path
}

// fetchSnapshot resolves the lifetime progress plus the recent window, falling
// back to the AC-only endpoint when the recent-submission field is unusable.
func (f *Fetcher) fetchSnapshot(ctx context.Context, slug string) (snapshot, error) {
	merged, mergedErr := f.fetchMerged(ctx, slug)
	if mergedErr == nil && merged.recentAvailable {
		return snapshot{
			progress: merged.progress,
			recent:   merged.recent,
			source:   recentLogsSourceRecentSubmissions,
		}, nil
	}
	progress := merged.progress
	if mergedErr != nil {
		fetched, err := f.fetchProfile(ctx, slug)
		if err != nil {
			return snapshot{}, err
		}
		progress = fetched
	}
	recent, err := f.fetchRecentAC(ctx, slug)
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{progress: progress, recent: recent, source: recentLogsSourceRecentAC}, nil
}
