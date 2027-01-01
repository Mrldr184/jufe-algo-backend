package http

// Rankings cursors and page links (ADR-012).
//
// 游标 = snapshot_id + 已返回的最后一个 rank。带上 snapshot_id 是重点：没有它，
// 每次翻页都重新读「最新快照」，60s 刷新正好落在页边界上时就会跳项/重复；
// 带上之后窗口固定在同一个快照里，直到该快照被清理。

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

const rankCursorSeparator = "|"

// decodeRankCursor parses snapshot_id|after_rank. Malformed input is 400
// INVALID_ARGUMENT (client input), never 500.
func decodeRankCursor(raw string, now time.Time) (*app.RankingCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, rankCursorSeparator, 2)
	if len(parts) != 2 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	afterRank, err := strconv.Atoi(parts[1])
	if err != nil || afterRank < 0 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &app.RankingCursor{SnapshotID: parts[0], AfterRank: afterRank}, nil
}

// encodeRankCursor mints a cursor pinned to one snapshot.
func encodeRankCursor(snapshotID string, afterRank int, now time.Time) *string {
	return encodeCursorKey(snapshotID+rankCursorSeparator+strconv.Itoa(afterRank), now)
}

// rankingValues renders the non-cursor query parameters of a ranking request.
func rankingValues(query app.RankingQuery) url.Values {
	values := url.Values{}
	values.Set("scope", scopeOf(query))
	values.Set("period", periodOf(query))
	if query.ScopeID != "" {
		values.Set("scope_id", query.ScopeID)
	}
	return values
}

// rankingPath is the first page of the same filters.
func rankingPath(query app.RankingQuery) string {
	base := &url.URL{Path: "/api/rankings", RawQuery: rankingValues(query).Encode()}
	return httpkit.LinkFor(base, query.Limit, "")
}

// rankingFirstPath mirrors rankingPath: both are the unpaginated entry point.
func rankingFirstPath(query app.RankingQuery) string { return rankingPath(query) }

// rankingPageUrl renders one cursor as a page link.
func rankingPageUrl(query app.RankingQuery, cursor string) string {
	base := &url.URL{Path: "/api/rankings", RawQuery: rankingValues(query).Encode()}
	return httpkit.LinkFor(base, query.Limit, cursor)
}

// rankingSelfPath echoes the request as sent, cursor included.
func rankingSelfPath(query app.RankingQuery, rawCursor string) string {
	if rawCursor == "" {
		return rankingPath(query)
	}
	return rankingPageUrl(query, rawCursor)
}

// rankNextLink points after the last row of this page; nil at the end.
func rankNextLink(query app.RankingQuery, page app.RankingPage, now time.Time) *string {
	if len(page.Items) == 0 {
		return nil
	}
	lastRank := page.Items[len(page.Items)-1].Rank
	if lastRank >= page.Total {
		return nil
	}
	cursor := encodeRankCursor(page.SnapshotID, lastRank, now)
	if cursor == nil {
		return nil
	}
	link := rankingPageUrl(query, *cursor)
	return &link
}

// rankPrevLink points before the first row of this page; nil on the first page.
func rankPrevLink(query app.RankingQuery, page app.RankingPage, now time.Time) *string {
	if len(page.Items) == 0 {
		return nil
	}
	firstRank := page.Items[0].Rank
	if firstRank <= 1 {
		return nil
	}
	afterRank := firstRank - 1 - query.Limit
	if afterRank < 0 {
		afterRank = 0
	}
	cursor := encodeRankCursor(page.SnapshotID, afterRank, now)
	if cursor == nil {
		return nil
	}
	link := rankingPageUrl(query, *cursor)
	return &link
}

// rankingLastPath points at the last page of the pinned snapshot. Rankings know
// the snapshot total, so last is real: a snapshot that fits in one page has
// the first page as its last page; a cursor encoding failure yields the empty
// string (never a fake first/self URL).
func rankingLastPath(query app.RankingQuery, page app.RankingPage, now time.Time) string {
	if page.Total <= query.Limit {
		return rankingPath(query)
	}
	cursor := encodeRankCursor(page.SnapshotID, page.Total-query.Limit, now)
	if cursor == nil {
		return ""
	}
	return rankingPageUrl(query, *cursor)
}
