package httpkit

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"jufe-algo/internal/platform/problem"
)

// Pagination defaults come from 《接口怎么走》 #5 (limit+cursor, no offset, no total).
const (
	DefaultLimit  = 20
	MaxLimit      = 100
	cursorVersion = 1
)

// Limits are the bounds a list endpoint advertises in its OpenAPI parameters.
type Limits struct {
	Default int
	Max     int
}

// DefaultLimits returns the contract-wide limits (20 / 100).
func DefaultLimits() Limits { return Limits{Default: DefaultLimit, Max: MaxLimit} }

// Resolve validates a requested limit against the bounds.
//   - 0 (absent) -> default
//   - <1 or >max -> 400 INVALID_ARGUMENT (Zalando 160: no silent clamping)
func (l Limits) Resolve(requested int) (int, error) {
	if requested == 0 {
		return l.Default, nil
	}
	if requested < 1 || requested > l.Max {
		return 0, problem.ErrInvalid(fmt.Sprintf("每页数量需在 1 到 %d 之间。", l.Max))
	}
	return requested, nil
}

// ResolveOptional validates an optional query parameter without conflating an
// explicit 0 with an absent value: nil -> default; a provided value must be in
// 1..Max, otherwise 400 INVALID_ARGUMENT (no silent fallback/clamping).
func (l Limits) ResolveOptional[T ~int](raw *T) (int, error) {
	return l.ResolveOptionalDetail(raw, fmt.Sprintf("每页数量需在 1 到 %d 之间。", l.Max))
}

// ResolveOptionalDetail is ResolveOptional with an explicit detail, for legacy
// endpoints whose contract pins a different 400 message.
func (l Limits) ResolveOptionalDetail[T ~int](raw *T, detail string) (int, error) {
	if raw == nil {
		return l.Default, nil
	}
	requested := int(*raw)
	if requested < 1 || requested > l.Max {
		return 0, problem.ErrInvalid(detail)
	}
	return requested, nil
}

// Cursor is the opaque keyset cursor payload.
//
// It is base64url(JSON) and NOT signed: the cursor only carries a continuation
// key for a query whose scope is already authorized server-side, so tampering
// can at most move the caller within its own result set.
type Cursor struct {
	Version int    `json:"v"`
	Expiry  int64  `json:"e"` // unix seconds
	Key     string `json:"k"`
}

// DefaultCursorTTL bounds how long a cursor stays usable (links are ephemeral).
const DefaultCursorTTL = 24 * time.Hour

// EncodeCursor serializes a continuation key with an expiry stamp.
func EncodeCursor(key string, expiry time.Time) (string, error) {
	if key == "" {
		return "", problem.ErrInternal("分页参数无效，请刷新页面重试。")
	}
	payload, err := json.Marshal(Cursor{Version: cursorVersion, Expiry: expiry.Unix(), Key: key})
	if err != nil {
		return "", problem.ErrInternal("分页参数无效，请刷新页面重试。")
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

// DecodeCursor validates encoding, version and expiry.
// Expired or malformed cursors are 400 INVALID_ARGUMENT (never 500: client input).
func DecodeCursor(raw string, now time.Time) (Cursor, error) {
	if raw == "" {
		return Cursor{}, nil
	}
	if len(raw) > 512 {
		return Cursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return Cursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	var cursor Cursor
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		return Cursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	if cursor.Version != cursorVersion {
		return Cursor{}, problem.ErrInvalid("参数 cursor 版本不受支持。")
	}
	if cursor.Key == "" {
		return Cursor{}, problem.ErrInvalid("参数 cursor 不合法。")
	}
	if cursor.Expiry <= now.Unix() {
		return Cursor{}, problem.ErrInvalid("列表已过期，请刷新页面重新加载。")
	}
	return cursor, nil
}

// Links are the six page members fixed by 《接口怎么走》 #5.
type Links struct {
	Self  string  `json:"self"`
	First string  `json:"first"`
	Prev  *string `json:"prev"`
	Next  *string `json:"next"`
	Last  string  `json:"last"`
}

// Page is the cursor page envelope; items are supplied by the resource.
type Page[T any] struct {
	Items []T `json:"items"`
	Links
}

// NewPage builds a page and its links from the current request plus cursors.
//
// next/prev are raw cursor values; empty means "no such page" (null link).
// last is always a string: a real last-page URL when the caller can name it,
// otherwise the empty string (forward-only keysets cannot locate the last page;
// never alias first/self/current).
func NewPage[T any](base *url.URL, limit int, items []T, cursors PageCursors) Page[T] {
	if items == nil {
		items = []T{}
	}
	return Page[T]{Items: items, Links: BuildLinks(base, limit, cursors)}
}

// PageCursors holds the continuation values for the neighbour pages.
type PageCursors struct {
	Current string
	Next    string
	Prev    string
	Last    string
}

// BuildLinks renders the six members, preserving all non-cursor query params.
func BuildLinks(base *url.URL, limit int, cursors PageCursors) Links {
	first := LinkFor(base, limit, "")
	self := LinkFor(base, limit, cursors.Current)
	last := ""
	if cursors.Last != "" {
		last = LinkFor(base, limit, cursors.Last)
	}
	links := Links{Self: self, First: first, Last: last}
	if cursors.Prev != "" {
		prev := LinkFor(base, limit, cursors.Prev)
		links.Prev = &prev
	}
	if cursors.Next != "" {
		next := LinkFor(base, limit, cursors.Next)
		links.Next = &next
	}
	return links
}

// LinkFor builds one page URL: same path/params, limit set, cursor replaced.
func LinkFor(base *url.URL, limit int, cursor string) string {
	if base == nil {
		return ""
	}
	clone := *base
	query := clone.Query()
	query.Set("limit", strconv.Itoa(limit))
	if cursor == "" {
		query.Del("cursor")
	} else {
		query.Set("cursor", cursor)
	}
	clone.RawQuery = query.Encode()
	return clone.String()
}
