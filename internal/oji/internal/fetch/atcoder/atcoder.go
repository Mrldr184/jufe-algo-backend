// Package atcoder implements the AtCoder server-side fetcher through the
// atcoder-api v3 user/submissions JSON endpoint (《数据从哪里来》).
//
// The endpoint is time based: from_second is an inclusive lower bound on
// epoch_second and at most 500 submissions are returned per call. A full
// history starts from 0 and advances from_second to the newest epoch second of
// each full page; an incremental run reuses Request.SinceSubmitID as that
// epoch-second checkpoint. Boundary rows repeat across pages, so submission ids
// are deduplicated.
package atcoder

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
const platformName = string(ojkit.AtCoder)

const (
	defaultBaseURL   = "https://atc.luckysan.top/atcoder/atcoder-api/v3/user/submissions"
	defaultPageSize  = 500
	defaultPageDelay = 300 * time.Millisecond
	maxResponseBytes = 8 << 20
)

// Fetcher implements fetch.Fetcher for AtCoder.
type Fetcher struct {
	baseURL   string
	doer      fetch.HTTPDoer
	pageSize  int
	pageDelay time.Duration
}

// Option customizes a Fetcher.
type Option func(*Fetcher)

// New builds an AtCoder fetcher with production defaults.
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

// WithBaseURL overrides the API endpoint (tests, mirrors).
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

// WithPageDelay sets the pause between two pages; 0 disables it.
func WithPageDelay(delay time.Duration) Option {
	return func(f *Fetcher) {
		if delay < 0 {
			delay = 0
		}
		f.pageDelay = delay
	}
}

// Platform returns the canonical platform name stored by OJD.
func (f *Fetcher) Platform() string { return platformName }

// Fetch pulls the user's submissions.
//
// NeedAll rebuilds history from from_second=0. Otherwise SinceSubmitID is the
// newest already-stored submission epoch second (decimal). An incremental run
// without a checkpoint falls back to a full history because this package has no
// clock seam; the worker should persist a checkpoint after the first full sync.
func (f *Fetcher) Fetch(ctx context.Context, req fetch.Request) (fetch.Batch, error) {
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return fetch.Batch{}, errors.New("atcoder: username is empty")
	}
	checkpoint, hasCheckpoint, err := parseCheckpoint(req.SinceSubmitID)
	if err != nil {
		return fetch.Batch{}, err
	}
	rows, err := f.fetchRows(ctx, username, req.NeedAll, checkpoint, hasCheckpoint)
	if err != nil {
		return fetch.Batch{}, err
	}
	return buildBatch(rows)
}

func parseCheckpoint(raw string) (int64, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, nil
	}
	second, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || second < 0 {
		return 0, false, fmt.Errorf("atcoder: invalid since checkpoint %q", raw)
	}
	return second, true, nil
}

func (f *Fetcher) fetchRows(ctx context.Context, username string, needAll bool, checkpoint int64, hasCheckpoint bool) ([]apiSubmission, error) {
	fromSecond := int64(0)
	if !needAll && hasCheckpoint {
		fromSecond = checkpoint
	}
	seen := make(map[int64]struct{})
	rows := make([]apiSubmission, 0, f.pageSize)
	for {
		page, err := f.fetchPage(ctx, username, fromSecond)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		fresh, newest := collectNew(page, seen)
		rows = append(rows, fresh...)
		if len(page) < f.pageSize {
			break
		}
		if newest <= fromSecond || len(fresh) == 0 {
			// The mirror repeats the same window: unusable data, not an empty history.
			return nil, fetch.NewFailure(fetch.FailureDataUnavailable, platformName, nil)
		}
		fromSecond = newest
		if err := sleepContext(ctx, f.pageDelay); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// collectNew deduplicates the boundary row repeated across pages and reports
// the newest epoch second of the page.
func collectNew(page []apiSubmission, seen map[int64]struct{}) ([]apiSubmission, int64) {
	fresh := make([]apiSubmission, 0, len(page))
	newest := int64(0)
	for _, row := range page {
		if row.EpochSecond > newest {
			newest = row.EpochSecond
		}
		if _, ok := seen[row.ID]; ok {
			continue
		}
		seen[row.ID] = struct{}{}
		fresh = append(fresh, row)
	}
	return fresh, newest
}

func (f *Fetcher) fetchPage(ctx context.Context, username string, fromSecond int64) ([]apiSubmission, error) {
	endpoint, err := url.Parse(f.baseURL)
	if err != nil {
		return nil, fmt.Errorf("atcoder: parse base url: %w", err)
	}
	query := endpoint.Query()
	query.Set("user", username)
	query.Set("from_second", strconv.FormatInt(fromSecond, 10))
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("atcoder: build request: %w", err)
	}
	resp, err := f.doer.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fetch.NewFailure(fetch.FailureTransport, platformName, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fetch.NewFailure(fetch.FailureTransport, platformName, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fetch.NewStatusFailure(platformName, resp.StatusCode, nil)
	}
	var rows []apiSubmission
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fetch.NewFailure(fetch.FailureParse, platformName, err)
	}
	return rows, nil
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

// buildBatch converts API rows into the shared fetch contract.
//
// The submissions endpoint carries no task title, so the task id doubles as the
// display name (legacy behaviour); problem key is the canonical task id.
func buildBatch(rows []apiSubmission) (fetch.Batch, error) {
	submissions := make([]fetch.Submission, 0, len(rows))
	for _, row := range rows {
		problemID := strings.TrimSpace(row.ProblemID)
		key, ok := ojkit.CanonicalKey(ojkit.AtCoder, problemID)
		if !ok {
			return fetch.Batch{}, fmt.Errorf("atcoder: submission %d has no problem key", row.ID)
		}
		submissions = append(submissions, fetch.Submission{
			ExternalSubmitID: strconv.FormatInt(row.ID, 10),
			ProblemKey:       key,
			ProblemName:      problemID,
			Verdict:          row.Result,
			Language:         row.Language,
			ContestID:        strings.TrimSpace(row.ContestID),
			SubmittedAt:      time.Unix(row.EpochSecond, 0).UTC(),
		})
	}
	solved := fetch.DeriveSolved(submissions, func(verdict string) bool {
		return strings.EqualFold(strings.TrimSpace(verdict), "AC")
	})
	return fetch.Batch{
		Platform:    string(ojkit.AtCoder),
		Submissions: submissions,
		Solved:      solved,
		FullHistory: true,
	}, nil
}

type apiSubmission struct {
	ID            int64  `json:"id"`
	EpochSecond   int64  `json:"epoch_second"`
	ProblemID     string `json:"problem_id"`
	ContestID     string `json:"contest_id"`
	UserID        string `json:"user_id"`
	Language      string `json:"language"`
	Result        string `json:"result"`
	ExecutionTime int    `json:"execution_time"`
}
