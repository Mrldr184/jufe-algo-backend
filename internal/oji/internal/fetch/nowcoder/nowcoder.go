// Package nowcoder implements the NowCoder (牛客) server-side fetcher by parsing
// the public practice-submission HTML page (08 §5.1: NowCoder exposes no public
// submission JSON, so HTML is the public source and a layout change must fail
// loudly instead of being mistaken for "the user has no submissions").
//
// # Source and page shape
//
// One page is
//
//	GET {base}/acm/contest/profile/{uid}/practice-coding?pageSize=100&page=N
//
// The endpoint and page layout are legacy-observed: 08 §5.1 records that NowCoder
// has no public JSON and that its HTML is the fragile part, but not the
// submission URL. Request.Username must be NowCoder's numeric user id. The page
// lists practice submissions newest first; each row has nine cells: run id,
// problem link, verdict, score, time, memory, code length, language and submit
// time (Asia/Shanghai wall clock, "2006-01-02 15:04:05"). The problem key is extracted
// from /acm/problem/{problemId} and canonicalized with ojkit.CanonicalKey, so two
// spellings of the same problem collapse at the fetch boundary (ADR-018).
//
// Verdicts are passed through verbatim; OJD owns the normalization. The statuses
// the legacy fetcher observed are 答案正确 (AC), 答案错误 (WA), 运行超时 (TLE),
// 运行错误 (RE), 内存超限 (MLE), 编译错误 (CE), 输出超限 (OLE), 格式错误 (PE)
// and 部分正确 (partial score, not AC). OJD's verdict table currently recognizes
// the accepted aliases only, so extending it with the other statuses is an
// OJD-side follow-up (out of this package's scope).
//
// # Incremental checkpoint
//
// Request.SinceSubmitID is the decimal NowCoder run id of the newest submission
// already ingested, i.e. the maximum Submission.ExternalSubmitID of the previous
// batch. Run ids are unique, increasing integers and the page lists rows newest
// first, so:
//
//   - incremental (NeedAll=false, checkpoint set): read from page 1 and stop at
//     the first page that contains a run id at or below the checkpoint, keeping
//     only rows strictly above it. New submissions are prepended, so a page
//     boundary can only shift towards older rows: at worst a page repeats rows
//     (deduplicated by run id), never skips one. This is why the checkpoint can
//     be the run id alone and older pages are not re-fetched.
//   - full history (NeedAll=true): ignore the checkpoint and read every page
//     until a short/empty page (bounded by maxPages). A full rebuild is the only
//     way to backfill rows older than the checkpoint.
//   - first sync (NeedAll=false, no checkpoint): read only the newest page,
//     exactly like the first CodeForces page. The worker must start a new binding
//     as a full rebuild (oj.sync_states.pending_full_sync) or the older history is
//     never read; the next run starts from the checkpoint this page produces.
//
// # Failure policy
//
// There is no retry and no cross-request rate limit: 08 §5.1 documents no NowCoder
// submission API or rate-limit rule. Pages are requested sequentially with a
// polite 300ms gap (the legacy fetcher sent them back to back). Any non-200
// status, oversized or unreadable page, unexpected content (login/permission
// page), malformed row or unparsable timestamp fails the whole fetch. Failing is
// deliberate: the worker keeps the previous data (08 §2.7), while skipping a row
// could advance the checkpoint past it and lose it permanently.
//
// The legacy fetcher additionally unioned an internal gw-c.nowcoder.com
// training-history JSON endpoint. 08 §5.1 says NowCoder has no public JSON; this
// package therefore stays on the documented public HTML surface and training
// submissions are not fetched (recorded as an open item).
package nowcoder

