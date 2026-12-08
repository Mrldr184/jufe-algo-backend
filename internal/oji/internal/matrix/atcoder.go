package matrix

// AtCoder matrix sources (08 §2.16-3).
//
// AtCoder has no contest-wide standings endpoint usable anonymously, so the site
// is split in two independent caches:
//
//   - tasks page (/contests/{id}/tasks): the problem list, cached 6h;
//   - per-user history (/users/{handle}/history/json): the official place of one
//     user in one contest, cached 6h and reused across contests.
//
// The split is what makes "a new member binds mid-contest" cheap: the problem
// table does not have to be re-fetched when only the set of handles changes.
// HTML is parsed into a tree (golang.org/x/net/html) instead of regexes, and a
// page with no task links fails loudly (a layout change must not look like an
// empty problem list).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/ojkit"
)

const (
	atCoderDefaultBaseURL = "https://atcoder.jp"
	atCoderTaskTimeout    = 8 * time.Second
	atCoderHistoryTimeout = 8 * time.Second
)

// AtCoderTaskSource implements app.MatrixSource (problem list only).
type AtCoderTaskSource struct {
	baseURL string
	doer    fetch.HTTPDoer
	cache   *TTLCache[app.MatrixSnapshot]
}

// NewAtCoderTaskSource builds the tasks-page source.
func NewAtCoderTaskSource(opts ...Option) *AtCoderTaskSource {
	cfg := newOptions(atCoderDefaultBaseURL, atCoderTaskTimeout, opts)
	return &AtCoderTaskSource{baseURL: cfg.baseURL, doer: cfg.doer,
		cache: NewTTLCache[app.MatrixSnapshot](cfg.clock, cfg.cacheMaxEntries)}
}

// Platform returns the canonical platform name.
func (s *AtCoderTaskSource) Platform() string { return app.PlatformAtCoder }

// TTL for the problem list (6h).
func (s *AtCoderTaskSource) TTL(time.Time, app.MatrixContest) time.Duration {
	return atCoderTasksTTL
}

// Fetch returns the cached task list or pulls the tasks page once.
func (s *AtCoderTaskSource) Fetch(ctx context.Context, contest app.MatrixContest) (app.MatrixSnapshot, error) {
	contestID := strings.TrimSpace(contest.ExternalContestID)
	if contestID == "" {
		return app.MatrixSnapshot{}, errors.New("atcoder matrix: empty contest id")
	}
	return s.cache.GetOrLoad(ctx, "at:tasks:"+contestID, atCoderTasksTTL,
		func(loadCtx context.Context) (app.MatrixSnapshot, error) {
			return s.fetch(loadCtx, contestID)
		})
}

func (s *AtCoderTaskSource) fetch(ctx context.Context, contestID string) (app.MatrixSnapshot, error) {
	endpoint := s.baseURL + "/contests/" + url.PathEscape(contestID) + "/tasks"
	request, err := newRequest(ctx, endpoint)
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	body, err := fetchBody(s.doer, request)
	if err != nil {
		return app.MatrixSnapshot{}, fmt.Errorf("atcoder tasks: %w", err)
	}
	problems, err := parseAtCoderTasks(body, contestID)
	if err != nil {
		return app.MatrixSnapshot{}, err
	}
	return app.MatrixSnapshot{Problems: problems, OfficialAvailable: false}, nil
}

// parseAtCoderTasks extracts the task links of one contest in page order.
func parseAtCoderTasks(body []byte, contestID string) ([]app.MatrixProblem, error) {
	document, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("atcoder tasks: parse html failed")
	}
	prefix := "/contests/" + contestID + "/tasks/"
	problems := make([]app.MatrixProblem, 0, 8)
	positions := make(map[string]int, 8)
	walkElements(document, func(node *html.Node) {
		if node.Data != "a" {
			return
		}
		href := strings.TrimSpace(attribute(node, "href"))
		if !strings.HasPrefix(href, prefix) {
			return
		}
		taskID := strings.TrimPrefix(href, prefix)
		if cut := strings.IndexAny(taskID, "?#"); cut >= 0 {
			taskID = taskID[:cut]
		}
		key, ok := ojkit.CanonicalKey(ojkit.AtCoder, taskID)
		if !ok {
			return
		}
		name := strings.TrimSpace(textContent(node))
		if position, duplicate := positions[key]; duplicate {
			// The tasks table links the task twice (letter link + title link); keep
			// the more descriptive title without reordering the columns.
			if len(name) > len(problems[position].Name) {
				problems[position].Name = name
			}
			return
		}
		if name == "" {
			name = key
		}
		positions[key] = len(problems)
		problems = append(problems, app.MatrixProblem{Key: key, Name: name})
	})
	if len(problems) == 0 {
		return nil, errors.New("atcoder tasks: page has no task links")
	}
	return problems, nil
}

