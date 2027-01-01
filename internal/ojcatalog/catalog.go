// Package ojcatalog is the single backend catalogue of OJ platform capabilities.
//
// It is a shared pure package: no IO, no platform kernel imports, no domain imports.
// Channel decides who synchronises a platform, Username decides the stored handle
// shape, Limits are the browser-plugin hard caps, AggregateOnly marks platforms
// without a submission stream, and Label/ContestLabel are the only server-side
// display spellings (reports and synthesized contest names). Colours and UI copy
// remain frontend concerns.
package ojcatalog

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"jufe-algo/internal/ojkit"
)

// Canonical stored/contract platform codes (UPPER_SNAKE).
const (
	CodeForces = "CODEFORCES"
	AtCoder    = "ATCODER"
	NowCoder   = "NOWCODER"
	LuoGu      = "LUOGU"
	QOJ        = "QOJ"
	LeetCode   = "LEETCODE"
)

// Channel says who can synchronise a platform.
type Channel string

// The two sync channels (oj.sync_states.mode values).
const (
	ChannelServer Channel = "SERVER"
	ChannelPlugin Channel = "PLUGIN"
)

// PluginLimits are the per-platform browser-plugin hard caps.
type PluginLimits struct {
	PerPage    int
	MaxPages   int
	MaxRecords int
}

// UsernameRule describes the canonical stored handle of one platform.
type UsernameRule struct {
	MaxLength        int
	DigitsOnly       bool
	ExtractProfileID bool
}

// Platform is one catalogue entry.
type Platform struct {
	Code          string
	Label         string // server-rendered display label (report tables/comments)
	ContestLabel  string // stable prefix for synthesized contest names (replays must not rename)
	Legacy        ojkit.Platform
	Channel       Channel
	Username      UsernameRule
	Limits        PluginLimits
	AggregateOnly bool // no submission stream: only lifetime snapshots (LeetCode)
}

// catalog is in canonical display/contract order.
var catalog = [...]Platform{
	{
		Code: CodeForces, Label: "Codeforces", ContestLabel: "Codeforces",
		Legacy: ojkit.CodeForces, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 64},
	},
	{
		Code: AtCoder, Label: "AtCoder", ContestLabel: "AtCoder",
		Legacy: ojkit.AtCoder, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 100, MaxPages: 2000, MaxRecords: 200000},
	},
	{
		Code: NowCoder, Label: "牛客", ContestLabel: "NowCoder",
		Legacy: ojkit.NowCoder, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 20, DigitsOnly: true, ExtractProfileID: true},
	},
	{
		Code: LuoGu, Label: "洛谷", ContestLabel: "洛谷",
		Legacy: ojkit.LuoGu, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 20, MaxPages: 500, MaxRecords: 10000},
	},
	{
		Code: QOJ, Label: "QOJ", ContestLabel: "QOJ",
		Legacy: ojkit.QOJ, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 100, MaxPages: 200, MaxRecords: 20000},
	},
	{
		Code: LeetCode, Label: "力扣", ContestLabel: "力扣",
		Legacy: ojkit.LeetCode, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 64}, AggregateOnly: true,
	},
}

// All returns every platform in canonical order (a copy: callers cannot mutate the catalogue).
func All() []Platform {
	out := make([]Platform, len(catalog))
	copy(out, catalog[:])
	return out
}

// ByCode looks up one canonical platform code.
func ByCode(code string) (Platform, bool) {
	for _, platform := range catalog {
		if platform.Code == code {
			return platform, true
		}
	}
	return Platform{}, false
}

// ByLegacy looks up the catalogue entry of one ojkit internal platform value.
func ByLegacy(legacy ojkit.Platform) (Platform, bool) {
	for _, platform := range catalog {
		if platform.Legacy == legacy {
			return platform, true
		}
	}
	return Platform{}, false
}

// ValidCode reports whether code is one of the canonical platform codes.
func ValidCode(code string) bool {
	_, ok := ByCode(code)
	return ok
}

// Codes returns every canonical platform code in catalogue order.
func Codes() []string {
	out := make([]string, 0, len(catalog))
	for _, platform := range catalog {
		out = append(out, platform.Code)
	}
	return out
}

// PluginCodes returns the browser-plugin subset in canonical order.
func PluginCodes() []string {
	return codesWhere(func(p Platform) bool { return p.Channel == ChannelPlugin })
}

// HistoryCodes returns the platforms with a complete submission stream in canonical
// order (aggregate-only platforms are excluded).
func HistoryCodes() []string {
	return codesWhere(func(p Platform) bool { return !p.AggregateOnly })
}

// AggregateOnlyCodes returns the snapshot-only platforms in canonical order.
func AggregateOnlyCodes() []string {
	return codesWhere(func(p Platform) bool { return p.AggregateOnly })
}

func codesWhere(keep func(Platform) bool) []string {
	out := make([]string, 0, len(catalog))
	for _, platform := range catalog {
		if keep(platform) {
			out = append(out, platform.Code)
		}
	}
	return out
}

// IsAggregateOnly reports whether the canonical code has no submission stream.
// Unknown codes are false.
func IsAggregateOnly(code string) bool {
	spec, ok := ByCode(code)
	return ok && spec.AggregateOnly
}

// SupportsTaskProblem reports whether a platform may back a problem-type task item.
// Such an item requires per-problem submission history, not a particular channel:
// plugin platforms with full history qualify, while aggregate-only platforms
// (lifetime snapshots only) do not.
func SupportsTaskProblem(legacy ojkit.Platform) bool {
	spec, ok := ByLegacy(legacy)
	return ok && !spec.AggregateOnly
}

