package ojkit

import (
	"net/url"
	"strings"
)

// URL builds the canonical problem URL, or ("", false) when the platform rule
// cannot produce a trustworthy link (never returns a search page or a guess).
func URL(p Platform, key string) (string, bool) {
	canonical, ok := CanonicalKey(p, key)
	if !ok {
		return "", false
	}
	switch p {
	case CodeForces:
		contest, index, ok := splitCFKey(canonical)
		if !ok {
			return "", false // acmsguru/bare contest: no stable public page
		}
		return "https://codeforces.com/problemset/problem/" + url.PathEscape(contest) + "/" + url.PathEscape(index), true
	case AtCoder:
		contest, ok := atCoderContest(canonical)
		if !ok {
			return "", false
		}
		return "https://atcoder.jp/contests/" + url.PathEscape(contest) + "/tasks/" + url.PathEscape(canonical), true
	case NowCoder:
		if !isDigits(canonical, 1, 12) {
			return "", false
		}
		return "https://ac.nowcoder.com/acm/problem/" + url.PathEscape(canonical), true
	case LuoGu:
		if !isLuoGuKey(canonical) {
			return "", false
		}
		return "https://www.luogu.com.cn/problem/" + url.PathEscape(canonical), true
	case QOJ:
		if !isDigits(canonical, 1, 12) {
			return "", false
		}
		return "https://qoj.ac/problem/" + url.PathEscape(canonical), true
	case LeetCode:
		if !isLeetCodeSlug(canonical) {
			return "", false
		}
		return "https://leetcode.cn/problems/" + url.PathEscape(canonical) + "/", true
	default:
		return "", false
	}
}

// ParseURL extracts (platform, canonical key) from a known problem URL.
//
// Only canonical problem pages are accepted; contest/submission/user pages and
// CodeForces gym links return ok=false (their keys cannot round-trip cleanly).
func ParseURL(raw string) (Platform, string, bool) {
	u, ok := asURL(cleanToken(raw))
	if !ok {
		return "", "", false
	}
	host := strings.ToLower(u.Hostname())
	segs := splitPath(u.Path)
	switch {
	case isCodeforcesHost(host):
		return parseCodeforces(segs)
	case host == "atcoder.jp":
		return parseAtCoder(segs)
	case host == "ac.nowcoder.com" || host == "www.ac.nowcoder.com":
		return parseNowCoder(segs)
	case host == "luogu.com.cn" || host == "www.luogu.com.cn":
		return parseLuoGu(segs)
	case host == "qoj.ac" || host == "www.qoj.ac":
		return parseQOJ(segs)
	case host == "leetcode.cn" || host == "www.leetcode.cn":
		return parseLeetCode(segs)
	default:
		return "", "", false
	}
}

func parseCodeforces(segs []string) (Platform, string, bool) {
	if len(segs) == 4 && segs[0] == "problemset" && segs[1] == "problem" {
		return canonicalResult(CodeForces, segs[2]+"-"+segs[3])
	}
	if len(segs) == 4 && segs[0] == "contest" && segs[2] == "problem" {
		return canonicalResult(CodeForces, segs[1]+"-"+segs[3])
	}
	return "", "", false
}

func parseAtCoder(segs []string) (Platform, string, bool) {
	if len(segs) == 4 && segs[0] == "contests" && segs[2] == "tasks" {
		return canonicalResult(AtCoder, segs[3])
	}
	return "", "", false
}

func parseNowCoder(segs []string) (Platform, string, bool) {
	if len(segs) == 3 && segs[0] == "acm" && segs[1] == "problem" {
		return canonicalResult(NowCoder, segs[2])
	}
	return "", "", false
}

func parseLuoGu(segs []string) (Platform, string, bool) {
	if len(segs) == 2 && segs[0] == "problem" {
		return canonicalResult(LuoGu, segs[1])
	}
	return "", "", false
}