// walkElements calls visit for every element node in document order.
func walkElements(node *html.Node, visit func(*html.Node)) {
	if node.Type == html.ElementNode {
		visit(node)
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		walkElements(child, visit)
	}
}

// attribute returns one attribute value ("" when absent).
func attribute(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

// textContent concatenates the text nodes below node.
func textContent(node *html.Node) string {
	var builder strings.Builder
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.TextNode {
			builder.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return builder.String()
}

// AtCoderHistorySource implements app.RankSource (per-user official place).
type AtCoderHistorySource struct {
	baseURL string
	doer    fetch.HTTPDoer
	cache   *TTLCache[[]atCoderHistoryItem]
}

type atCoderHistoryItem struct {
	Place             int    `json:"Place"`
	ContestScreenName string `json:"ContestScreenName"`
}

// NewAtCoderHistorySource builds the history source.
func NewAtCoderHistorySource(opts ...Option) *AtCoderHistorySource {
	cfg := newOptions(atCoderDefaultBaseURL, atCoderHistoryTimeout, opts)
	return &AtCoderHistorySource{baseURL: cfg.baseURL, doer: cfg.doer,
		cache: NewTTLCache[[]atCoderHistoryItem](cfg.clock, cfg.cacheMaxEntries)}
}

// FetchRank returns the user's official place in contest. found=false with a nil
// error means the history was fetched successfully but has no matching entry.
func (s *AtCoderHistorySource) FetchRank(ctx context.Context, contest app.MatrixContest,
	handle string) (int, bool, error) {
	handle = strings.TrimSpace(handle)
	if handle == "" {
		return 0, false, errors.New("atcoder history: empty handle")
	}
	history, err := s.cache.GetOrLoad(ctx, "at:history:"+strings.ToLower(handle), atCoderHistoryTTL,
		func(loadCtx context.Context) ([]atCoderHistoryItem, error) {
			return s.fetch(loadCtx, handle)
		})
	if err != nil {
		return 0, false, err
	}
	for _, item := range history {
		if item.Place > 0 && atCoderHistoryMatches(contest.ExternalContestID, item) {
			return item.Place, true, nil
		}
	}
	return 0, false, nil
}

func (s *AtCoderHistorySource) fetch(ctx context.Context, handle string) ([]atCoderHistoryItem, error) {
	endpoint := s.baseURL + "/users/" + url.PathEscape(handle) + "/history/json"
	request, err := newRequest(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	body, err := fetchBody(s.doer, request)
	if err != nil {
		return nil, fmt.Errorf("atcoder history: %w", err)
	}
	var history []atCoderHistoryItem
	if err := json.Unmarshal(body, &history); err != nil {
		return nil, errors.New("atcoder history: decode failed")
	}
	return history, nil
}

// atCoderHistoryMatches compares an entry with the contest id: the API returns
// ContestScreenName as "<contest>.contest.atcoder.jp" (and occasionally with a
// suffix), so a prefix match on the "<contest>." boundary is exact enough.
func atCoderHistoryMatches(contestID string, item atCoderHistoryItem) bool {
	id := strings.ToLower(strings.TrimSpace(contestID))
	if id == "" {
		return false
	}
	screenName := strings.ToLower(strings.TrimSpace(item.ContestScreenName))
	return screenName == id+".contest.atcoder.jp" || strings.HasPrefix(screenName, id+".")
}
