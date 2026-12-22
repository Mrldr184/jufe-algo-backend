package domain

// Contests-list filter rules: scope whitelist, name search escaping and time range.

import (
	"strings"
	"time"
	"unicode/utf8"

	"jufe-algo/internal/platform/problem"
)

// Contest list scopes. MINE is the legacy default (self or staff-chosen user_id);
// ALL lists every contest and only fills the caller's own participation.
const (
	ContestScopeMine = "MINE"
	ContestScopeAll  = "ALL"
)

// MaxContestSearchLen is the longest accepted q in characters (runes).
const MaxContestSearchLen = 100

// NormalizeContestScope maps an empty value to MINE and validates MINE/ALL.
func NormalizeContestScope(raw string) (string, error) {
	switch scope := strings.ToUpper(strings.TrimSpace(raw)); scope {
	case "":
		return ContestScopeMine, nil
	case ContestScopeMine, ContestScopeAll:
		return scope, nil
	default:
		return "", problem.ErrInvalid("scope 必须是 MINE 或 ALL。")
	}
}

// ValidateContestSearch rejects q longer than MaxContestSearchLen runes.
func ValidateContestSearch(raw string) error {
	if utf8.RuneCountInString(raw) > MaxContestSearchLen {
		return problem.ErrInvalid("q 最长 100 个字符。")
	}
	return nil
}

// ContestNamePattern turns a trimmed search term into a case-insensitive
// substring LIKE pattern; backslash, % and _ are matched literally (ESCAPE '\').
func ContestNamePattern(term string) string {
	trimmed := strings.TrimSpace(term)
	if trimmed == "" {
		return ""
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(trimmed)
	return "%" + escaped + "%"
}

// ValidateContestRange rejects a window whose inclusive end precedes its start.
func ValidateContestRange(from, to *time.Time) error {
	if from != nil && to != nil && to.Before(*from) {
		return problem.ErrInvalid("区间非法：to 必须不早于 from。")
	}
	return nil
}
