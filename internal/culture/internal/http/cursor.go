package http

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// Cursor payloads are opaque base64url(JSON). Clients must echo them verbatim.

type articleCursor struct {
	Pinned    *bool      `json:"p,omitempty"`
	SortAt    *time.Time `json:"s,omitempty"`
	CreatedAt *time.Time `json:"c,omitempty"`
	ID        string     `json:"id"`
}

type createdCursor struct {
	CreatedAt *time.Time `json:"c,omitempty"`
	ID        string     `json:"id"`
}

type honorCursor struct {
	AwardedOn *time.Time `json:"d,omitempty"`
	ID        string     `json:"id"`
}

// encodeCursor renders one payload as an opaque cursor ("" on marshal failure).
func encodeCursor(payload any) string {
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor parses an opaque cursor into target.
func decodeCursor(raw string, target any) error {
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, target) != nil {
		return problem.ErrInvalid("cursor 非法。")
	}
	return nil
}

// decodeArticleCursor validates the cursor shape for the active list mode.
func decodeArticleCursor(raw string, published bool) (articleCursor, error) {
	var cursor articleCursor
	if err := decodeCursor(raw, &cursor); err != nil {
		return articleCursor{}, err
	}
	if !validCursorID(cursor.ID) {
		return articleCursor{}, problem.ErrInvalid("cursor 非法。")
	}
	if published && (cursor.Pinned == nil || cursor.SortAt == nil) {
		return articleCursor{}, problem.ErrInvalid("cursor 非法。")
	}
	if !published && cursor.CreatedAt == nil {
		return articleCursor{}, problem.ErrInvalid("cursor 非法。")
	}
	return cursor, nil
}

// decodeCreatedCursor validates the (created_at, id) cursor shape.
func decodeCreatedCursor(raw string) (createdCursor, error) {
	var cursor createdCursor
	if err := decodeCursor(raw, &cursor); err != nil {
		return createdCursor{}, err
	}
	if !validCursorID(cursor.ID) || cursor.CreatedAt == nil {
		return createdCursor{}, problem.ErrInvalid("cursor 非法。")
	}
	return cursor, nil
}

// decodeHonorCursor validates the (awarded_on|null, id) cursor shape. A nil date
// means the cursor has entered the NULL-date region (only id keeps narrowing).
func decodeHonorCursor(raw string) (honorCursor, error) {
	var cursor honorCursor
	if err := decodeCursor(raw, &cursor); err != nil {
		return honorCursor{}, err
	}
	if !validCursorID(cursor.ID) {
		return honorCursor{}, problem.ErrInvalid("cursor 非法。")
	}
	if cursor.AwardedOn != nil {
		normalized := dateOnly(*cursor.AwardedOn)
		cursor.AwardedOn = &normalized
	}
	return cursor, nil
}

// validCursorID rejects tampered cursors before they reach a uuid column.
func validCursorID(value string) bool {
	_, err := uuid.Parse(value)
	return err == nil
}

// dateOnly normalizes a timestamp to UTC midnight (awarded_on is a SQL date).
func dateOnly(value time.Time) time.Time {
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// articleListURL rebuilds the current filter query for page links.
//
// Every filter that changes the result set must be echoed back (self/first/next),
// including favorited=me: dropping it on the next link would silently turn page 2
// into the unfiltered list.
func articleListURL(limit int, status, category, favorited string, pinned *bool, cursor string) string {
	query := url.Values{}
	if status != "" {
		query.Set("status", status)
	}
	if category != "" {
		query.Set("category", category)
	}
	if favorited != "" {
		query.Set("favorited", favorited)
	}
	if pinned != nil {
		query.Set("pinned", strconv.FormatBool(*pinned))
	}
	base := &url.URL{Path: "/api/culture/articles", RawQuery: query.Encode()}
	return httpkit.LinkFor(base, limit, cursor)
}

// assetListURL rebuilds the page links for the caller's asset list.
func assetListURL(limit int, cursor string) string {
	return httpkit.LinkFor(&url.URL{Path: "/api/culture/assets"}, limit, cursor)
}

// honorListURL rebuilds the page links for the honor wall.
func honorListURL(limit int, cursor string) string {
	return httpkit.LinkFor(&url.URL{Path: "/api/culture/honors"}, limit, cursor)
}
