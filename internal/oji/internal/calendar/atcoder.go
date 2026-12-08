package calendar

// AtCoder calendar: official /contests/ list page HTML (source=html).
//
// The page groups contests into div#contest-table-{action,permanent,upcoming,daily,
// recent}. We parse only action (ongoing), upcoming and recent (last 90 days);
// Permanent and Daily are long-running/daily practice tables and are skipped.
// A contest may appear in both action and upcoming, so rows are de-duplicated by
// contest id (first section wins).
//
// The parser uses regexp over the table rows instead of an HTML library: the goal is
// a small pure dependency-free package, and the fixture locks the row shape. When the
// page structure changes, Fetch must fail (and the caller keeps the old snapshot),
// never silently return an empty calendar.

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/platform/clock"
)

const (
	atCoderBaseURL        = "https://atcoder.jp"
	atCoderContestsPath   = "/contests/"
	atCoderContestURLBase = "https://atcoder.jp/contests/"
	atCoderStartLayout    = "2006-01-02 15:04:05-0700"
	atCoderRecentWindow   = 90 * 24 * time.Hour
	atCoderSourceHTML     = "html"
	atCoderOtherRuleType  = "OTHER"
)

// atCoderSection is one contest table we want to read. RecentOnly applies the
// 90-day window; action/upcoming keep everything.
type atCoderSection struct {
	DOMID      string
	RecentOnly bool
}

var (
	atCoderRowPattern   = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	atCoderTimePattern  = regexp.MustCompile(`(?s)<time[^>]*>(.*?)</time>`)
	atCoderLinkPattern  = regexp.MustCompile(`(?s)<a\s+href=["']/contests/([^"'?#\s]+)["'][^>]*>(.*?)</a>`)
	atCoderCellPattern  = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)
	atCoderTagPattern   = regexp.MustCompile(`<[^>]*>`)
	atCoderSpacePattern = regexp.MustCompile(`\s+`)
)

// AtCoderFetcher is the AtCoder list-page calendar fetcher.
type AtCoderFetcher struct {
	client  HTTPDoer
	baseURL string
	clock   clock.Clock
}

// NewAtCoderFetcher builds the fetcher. client/baseURL/clock may be nil/empty, in
// which case the official endpoint and the system clock are used.
func NewAtCoderFetcher(client HTTPDoer, baseURL string, clk clock.Clock) *AtCoderFetcher {
	return &AtCoderFetcher{
		client:  orDefaultDoer(client),
		baseURL: orDefaultBase(baseURL, atCoderBaseURL),
		clock:   orDefaultClock(clk),
	}
}

// Platform implements Fetcher.
func (f *AtCoderFetcher) Platform() string { return PlatformAtCoder }

// Fetch pulls /contests/ once and parses it (no retry).
func (f *AtCoderFetcher) Fetch(ctx context.Context) ([]Contest, error) {
	request, err := newRequest(ctx, http.MethodGet, endpoint(f.baseURL, atCoderContestsPath), nil)
	if err != nil {
		return nil, err
	}
	body, err := fetchBody(f.client, request)
	if err != nil {
		return nil, err
	}
	return ParseAtCoderContests(body, f.clock.Now())
}

// ParseAtCoderContests parses the visible contest tables. An error is returned when
// rows exist but none is usable: that is the signal of a changed page structure.
func ParseAtCoderContests(body []byte, now time.Time) ([]Contest, error) {
	page := string(body)
	recentThreshold := now.Add(-atCoderRecentWindow)
	// Ordered: earlier sections win on duplicate contest ids.
	sections := []atCoderSection{
		{DOMID: "contest-table-action"},
		{DOMID: "contest-table-upcoming"},
		{DOMID: "contest-table-recent", RecentOnly: true},
	}
	contests := make([]Contest, 0)
	seen := make(map[string]struct{})
	rows := 0
	for _, section := range sections {
		for _, match := range atCoderRowPattern.FindAllStringSubmatch(atCoderTableBody(page, section.DOMID), -1) {
			rows++
			contest, ok := atCoderContestOf(match[1], section.RecentOnly, recentThreshold)
			if !ok {
				continue
			}
			if _, duplicate := seen[contest.PlatformContestID]; duplicate {
				continue
			}
			seen[contest.PlatformContestID] = struct{}{}
			contests = append(contests, contest)
		}
	}
	if rows > 0 && len(contests) == 0 {
		return nil, fmt.Errorf("atcoder calendar: parsed %d rows but none usable; page structure may have changed", rows)
	}
	return contests, nil
}