import (
	"context"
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

const (
	// defaultBaseURL is the NowCoder site root; tests/proxies override it.
	defaultBaseURL = "https://ac.nowcoder.com"
	// profilePathFormat is the practice-submission page; %s is the numeric uid.
	profilePathFormat = "/acm/contest/profile/%s/practice-coding"
	// defaultPageSize is the page size the public profile page is documented to
	// accept (the legacy fetcher used 100).
	defaultPageSize = 100
	// defaultPageDelay is a politeness gap between two page requests.
	defaultPageDelay = 300 * time.Millisecond
	// maxPages bounds a runaway full-history walk (500 * 100 rows).
	maxPages = 500
	// maxResponseBytes rejects an oversized page instead of buffering it.
	maxResponseBytes = 8 << 20
)

// Fetcher implements fetch.Fetcher for NowCoder.
type Fetcher struct {
	baseURL   string
	doer      fetch.HTTPDoer
	pageSize  int
	pageDelay time.Duration
}

// Option customizes a Fetcher.
type Option func(*Fetcher)

// New builds a NowCoder fetcher with production defaults.
func New(opts ...Option) *Fetcher {
	f := &Fetcher{
		baseURL:   defaultBaseURL,
		doer:      fetch.NewHTTPClient(0),
		pageSize:  defaultPageSize,
		pageDelay: defaultPageDelay,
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

// WithPageSize overrides the page size (test seam; production keeps 100).
func WithPageSize(size int) Option {
	return func(f *Fetcher) {
		if size > 0 {
			f.pageSize = size
		}
	}
}

// WithPageDelay sets the gap between two page requests; 0 disables it.
func WithPageDelay(delay time.Duration) Option {
	return func(f *Fetcher) {
		if delay < 0 {
			delay = 0
		}
		f.pageDelay = delay
	}
}

// Platform returns the canonical platform name stored by OJD.
func (f *Fetcher) Platform() string { return string(ojkit.NowCoder) }

// Fetch pulls the user's practice submissions.
//
// The checkpoint semantics are documented on the package: NeedAll rebuilds the
// whole practice history, otherwise SinceSubmitID is the newest already-ingested
// run id.
func (f *Fetcher) Fetch(ctx context.Context, req fetch.Request) (fetch.Batch, error) {
	username := strings.TrimSpace(req.Username)
	if err := validateUsername(username); err != nil {
		return fetch.Batch{}, err
	}
	checkpoint, hasCheckpoint, err := parseCheckpoint(req.SinceSubmitID)
	if err != nil {
		return fetch.Batch{}, err
	}
	rows, err := f.fetchRows(ctx, username, req.NeedAll, checkpoint, hasCheckpoint)
	if err != nil {
		return fetch.Batch{}, err
	}
	return buildBatch(rows), nil
}

// invalidHandleHint is the fixed, operator-facing message for a bound handle that
// is not NowCoder's numeric user id (legacy nickname bindings). The sync worker
// copies it to sync_states.last_error verbatim, so it must stay free of user
// input and upstream text.
const invalidHandleHint = "牛客绑定需要数字 ID（个人主页链接里的那串数字），请解绑后重新绑定。"

// validateUsername requires NowCoder's numeric user id (the profile page is
// uid-based; the legacy fetcher also only fetched numeric handles).
//
// A non-numeric handle is a typed fetch.InvalidHandleError: Fetch returns it before
// any HTTP request, and the sync worker surfaces the hint to the user instead of a
// generic 404/parse failure.
func validateUsername(username string) error {
	if username == "" {
		return errors.New("nowcoder: username is empty")
	}
	if len(username) > 20 || !isDigits(username) {
		return &fetch.InvalidHandleError{Platform: string(ojkit.NowCoder), Hint: invalidHandleHint}
	}
	return nil
}

// parseCheckpoint reads SinceSubmitID as a decimal run id; empty means absent.
func parseCheckpoint(raw string) (int64, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, nil
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return 0, false, fmt.Errorf("nowcoder: invalid since checkpoint %q", raw)
	}
	return id, true, nil
}

// fetchRows walks the profile pages according to the package checkpoint rules.
func (f *Fetcher) fetchRows(ctx context.Context, username string, needAll bool, checkpoint int64, hasCheckpoint bool) ([]profileRow, error) {
	seen := make(map[int64]struct{})
	rows := make([]profileRow, 0, f.pageSize)
	for page := 1; ; page++ {
		parsed, err := f.fetchPage(ctx, username, page)
		if err != nil {
			return nil, err
		}
		fresh := appendFresh(parsed, seen)
		rows = append(rows, fresh...)
		if len(parsed) < f.pageSize || len(fresh) == 0 {
			break
		}
		if !needAll && (!hasCheckpoint || reachesCheckpoint(parsed, checkpoint)) {
			break
		}
		if page >= maxPages {
			return nil, fmt.Errorf("nowcoder: pagination exceeded %d pages", maxPages)
		}
		if err := sleepContext(ctx, f.pageDelay); err != nil {
			return nil, err
		}
	}
	if !needAll && hasCheckpoint {
		rows = keepAfter(rows, checkpoint)
	}
	return rows, nil
}

// pageEndpoint builds one profile page URL, keeping any path prefix of the
// injected base URL (the production base has none).
func (f *Fetcher) pageEndpoint(username string, page int) (string, error) {
	endpoint, err := url.Parse(f.baseURL)
	if err != nil {
		return "", fmt.Errorf("nowcoder: parse base url: %w", err)
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + fmt.Sprintf(profilePathFormat, url.PathEscape(username))
	query := endpoint.Query()
	query.Set("pageSize", strconv.Itoa(f.pageSize))
	query.Set("page", strconv.Itoa(page))
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

// fetchPage performs one page request and parses it.
func (f *Fetcher) fetchPage(ctx context.Context, username string, page int) ([]profileRow, error) {
	endpoint, err := f.pageEndpoint(username, page)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("nowcoder: build request: %w", err)
	}
	response, err := f.doer.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("nowcoder: request failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("nowcoder: read response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("nowcoder: response exceeds %d bytes", maxResponseBytes)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nowcoder: http %d: %s", response.StatusCode, errorPreview(body))
	}
	return parseProfilePage(body)
}

// appendFresh adds rows whose run id was not seen in this fetch and returns them.
func appendFresh(page []profileRow, seen map[int64]struct{}) []profileRow {
	fresh := make([]profileRow, 0, len(page))
	for _, row := range page {
		if _, duplicate := seen[row.ID]; duplicate {
			continue
		}
		seen[row.ID] = struct{}{}
		fresh = append(fresh, row)
	}
	return fresh
}

// reachesCheckpoint reports whether a page has reached the checkpoint (newest
// first ordering means every later page is older).
func reachesCheckpoint(page []profileRow, checkpoint int64) bool {
	for _, row := range page {
		if row.ID <= checkpoint {
			return true
		}
	}
	return false
}

// keepAfter drops rows that were already ingested.
func keepAfter(rows []profileRow, checkpoint int64) []profileRow {
	kept := rows[:0]
	for _, row := range rows {
		if row.ID > checkpoint {
			kept = append(kept, row)
		}
	}
	return kept
}

// isDigits reports whether s is a non-empty ASCII digit string.
func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// errorPreview bounds an error body so an HTML page never leaks into the error.
func errorPreview(body []byte) string {
	const limit = 512
	text := strings.TrimSpace(string(body))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

// sleepContext waits between two page requests and honours cancellation.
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
