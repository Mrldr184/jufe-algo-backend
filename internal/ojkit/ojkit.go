// Package ojkit is the shared, pure OJ-identity module used by OJD/OJI/TASK/EXP.
//
// It is a "shared pure package" like internal/studentid: no IO, no platform
// dependency, no domain import. Rules come from the legacy v1 implementation
// (tag legacy-before-greenfield: app/core_data/internal/problem/{key,link,url}.go
// and spider/canonical.go) and the project owner decisions recorded in ADR-018.
//
// # Uniqueness boundary (the single source of truth for solved-problem dedup)
//
// A problem is identified by the pair (platform, canonical_key). Two records are
// the SAME problem iff both are equal after CanonicalKey; everything else is a
// different problem. Consequences:
//
//   - Spelling variants collapse: "1679B" / "1679-B" / "1679b" / " 1679-B "
//     are one CodeForces problem (key 1679-B). Full-width digits and surrounding
//     whitespace are cleaned first.
//   - Case is platform-defined, not global: AtCoder task ids and LeetCode slugs
//     are lowercase ("abc372_C" -> "abc372_c"), Luogu ids are uppercase
//     ("p1001" -> "P1001"), while the Luogu remote-judge prefix is uppercased but
//     its task suffix stays lowercase ("at_abc372_c" -> "AT_abc372_c").
//   - Different platforms never merge: CodeForces "1679-A" and a Luogu remote
//     "AT_..." row are distinct even if they describe the same statement.
//   - Sub-problems are distinct: CodeForces 1679-A vs 1679-A1 (range/extra test
//     suffix) are different keys because the index includes its digit suffix.
//   - A key is not a link: acmsguru-108 and CodeForces gym ids have no canonical
//     problem URL, but they remain valid keys (URL returns false, never a guess).
//   - LeetCode is lifecycle-only for tasks (no full submission stream): stats may
//     count it, but IsTaskProblemPlatform excludes it from problem-type tasks.
//
// The database enforces nothing about this rule; user_solved_problems uniqueness
// (user_id, platform, problem_key) relies on CanonicalKey being applied at the
// ingest boundary. Do not re-normalize keys in queries or handlers.
package ojkit

import (
	"strings"
)

// Platform is a supported OJ, matching the database platform enum values.
type Platform string

// Supported platforms (PascalCase is the only stored spelling).
const (
	CodeForces Platform = "CodeForces"
	AtCoder    Platform = "AtCoder"
	NowCoder   Platform = "NowCoder"
	LuoGu      Platform = "LuoGu"
	QOJ        Platform = "QOJ"
	LeetCode   Platform = "LeetCode"
)

// platforms is the stable, ordered platform list.
var platforms = []Platform{CodeForces, AtCoder, NowCoder, LuoGu, QOJ, LeetCode}

// platformAliases maps case-insensitive aliases to the canonical platform.
var platformAliases = map[string]Platform{
	"codeforces":  CodeForces,
	"cf":          CodeForces,
	"atcoder":     AtCoder,
	"atc":         AtCoder,
	"nowcoder":    NowCoder,
	"nc":          NowCoder,
	"牛客":          NowCoder,
	"luogu":       LuoGu,
	"洛谷":          LuoGu,
	"qoj":         QOJ,
	"leetcode":    LeetCode,
	"lc":          LeetCode,
	"力扣":          LeetCode,
	"leetcode-cn": LeetCode,
	"leetcode_cn": LeetCode,
}

// taskProblemPlatforms are the platforms allowed for problem-type task items.
// LeetCode only exposes life-time aggregates, so it can only back count/manual.
var taskProblemPlatforms = []Platform{CodeForces, AtCoder, NowCoder, LuoGu, QOJ}

// Platforms returns every supported platform in a stable order.
func Platforms() []Platform {
	out := make([]Platform, len(platforms))
	copy(out, platforms)
	return out
}

// PlatformOf normalizes a platform name (case/space insensitive, aliases allowed).
func PlatformOf(raw string) (Platform, bool) {
	canonical, ok := platformAliases[strings.ToLower(cleanToken(raw))]
	return canonical, ok
}

// IsTaskProblemPlatform reports whether the platform may back a problem-type task.
func IsTaskProblemPlatform(p Platform) bool {
	for _, allowed := range taskProblemPlatforms {
		if p == allowed {
			return true
		}
	}
	return false
}

// CanonicalKey normalizes a raw problem key for storage and dedup.
//
// Returns ok=false for empty input, unknown platforms, or keys that are not
// printable ASCII after cleaning (a key with a NUL/newline or CJK text would
// poison uniqueness, so it is rejected rather than silently stored).
func CanonicalKey(p Platform, raw string) (string, bool) {
	field := firstField(cleanToken(raw))
	if field == "" {
		return "", false
	}
	key := unifyKey(p, field)
	if key == "" || len(key) > maxKeyLen {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", false
		}
	}
	return key, true
}

const maxKeyLen = 120

// unifyKey applies the per-platform canonical spelling (legacy UnifyKey rules).
func unifyKey(p Platform, key string) string {
	switch p {
	case CodeForces:
		return unifyCodeforces(key)
	case AtCoder:
		return strings.ToLower(key)
	case NowCoder:
		return key
	case LuoGu:
		if i := strings.IndexByte(key, '_'); i >= 0 {
			return strings.ToUpper(key[:i]) + key[i:]
		}
		return strings.ToUpper(key)
	case QOJ:
		trimmed := strings.TrimPrefix(key, "#")
		if isDigits(trimmed, 1, 12) {
			return trimmed
		}
		return strings.ToUpper(trimmed)
	case LeetCode:
		return strings.ToLower(key)
	default:
		return ""
	}
}

// unifyCodeforces normalizes 1679B/1679-b -> 1679-B; acmsguru-108 is kept as-is.
func unifyCodeforces(key string) string {
	if i := strings.LastIndexByte(key, '-'); i > 0 && i < len(key)-1 {
		return key[:i] + "-" + strings.ToUpper(key[i+1:])
	}
	i := 0
	for i < len(key) && isDigit(key[i]) {
		i++
	}
	if i > 0 && i < len(key) && isLetter(key[i]) {
		return key[:i] + "-" + strings.ToUpper(key[i:])
	}
	return key
}

// cleanToken trims surrounding whitespace (ideographic space included) and folds
// full-width digits/letters/underscore/hyphen to ASCII.
func cleanToken(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r == 0x3000: // ideographic space
			b.WriteByte(' ')
		case r >= 0xFF10 && r <= 0xFF19: // full-width digits
			b.WriteByte(byte('0' + (r - 0xFF10)))
		case r >= 0xFF21 && r <= 0xFF3A: // full-width uppercase
			b.WriteByte(byte('A' + (r - 0xFF21)))
		case r >= 0xFF41 && r <= 0xFF5A: // full-width lowercase
			b.WriteByte(byte('a' + (r - 0xFF41)))
		case r == 0xFF3F: // full-width underscore
			b.WriteByte('_')
		case r == 0xFF0D: // full-width hyphen-minus
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func firstField(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isLetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isDigits(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}