func parseQOJ(segs []string) (Platform, string, bool) {
	if len(segs) == 2 && segs[0] == "problem" {
		return canonicalResult(QOJ, segs[1])
	}
	return "", "", false
}

func parseLeetCode(segs []string) (Platform, string, bool) {
	if len(segs) == 2 && segs[0] == "problems" {
		return canonicalResult(LeetCode, segs[1])
	}
	return "", "", false
}

func canonicalResult(p Platform, raw string) (Platform, string, bool) {
	key, ok := CanonicalKey(p, raw)
	if !ok {
		return "", "", false
	}
	return p, key, true
}

func isCodeforcesHost(host string) bool {
	switch host {
	case "codeforces.com", "www.codeforces.com", "m1.codeforces.com", "m2.codeforces.com", "m3.codeforces.com":
		return true
	default:
		return false
	}
}

// asURL accepts http(s) URLs, with or without the scheme.
func asURL(raw string) (*url.URL, bool) {
	if raw == "" || hasURLSpace(raw) {
		return nil, false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return nil, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, false
	}
	return parsed, true
}

// hasURLSpace rejects URLs containing raw whitespace (space/tab/newline/CR).
func hasURLSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 0x20, 0x09, 0x0a, 0x0d:
			return true
		}
	}
	return false
}

func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "/")
	segs := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			segs = append(segs, part)
		}
	}
	return segs
}

// splitCFKey splits "1679-B" / "1679-B1"; acmsguru and bare contests fail.
func splitCFKey(key string) (contest, index string, ok bool) {
	i := strings.IndexByte(key, '-')
	if i <= 0 || i >= len(key)-1 {
		return "", "", false
	}
	contest, index = key[:i], key[i+1:]
	if !isDigits(contest, 1, 7) || !isLetter(index[0]) {
		return "", "", false
	}
	for j := 1; j < len(index); j++ {
		if !isDigit(index[j]) {
			return "", "", false
		}
	}
	return contest, index, true
}

// atCoderContest derives the contest id from a task id.
//
// Strict shape: abc372_c (contest id ends with digits). Loose legacy shape:
// dp_a, iroha2019_day1_a (first underscore separates the contest id).
func atCoderContest(key string) (string, bool) {
	i := strings.IndexByte(key, '_')
	if i < 2 || i == len(key)-1 {
		return "", false
	}
	contest, task := key[:i], key[i+1:]
	if len(contest) > 12 || len(task) > 64 {
		return "", false
	}
	for j := 0; j < len(contest); j++ {
		c := contest[j]
		if !isDigit(c) && (c < 'a' || c > 'z') {
			return "", false
		}
	}
	for j := 0; j < len(task); j++ {
		c := task[j]
		if !isDigit(c) && (c < 'a' || c > 'z') && c != '_' {
			return "", false
		}
	}
	return contest, true
}

// isLuoGuKey accepts main ids (P1001/B2001/SP123/U123/T123) and AT_ remote ids.
func isLuoGuKey(key string) bool {
	if strings.HasPrefix(key, "AT_") {
		rest := key[3:]
		if len(rest) < 2 || len(rest) > 40 {
			return false
		}
		for i := 0; i < len(rest); i++ {
			c := rest[i]
			if !isDigit(c) && (c < 'a' || c > 'z') && c != '_' {
				return false
			}
		}
		return true
	}
	prefixes := []string{"SP", "P", "B", "U", "T"}
	for _, prefix := range prefixes {
		if strings.HasPrefix(key, prefix) {
			return isDigits(key[len(prefix):], 1, 7)
		}
	}
	return false
}

// isLeetCodeSlug accepts lowercase letters/digits/hyphen.
func isLeetCodeSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 120 {
		return false
	}
	for i := 0; i < len(slug); i++ {
		c := slug[i]
		if !isDigit(c) && (c < 'a' || c > 'z') && c != '-' {
			return false
		}
	}
	return true
}
