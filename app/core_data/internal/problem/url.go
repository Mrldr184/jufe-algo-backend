package problem

import "strings"

// URL 按平台规则把 canonical problem_key 拼成题面链接（历史做题记录导出用）。
//
// 与 ParseLink/textLink 共用同一套规则，避免「解析一套、拼接另一套」漂移：
//   - CodeForces：1679-B → /problemset/problem/1679/B；104468-A（gym）→ /gym/104468/problem/A；
//     acmsguru-108 拼不出留空；
//   - AtCoder：abc372_c → /contests/abc372/tasks/abc372_c；
//   - NowCoder：21301 → /acm/problem/21301；
//   - LuoGu：P1001 / AT_abc372_c → /problem/<key>；
//   - QOJ：1000 → /problem/1000；
//   - LeetCode：two-sum（titleSlug）→ /problems/two-sum/（导出场景每行都是真实抓到的提交，
//     故意拼接；与前端任务场景 buildProblemUrl 对力扣返回空串的口径不同，见 03 §4.6）。
//
// 非法/无法识别的 key 一律返回空串：导出写空单元格，绝不写搜索页或假链接。
func URL(p Platform, key string) string {
	key = strings.TrimSpace(key)
	if key == "" || p == "" {
		return ""
	}
	link, err := textLink(p, key)
	if err != nil || link.Kind != KindProblem {
		return ""
	}
	return link.URL
}
