// Package domain holds OJI's pure rules: platform capability and input validation.
package domain

import (
	"strings"

	"jufe-algo/internal/platform/problem"
)

// Platforms accepted by oj.platform_accounts (07 §3.5 CHECK list).
var platforms = map[string]struct{}{
	"CODEFORCES": {}, "ATCODER": {}, "NOWCODER": {},
	"LUOGU": {}, "QOJ": {}, "LEETCODE": {},
}

// serverSync lists platforms the server can scrape; the rest are plugin-only.
var serverSync = map[string]struct{}{
	"CODEFORCES": {}, "ATCODER": {}, "NOWCODER": {}, "LEETCODE": {},
}

// ValidatePlatform rejects unknown platform codes before the DB CHECK.
func ValidatePlatform(platform string) error {
	if _, ok := platforms[platform]; !ok {
		return problem.ErrInvalid("平台必须是 CODEFORCES/ATCODER/NOWCODER/LUOGU/QOJ/LEETCODE 之一。")
	}
	return nil
}

// ValidateUsername enforces a sane handle length; per-platform syntax is the OJ's.
func ValidateUsername(username string) error {
	trimmed := strings.TrimSpace(username)
	if len(trimmed) < 1 || len(trimmed) > 64 {
		return problem.ErrInvalid("平台用户名长度必须在 1..64 之间。")
	}
	return nil
}

// ServerSyncEnabled reports whether the server scrapes this platform (08 §2.6-4).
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
