// Package ojcatalog is the single backend catalogue of OJ platform capabilities.
//
// It is a shared pure package: no IO, no platform kernel imports, no domain imports.
// Channel decides who synchronises a platform, Username decides the stored handle
// shape, and Limits are the browser-plugin hard caps. Labels/colours are rendering
// concerns and deliberately live only in the frontend.
package ojcatalog

import (
	"regexp"
	"strings"

	"jufe-algo/internal/ojkit"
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
	Code     string
	Legacy   ojkit.Platform
	Channel  Channel
	Username UsernameRule
	Limits   PluginLimits
}

// catalog is in canonical display/contract order.
var catalog = [...]Platform{
	{
		Code: "CODEFORCES", Legacy: ojkit.CodeForces, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 64},
	},
	{
		Code: "ATCODER", Legacy: ojkit.AtCoder, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 100, MaxPages: 2000, MaxRecords: 200000},
	},
	{
		Code: "NOWCODER", Legacy: ojkit.NowCoder, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 20, DigitsOnly: true, ExtractProfileID: true},
	},
	{
		Code: "LUOGU", Legacy: ojkit.LuoGu, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 20, MaxPages: 500, MaxRecords: 10000},
	},
	{
		Code: "QOJ", Legacy: ojkit.QOJ, Channel: ChannelPlugin,
		Username: UsernameRule{MaxLength: 64},
		Limits:   PluginLimits{PerPage: 100, MaxPages: 200, MaxRecords: 20000},
	},
	{
		Code: "LEETCODE", Legacy: ojkit.LeetCode, Channel: ChannelServer,
		Username: UsernameRule{MaxLength: 64},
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
	out := make([]string, 0, 3)
	for _, platform := range catalog {
		if platform.Channel == ChannelPlugin {
			out = append(out, platform.Code)
		}
	}
	return out
}

// UsernameIssue classifies the result of NormalizeUsername.
type UsernameIssue int

// NormalizeUsername outcomes.
const (
	UsernameOK UsernameIssue = iota
	UsernameInvalidDigits
	UsernameInvalidLength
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
// to its numeric id. Other platforms keep the trimmed handle verbatim (Codeforces
// handles are case-sensitive). Unknown codes fall back to the 1..64 trim rule.
func NormalizeUsername(platform, raw string) (string, UsernameIssue) {
	rule := UsernameRule{MaxLength: defaultMaxLength}
	if spec, ok := ByCode(platform); ok {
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
	if len(trimmed) < 1 || len(trimmed) > rule.MaxLength {
		return "", UsernameInvalidLength
	}
	return trimmed, UsernameOK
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