// LabelFor returns the server-rendered display label of a platform, falling back to
// the raw code for unknown values (API/legacy compatibility).
func LabelFor(code string) string {
	if spec, ok := ByCode(code); ok {
		return spec.Label
	}
	return code
}

// ContestLabelFor returns the stable prefix of a synthesized contest name.
func ContestLabelFor(code string) string {
	if spec, ok := ByCode(code); ok {
		return spec.ContestLabel
	}
	return code
}

// UsernameIssue classifies the result of NormalizeUsername.
type UsernameIssue int

// NormalizeUsername outcomes.
const (
	UsernameOK UsernameIssue = iota
	UsernameInvalidDigits
	UsernameInvalidLength
	UsernameInvalidFormat
)

const (
	nowCoderIDMaxLength = 20
	defaultMaxLength    = 64
)

// NowCoderProfileIDPattern extracts the uid from the documented profile URL shapes:
// /acm/contest/profile/{uid}, /users/{uid} and their sub-paths.
var nowCoderProfileIDPattern = regexp.MustCompile(`(?i)/(?:profile|users)/([0-9]+)`)

// NormalizeUsername trims the handle and applies the platform's username rule.
//
// NOWCODER must be the numeric user id (1..20 ASCII digits): the fetcher builds
// /acm/contest/profile/{uid}/practice-coding from it. A pasted profile link is reduced
// to its numeric id. Known platforms then pass PublicHandle too, so a stored handle is
// always visible to the public projections (LEETCODE charset, no whitespace/control
// characters or BOM; Codeforces handles stay case-sensitive). Unknown codes keep the
// 1..64 trim fallback.
func NormalizeUsername(platform, raw string) (string, UsernameIssue) {
	spec, known := ByCode(platform)
	rule := UsernameRule{MaxLength: defaultMaxLength}
	if known {
		rule = spec.Username
	}
	trimmed := strings.TrimSpace(raw)
	if rule.ExtractProfileID {
		trimmed = nowCoderUserID(trimmed)
	}
	if rule.DigitsOnly {
		if len(trimmed) < 1 || len(trimmed) > rule.MaxLength || !isASCIIDigits(trimmed) {
			return "", UsernameInvalidDigits
		}
		return trimmed, UsernameOK
	}
	if trimmed == "" || utf16Length(trimmed) > rule.MaxLength {
		return "", UsernameInvalidLength
	}
	if !known {
		return trimmed, UsernameOK
	}
	if normalized, ok := PublicHandle(spec.Code, trimmed); ok {
		return normalized, UsernameOK
	}
	return "", UsernameInvalidFormat
}

// PublicHandle trims raw and reports whether it is a valid publicly linkable OJ
// handle for platform, returning the normalized handle. The rule is shared by the
// profile links, the plugin account writer, the server binding writer and both read
// projections so a handle rejected on write or on the page can never be returned by
// the API:
//   - unknown platform: rejected
//   - empty, invalid UTF-8, longer than 64 UTF-16 code units (matching the frontend
//     String.length), or containing Unicode whitespace, control characters or the BOM
//     U+FEFF: rejected
//   - NOWCODER / LUOGU: 1..20 ASCII digits
//   - LEETCODE: 1..64 ASCII letters, digits, '_' or '-'
//   - CODEFORCES / ATCODER / QOJ: 1..64 code units passing the common checks
func PublicHandle(platform, raw string) (string, bool) {
	spec, ok := ByCode(strings.ToUpper(strings.TrimSpace(platform)))
	if !ok {
		return "", false
	}
	handle := strings.TrimSpace(raw)
	if handle == "" || !utf8.ValidString(handle) || utf16Length(handle) > defaultMaxLength {
		return "", false
	}
	for _, r := range handle {
		if r == '\uFEFF' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", false
		}
	}
	switch spec.Code {
	case NowCoder, LuoGu:
		if len(handle) < 1 || len(handle) > nowCoderIDMaxLength || !isASCIIDigits(handle) {
			return "", false
		}
	case LeetCode:
		for index := 0; index < len(handle); index++ {
			c := handle[index]
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
				return "", false
			}
		}
	}
	return handle, true
}

// utf16Length counts UTF-16 code units so the 64 limit matches JavaScript String.length
// and the frontend early validation (astral runes count as two).
func utf16Length(value string) int {
	return len(utf16.Encode([]rune(value)))
}

// nowCoderUserID reduces a pasted NowCoder profile link to its numeric user id.
//
// A bare id is returned unchanged; input that is neither a bare id nor a
// recognisable link is also returned unchanged, so the digits rule rejects it.
// Only a nowcoder.com URL or a path-only paste (leading "/") is mined for digits:
// silently binding another site's numeric id here would sync the wrong account.
func nowCoderUserID(raw string) string {
	if isASCIIDigits(raw) {
		return raw
	}
	if !strings.Contains(strings.ToLower(raw), "nowcoder.com") && !strings.HasPrefix(raw, "/") {
		return ""
	}
	if match := nowCoderProfileIDPattern.FindStringSubmatch(raw); match != nil {
		return match[1]
	}
	return ""
}

// isASCIIDigits reports whether value is non-empty and every byte is a decimal
// ASCII digit (full-width or other Unicode digits are rejected).
func isASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}
