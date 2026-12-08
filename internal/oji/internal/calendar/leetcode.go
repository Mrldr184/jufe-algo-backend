package calendar

// LeetCode (China) calendar: anonymous GraphQL contestUpcomingContests
// (source=graphql).
//
// The public endpoint only exposes the next few contests, so every fetched row is
// kept. LeetCode has no official contest id: the stable key is
// "lc-" + hex(sha256(titleCn|startTime))[:16], which makes repeated crawls upsert
// into the same row.
//
// URL is derived from the Chinese title ("第 N 场周赛" / "第 N 场双周赛"); when the
// title does not carry a contest number we fall back to the contest home page.
// rule_type is Weekly / Biweekly / LeetCode (other contests).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	leetCodeBaseURL           = "https://leetcode.cn"
	leetCodeGraphQLPath       = "/graphql/"
	leetCodeContestPageURL    = "https://leetcode.cn/contest/"
	leetCodeWeeklyURLPrefix   = "https://leetcode.cn/contest/weekly-contest-"
	leetCodeBiweeklyURLPrefix = "https://leetcode.cn/contest/biweekly-contest-"
	leetCodeGraphQLQuery      = `query contestUpcomingContests { contestUpcomingContests { title titleCn startTime duration } }`
)

var (
	leetCodeWeeklyPattern   = regexp.MustCompile(`第\s*([0-9]+)\s*场周赛`)
	leetCodeBiweeklyPattern = regexp.MustCompile(`第\s*([0-9]+)\s*场双周赛`)
)

// LeetCodeFetcher is the LeetCode China calendar fetcher.
type LeetCodeFetcher struct {
	client  HTTPDoer
	baseURL string
}

// NewLeetCodeFetcher builds the fetcher. client/baseURL may be nil/empty, in which
// case the official endpoint is used.
func NewLeetCodeFetcher(client HTTPDoer, baseURL string) *LeetCodeFetcher {
	return &LeetCodeFetcher{
		client:  orDefaultDoer(client),
		baseURL: orDefaultBase(baseURL, leetCodeBaseURL),
	}
}

// Platform implements Fetcher.
func (f *LeetCodeFetcher) Platform() string { return PlatformLeetCode }

// Fetch posts the GraphQL query once and parses the answer (no retry).
func (f *LeetCodeFetcher) Fetch(ctx context.Context) ([]Contest, error) {
	payload, err := json.Marshal(map[string]any{
		"query":         leetCodeGraphQLQuery,
		"variables":     map[string]any{},
		"operationName": "contestUpcomingContests",
	})
	if err != nil {
		return nil, err
	}
	request, err := newRequest(ctx, http.MethodPost,
		endpoint(f.baseURL, leetCodeGraphQLPath), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Referer", "https://leetcode.cn/")
	body, err := fetchBody(f.client, request)
	if err != nil {
		return nil, err
	}
	return ParseLeetCodeContests(body)
}

// leetCodeUpcomingContest mirrors one contestUpcomingContests element.
type leetCodeUpcomingContest struct {
	Title     string `json:"title"`
	TitleCn   string `json:"titleCn"`
	StartTime int64  `json:"startTime"`
	Duration  int    `json:"duration"`
}

type leetCodeGraphQLResponse struct {
	Data *struct {
		Contests []leetCodeUpcomingContest `json:"contestUpcomingContests"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// ParseLeetCodeContests parses a contestUpcomingContests response. GraphQL errors
// and a missing data field are errors; an empty contest list is valid.
func ParseLeetCodeContests(body []byte) ([]Contest, error) {
	var response leetCodeGraphQLResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("leetcode calendar: decode GraphQL response: %w", err)
	}
	if len(response.Errors) > 0 {
		return nil, fmt.Errorf("leetcode calendar: GraphQL error: %s",
			strings.TrimSpace(response.Errors[0].Message))
	}
	if response.Data == nil {
		return nil, fmt.Errorf("leetcode calendar: GraphQL response has no data")
	}
	contests := make([]Contest, 0, len(response.Data.Contests))
	seen := make(map[string]struct{}, len(response.Data.Contests))
	for _, row := range response.Data.Contests {
		contest, ok := leetCodeContestOf(row)
		if !ok {
			continue
		}
		if _, duplicate := seen[contest.PlatformContestID]; duplicate {
			continue
		}
		seen[contest.PlatformContestID] = struct{}{}
		contests = append(contests, contest)
	}
	return contests, nil
}

// leetCodeContestOf maps one GraphQL row; rows without a title or start are dropped.
func leetCodeContestOf(row leetCodeUpcomingContest) (Contest, bool) {
	titleCn := strings.TrimSpace(row.TitleCn)
	title := titleCn
	if title == "" {
		title = strings.TrimSpace(row.Title)
	}
	if title == "" || row.StartTime <= 0 {
		return Contest{}, false
	}
	duration := time.Duration(row.Duration) * time.Second
	if duration < 0 {
		duration = 0
	}
	startAt := time.Unix(row.StartTime, 0).UTC()
	return Contest{
		PlatformContestID: leetCodeContestID(titleCn, row.StartTime),
		Title:             title,
		URL:               leetCodeContestURL(titleCn),
		StartAt:           startAt,
		EndAt:             startAt.Add(duration),
		RuleType:          leetCodeRuleType(titleCn),
		Source:            "graphql",
	}, true
}

// leetCodeContestID is the stable key: lc- + hex(sha256(titleCn|startTime))[:16].
func leetCodeContestID(titleCn string, startTime int64) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(titleCn) + "|" + strconv.FormatInt(startTime, 10)))
	return "lc-" + hex.EncodeToString(sum[:])[:16]
}

// leetCodeContestURL derives the official contest page from the Chinese title and
// falls back to the contest home page when the title has no contest number.
func leetCodeContestURL(titleCn string) string {
	if match := leetCodeBiweeklyPattern.FindStringSubmatch(titleCn); len(match) == 2 {
		return leetCodeBiweeklyURLPrefix + match[1] + "/"
	}
	if match := leetCodeWeeklyPattern.FindStringSubmatch(titleCn); len(match) == 2 {
		return leetCodeWeeklyURLPrefix + match[1] + "/"
	}
	return leetCodeContestPageURL
}

// leetCodeRuleType labels weekly/biweekly contests; others keep the platform name.
func leetCodeRuleType(titleCn string) string {
	if strings.Contains(titleCn, "双周赛") {
		return "Biweekly"
	}
	if strings.Contains(titleCn, "周赛") {
		return "Weekly"
	}
	return "LeetCode"
}
