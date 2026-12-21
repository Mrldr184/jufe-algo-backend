// Package domain holds OJI's pure rules: platform capability and input validation.
package domain

import (
	"regexp"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// Platforms accepted by oj.platform_accounts (《数据长什么样》 CHECK list).
var platforms = map[string]struct{}{
	"CODEFORCES": {}, "ATCODER": {}, "NOWCODER": {},
	"LUOGU": {}, "QOJ": {}, "LEETCODE": {},
}

// serverSync lists platforms the server can scrape; the rest (LUOGU/QOJ/ATCODER)
// are plugin-only.
var serverSync = map[string]struct{}{
	"CODEFORCES": {}, "NOWCODER": {}, "LEETCODE": {},
}

// ValidatePlatform rejects unknown platform codes before the DB CHECK.
func ValidatePlatform(platform string) error {
	if _, ok := platforms[platform]; !ok {
		return problem.ErrInvalid("平台必须是 CODEFORCES/ATCODER/NOWCODER/LUOGU/QOJ/LEETCODE 之一。")
	}
	return nil
}

// ValidateUsername enforces the canonical stored handle of one platform.
//
// NOWCODER must be the numeric user id (1..20 ASCII digits): the fetcher builds
// /acm/contest/profile/{uid}/practice-coding from it, so a nickname binds fine but
// every sync fails afterwards. Every other platform keeps the 1..64 length bound —
// handles are opaque to the server and Codeforces handles are case-sensitive.
func ValidateUsername(platform, username string) error {
	trimmed := strings.TrimSpace(username)
	if platform == "NOWCODER" {
		if len(trimmed) < 1 || len(trimmed) > nowCoderIDMaxLength || !isASCIIDigits(trimmed) {
			return errNowCoderUsername
		}
		return nil
	}
	if len(trimmed) < 1 || len(trimmed) > 64 {
		return problem.ErrInvalid("平台用户名长度必须在 1..64 之间。")
	}
	return nil
}

// NormalizeUsername returns the canonical handle to store for one platform.
//
// Surrounding whitespace is always removed. For NOWCODER a pasted profile link is
// reduced to its numeric user id, because that is what the fetcher can use
// (《数据从哪里来》); other platforms keep the trimmed handle verbatim.
func NormalizeUsername(platform, username string) (string, error) {
	trimmed := strings.TrimSpace(username)
	if platform == "NOWCODER" {
		trimmed = nowCoderUserID(trimmed)
	}
	if err := ValidateUsername(platform, trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

const (
	// nowCoderIDMaxLength matches the fetcher's uid bound (nowcoder.validateUsername).
	nowCoderIDMaxLength = 20
	// nowCoderUsernameMessage is the 400 detail for a handle that is neither the
	// numeric user id nor a profile link containing it.
	nowCoderUsernameMessage = "牛客需要填数字 ID（个人主页链接里的那串数字），不是昵称。"
)

// errNowCoderUsername is the boundary error for an unusable NOWCODER handle.
var errNowCoderUsername = problem.ErrInvalid(nowCoderUsernameMessage)

// nowCoderProfileIDPattern extracts the uid from the documented profile URL shapes:
// /acm/contest/profile/{uid}, /users/{uid} and their sub-paths (《数据从哪里来》).
var nowCoderProfileIDPattern = regexp.MustCompile(`(?i)/(?:profile|users)/([0-9]+)`)

// nowCoderUserID reduces a pasted NowCoder profile link to its numeric user id.
//
// A bare id is returned unchanged; input that is neither a bare id nor a
// recognisable link is also returned unchanged, so ValidateUsername rejects it
// with the operator-facing message. Only a nowcoder.com URL or a path-only paste
// (leading "/") is mined for digits: silently binding another site's numeric id
// here would sync the wrong account.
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

// ServerSyncEnabled reports whether the server scrapes this platform (《用户与登录》).
func ServerSyncEnabled(platform string) bool {
	_, ok := serverSync[platform]
	return ok
}

// SyncModeFor maps a platform to oj.sync_states.mode.
func SyncModeFor(platform string) string {
	if ServerSyncEnabled(platform) {
		return "SERVER"
	}
	return "PLUGIN"
}
