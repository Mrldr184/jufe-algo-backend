package problem

import (
	"net/url"
	"regexp"
	"strings"
)

// 宽松兜底规则（03 §4.6 / 前端 link.ts 口径）：
// 历史 problem_key 可能带题名、未归一或平台特有前缀（dp_a、iroha2019_day1_a、CF1000A…），
// 严格 textLink 解析失败时按这些规则再拼一次；仍拼不出返回空串（绝不写搜索页/假链接）。
var (
	looseCodeforcesRe = regexp.MustCompile(`^(\d{1,7})-?([A-Za-z]\d*)$`)
	looseAtCoderRe    = regexp.MustCompile(`^([A-Za-z0-9]+)_([A-Za-z0-9_]+)$`)
	looseNumericRe    = regexp.MustCompile(`^\d{1,12}$`)
	looseLuoGuRe      = regexp.MustCompile(`^[A-Za-z]{0,4}\d+[A-Za-z0-9_]*$`)
	looseLeetCodeRe   = regexp.MustCompile(`^[a-z0-9-]{1,120}$`)
)

// URL 按平台规则把 canonical problem_key 拼成题面链接（历史做题记录导出用）。
//
// 两段式：
//  1. 先走既有严格解析 textLink（保留 CF gym、题号归一、acmsguru 无链接等既有改进）；
//  2. 严格解析失败时按 03 §4.6 宽松规则兜底：AtCoder ^([A-Za-z0-9]+)_[A-Za-z0-9_]+$（dp_a /
//     iroha2019_day1_a）、洛谷 ^[A-Za-z]{0,4}\d+[A-Za-z0-9_]*$（CF1000A 等远程评测前缀）、
//     QOJ/牛客纯数字、力扣 slug、CF problemset 拆分。acmsguru 仍留空（拼不出正确题面）。
//
// 非法/无法识别的 key 一律返回空串：导出写空单元格。
func URL(p Platform, key string) string {
	key = strings.TrimSpace(key)
	if key == "" || p == "" {
		return ""
	}
	// 1) 严格解析：CF gym / 归一化题号 / 力扣 slug 等已有正确实现优先。
	if link, err := textLink(p, key); err == nil && link.Kind == KindProblem && link.URL != "" {
		return link.URL
	}
	// 2) 宽松兜底：先归一化，再按平台的宽松正则拼链接。
	return looseURL(p, UnifyKey(p, key))
}

// looseURL 是 textLink 失败后的宽松拼接；每个平台只接受自己明确的形态，拼不出返回空串。
func looseURL(p Platform, key string) string {
	if key == "" {
		return ""
	}
	switch p {
	case CodeForces:
		matches := looseCodeforcesRe.FindStringSubmatch(key)
		if matches == nil {
			return ""
		}
		return "https://codeforces.com/problemset/problem/" + url.PathEscape(matches[1]) + "/" + url.PathEscape(matches[2])
	case AtCoder:
		// 03 §4.6：按第一个下划线前的场次取 contest，task 用完整 canonical key（dp_a 不能截成 a）。
		matches := looseAtCoderRe.FindStringSubmatch(key)
		if matches == nil {
			return ""
		}
		return "https://atcoder.jp/contests/" + url.PathEscape(matches[1]) + "/tasks/" + url.PathEscape(key)
	case NowCoder:
		if !looseNumericRe.MatchString(key) {
			return ""
		}
		return "https://ac.nowcoder.com/acm/problem/" + url.PathEscape(key)
	case LuoGu:
		if !looseLuoGuRe.MatchString(key) {
			return ""
		}
		return "https://www.luogu.com.cn/problem/" + url.PathEscape(key)
	case QOJ:
		if !looseNumericRe.MatchString(key) {
			return ""
		}
		return "https://qoj.ac/problem/" + url.PathEscape(key)
	case LeetCode:
		if !looseLeetCodeRe.MatchString(key) {
			return ""
		}
		return "https://leetcode.cn/problems/" + url.PathEscape(key) + "/"
	default:
		return ""
	}
}
