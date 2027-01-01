// Package domain holds OJI's pure rules: platform capability and input validation.
package domain

import (
	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/platform/problem"
)

// ValidatePlatform rejects unknown platform codes before the DB CHECK.
func ValidatePlatform(platform string) error {
	if _, ok := ojcatalog.ByCode(platform); !ok {
		return problem.ErrInvalid("平台必须是 CODEFORCES/ATCODER/NOWCODER/LUOGU/QOJ/LEETCODE 之一。")
	}
	return nil
}

// ValidateUsername enforces the canonical stored handle of one platform.
//
// NOWCODER must be the numeric user id (1..20 ASCII digits) because the fetcher builds
// its profile URL from it; every other known platform must also pass
// ojcatalog.PublicHandle so what can be stored is exactly what the public projections
// can return (Codeforces handles stay case-sensitive).
func ValidateUsername(platform, username string) error {
	_, issue := ojcatalog.NormalizeUsername(platform, username)
	return usernameIssueError(issue)
}

// NormalizeUsername returns the canonical handle to store for one platform.
//
// Surrounding whitespace is always removed. For NOWCODER a pasted profile link is
// reduced to its numeric user id, because that is what the fetcher can use
// (《数据从哪里来》); other known platforms keep the trimmed handle verbatim once it
// passes the shared public handle rule.
func NormalizeUsername(platform, username string) (string, error) {
	trimmed, issue := ojcatalog.NormalizeUsername(platform, username)
	if err := usernameIssueError(issue); err != nil {
		return "", err
	}
	return trimmed, nil
}

// nowCoderUsernameMessage is the 400 detail for a handle that is neither the
// numeric user id nor a profile link containing it.
const nowCoderUsernameMessage = "牛客需要填数字 ID（个人主页链接里的那串数字），不是昵称。"

func usernameIssueError(issue ojcatalog.UsernameIssue) error {
	switch issue {
	case ojcatalog.UsernameOK:
		return nil
	case ojcatalog.UsernameInvalidDigits:
		return problem.ErrInvalid(nowCoderUsernameMessage)
	case ojcatalog.UsernameInvalidFormat:
		return problem.ErrInvalid("平台用户名包含不允许的字符。")
	default: // UsernameInvalidLength and any unknown issue keep the length bound message.
		return problem.ErrInvalid("平台用户名长度必须在 1..64 之间。")
	}
}

// ServerSyncEnabled reports whether the server scrapes this platform (《用户与登录》).
func ServerSyncEnabled(platform string) bool {
	spec, ok := ojcatalog.ByCode(platform)
	return ok && spec.Channel == ojcatalog.ChannelServer
}

// SyncModeFor maps a platform to oj.sync_states.mode.
func SyncModeFor(platform string) string {
	if spec, ok := ojcatalog.ByCode(platform); ok {
		return string(spec.Channel)
	}
	return "PLUGIN"
}
