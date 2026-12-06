package problem

import "strings"

// UnifyKey 把「用户手填的题号 / 旧版含题名的 key / 规范题号」收敛为 canonical key。
//
// 规则（Phase 2 定稿）：
//   - CodeForces：取第一个空格前的部分；1679B / 1679-b → 1679-B；acmsguru-108 保持；
//   - AtCoder：取第一个空格前并小写（abc372_C → abc372_c）；
//   - NowCoder：取第一个空格前（旧版 key 形如 "21301 题名"）；
//   - LuoGu：取第一个空格前；含下划线只大写前缀（AT_abc372_c 保持后缀），否则整体大写（p1001→P1001）；
//   - QOJ：去掉前导 #，纯数字保持，其余大写；
//   - LeetCode：取第一个空格前并小写（slug）。
func UnifyKey(platform Platform, raw string) string {
	key := firstField(raw)
	if key == "" {
		return ""
	}
	switch platform {
	case CodeForces:
		return unifyCodeforcesKey(key)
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
		trimmed := strings.TrimSpace(strings.TrimPrefix(key, "#"))
		if isAllDigits(trimmed) {
			return trimmed
		}
		return strings.ToUpper(trimmed)
	case LeetCode:
		return strings.ToLower(key)
	default:
		return key
	}
}

// unifyCodeforcesKey 归一 CF 题号：1679B→1679-B、1679-b→1679-B、acmsguru-108 保持。
func unifyCodeforcesKey(key string) string {
	if key == "" {
		return ""
	}
	// 已带连字符（1679-B / acmsguru-108）：只把最后一段的字母大写，数字段不变。
	if i := strings.LastIndexByte(key, '-'); i > 0 && i < len(key)-1 {
		return key[:i] + "-" + strings.ToUpper(key[i+1:])
	}
	// 数字段 + 字母段（1679B / 4a）：插连字符并大写字母段。
	i := 0
	for i < len(key) && key[i] >= '0' && key[i] <= '9' {
		i++
	}
	if i > 0 && i < len(key) && isASCIILetter(key[i]) {
		return key[:i] + "-" + strings.ToUpper(key[i:])
	}
	return key
}

// firstField 返回按空白切分后的第一段（空串返回 ""）。
func firstField(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// normalizeToken 小写并去空白，用于平台名/关键词归一。
func normalizeToken(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}