// atCoderTableBody returns the <tbody>...</tbody> block of one section div, or "".
func atCoderTableBody(page, sectionID string) string {
	sectionStart := strings.Index(page, `id="`+sectionID+`"`)
	if sectionStart < 0 {
		return ""
	}
	tbodyStart := strings.Index(page[sectionStart:], "<tbody")
	if tbodyStart < 0 {
		return ""
	}
	tbodyStart += sectionStart
	tbodyEnd := strings.Index(page[tbodyStart:], "</tbody>")
	if tbodyEnd < 0 {
		return ""
	}
	return page[tbodyStart : tbodyStart+tbodyEnd]
}

// atCoderContestOf converts one table row, applying the section's recent window.
func atCoderContestOf(row string, recentOnly bool, recentThreshold time.Time) (Contest, bool) {
	timeMatch := atCoderTimePattern.FindStringSubmatch(row)
	if len(timeMatch) != 2 {
		return Contest{}, false
	}
	startAt, err := time.Parse(atCoderStartLayout, atCoderText(timeMatch[1]))
	if err != nil {
		return Contest{}, false
	}
	startAt = startAt.UTC()
	if recentOnly && startAt.Before(recentThreshold) {
		return Contest{}, false
	}
	link := atCoderLinkPattern.FindStringSubmatch(row)
	if len(link) != 3 {
		return Contest{}, false
	}
	contestID := strings.Trim(strings.TrimSpace(link[1]), "/")
	if contestID == "" || strings.Contains(contestID, "/") {
		return Contest{}, false
	}
	title := atCoderText(link[2])
	if title == "" {
		return Contest{}, false
	}
	cells := atCoderCellPattern.FindAllStringSubmatch(row, -1)
	if len(cells) < 3 {
		return Contest{}, false
	}
	duration := time.Duration(atCoderDuration(atCoderText(cells[2][1]))) * time.Second
	return Contest{
		PlatformContestID: contestID,
		Title:             title,
		URL:               atCoderContestURLBase + contestID,
		StartAt:           startAt,
		EndAt:             startAt.Add(duration),
		RuleType:          atCoderRuleType(contestID),
		Source:            atCoderSourceHTML,
	}, true
}

// atCoderText strips tags, collapses whitespace and decodes HTML entities.
func atCoderText(fragment string) string {
	text := atCoderTagPattern.ReplaceAllString(fragment, " ")
	text = atCoderSpacePattern.ReplaceAllString(text, " ")
	return strings.TrimSpace(html.UnescapeString(text))
}

// atCoderDuration converts "HH:MM" (including durations above 24h such as 240:00)
// into seconds; malformed text yields 0 (EndAt == StartAt is still a valid row).
func atCoderDuration(text string) int {
	parts := strings.Split(strings.TrimSpace(text), ":")
	if len(parts) != 2 {
		return 0
	}
	hours, errHours := strconv.Atoi(strings.TrimSpace(parts[0]))
	minutes, errMinutes := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errHours != nil || errMinutes != nil || hours < 0 || minutes < 0 {
		return 0
	}
	return hours*3600 + minutes*60
}

// atCoderRuleType maps the contest-id prefix to the platform's series label; unknown
// series are OTHER so the column never holds an unstable value.
func atCoderRuleType(contestID string) string {
	id := strings.ToLower(strings.TrimSpace(contestID))
	end := 0
	for end < len(id) && id[end] >= 'a' && id[end] <= 'z' {
		end++
	}
	switch id[:end] {
	case "abc":
		return "ABC"
	case "arc":
		return "ARC"
	case "agc":
		return "AGC"
	case "ahc":
		return "AHC"
	default:
		return atCoderOtherRuleType
	}
}
