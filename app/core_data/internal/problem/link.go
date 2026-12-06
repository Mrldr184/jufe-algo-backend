package problem

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	// cfKeyRe 匹配规范/手填 CF 题号：1679A、1679-A、4a。
	cfKeyRe = regexp.MustCompile(`^(\d{1,7})-?([A-Za-z]\d*)$`)
	// cfAcmsguruRe 匹配 acmsguru 题号（保持原样，不生成 URL）。
	cfAcmsguruRe = regexp.MustCompile(`^acmsguru-\d{1,4}$`)
	// atCoderKeyRe 匹配 AtCoder taskId：abc372_c / arc123_a。
	atCoderKeyRe = regexp.MustCompile(`^([a-z]{2,8}\d{2,4})_([a-z]\d*)$`)
	// luoguKeyRe 匹配洛谷主站题号：P1001 / B2001 / SP123 / U123 / T123。
	luoguKeyRe = regexp.MustCompile(`(?i)^(p|b|sp|u|t)\d{1,7}$`)
	// luoguATRe 匹配洛谷 AT 远程评测题号：AT_abc372_c（后缀保持小写）。
	luoguATRe = regexp.MustCompile(`(?i)^at_[a-z0-9_]{2,40}$`)
	// nowCoderIDRe 匹配牛客题目 ID（纯数字）。
	nowCoderIDRe = regexp.MustCompile(`^\d{1,12}$`)
	// leetSlugRe 匹配力扣题目标识（slug）。
	leetSlugRe = regexp.MustCompile(`^[a-z0-9-]{1,120}$`)
)

// ParseLink 解析用户粘贴的题目链接或手填题号（不联网）。
//
// 支持：
//   - CF：/problemset/problem/{contest}/{index}、/contest/{contest}/problem/{index}、
//     /gym/{gym}/problem/{index}、m1/m2/m3.codeforces.com 镜像；
//   - AtCoder：/contests/{contest}/tasks/{taskId}；
//   - 牛客：/acm/problem/{id}（www 等价）；
//   - 洛谷：/problem/{pid}（www/luogu.com.cn 等价）；
//   - QOJ：/problem/{pid}；
//   - 力扣：/problems/{slug}/（调用方拒绝作为指定题）；
//   - 纯题号：P1001/B2001/SP123、1679A/1679-B、abc372_c、「洛谷 P1001」「CF 1679B」「牛客 21301」「QOJ 1000」。
//
// 比赛页/提交记录/题单/用户页返回 LINK_NOT_PROBLEM；非白名单 host 返回 LINK_NOT_OJ；
// 纯数字无平台关键词返回 LINK_AMBIGUOUS（无法区分牛客/QOJ）。
func ParseLink(raw string) (Link, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Link{}, NewError(CodeEmpty, "链接或题号不能为空")
	}
	if u, ok := asURL(s); ok {
		return parseURL(u)
	}
	return parseText(s)
}

// asURL 判断输入是否像 URL（支持无 scheme 的 "codeforces.com/..."）。
func asURL(raw string) (*url.URL, bool) {
	candidate := raw
	if !strings.Contains(raw, "://") {
		first := raw
		if i := strings.IndexAny(first, "/?#"); i >= 0 {
			first = first[:i]
		}
		if !strings.Contains(first, ".") {
			return nil, false
		}
		candidate = "https://" + raw
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Host == "" {
		return nil, false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, false
	}
	return u, true
}

// parseURL 按 host 分派解析。
func parseURL(u *url.URL) (Link, error) {
	host := strings.ToLower(u.Hostname())
	segs := splitPath(u.Path)
	switch {
	case isCodeforcesHost(host):
		return parseCodeforcesPath(u, segs)
	case host == "atcoder.jp":
		return parseAtCoderPath(u, segs)
	case host == "ac.nowcoder.com" || host == "www.ac.nowcoder.com" || host == "nowcoder.com" || host == "www.nowcoder.com":
		return parseNowCoderPath(u, segs)
	case host == "luogu.com.cn" || host == "www.luogu.com.cn":
		return parseLuoguPath(u, segs)
	case host == "qoj.ac" || host == "www.qoj.ac":
		return parseQOJPath(u, segs)
	case host == "leetcode.cn" || host == "www.leetcode.cn" || host == "leetcode.com" || host == "www.leetcode.com":
		return parseLeetCodePath(u, segs)
	default:
		return Link{}, NewError(CodeNotOJ, "不是受支持的 OJ 链接（支持 CodeForces/AtCoder/牛客/洛谷/QOJ/力扣）")
	}
}

func isCodeforcesHost(host string) bool {
	switch host {
	case "codeforces.com", "www.codeforces.com", "m1.codeforces.com", "m2.codeforces.com", "m3.codeforces.com":
		return true
	default:
		return false
	}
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

func parseCodeforcesPath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 4 && segs[0] == "problemset" && segs[1] == "problem" {
		return codeforcesProblemLink(u, segs[2], segs[3], false)
	}
	if len(segs) >= 4 && segs[0] == "contest" && segs[2] == "problem" {
		return codeforcesProblemLink(u, segs[1], segs[3], false)
	}
	if len(segs) >= 4 && segs[0] == "gym" && segs[2] == "problem" {
		return codeforcesProblemLink(u, segs[1], segs[3], true)
	}
	if len(segs) >= 2 && (segs[0] == "contest" || segs[0] == "gym") {
		return Link{Platform: CodeForces, Kind: KindContest, URL: u.String()},
			NewError(CodeNotProblem, "这是 CodeForces 比赛页，不是题目链接")
	}
	return Link{Platform: CodeForces, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（提交记录/用户页/题单）")
}

func codeforcesProblemLink(u *url.URL, contest, index string, gym bool) (Link, error) {
	contest = strings.TrimSpace(contest)
	index = strings.TrimSpace(index)
	if !isAllDigits(contest) || !cfKeyRe.MatchString("0-"+index) {
		return Link{Platform: CodeForces, Kind: KindOther, URL: u.String()},
			NewError(CodeInvalid, "无法识别的 CodeForces 题目链接")
	}
	rawID := contest + "-" + strings.ToUpper(index)
	return Link{
		Platform: CodeForces,
		Kind:     KindProblem,
		RawID:    rawID,
		Key:      UnifyKey(CodeForces, rawID),
		URL:      codeforcesURL(contest, index, gym),
	}, nil
}

func parseAtCoderPath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 4 && segs[0] == "contests" && segs[2] == "tasks" {
		taskID := strings.ToLower(strings.TrimSpace(segs[3]))
		if !atCoderKeyRe.MatchString(taskID) {
			return Link{Platform: AtCoder, Kind: KindOther, URL: u.String()},
				NewError(CodeInvalid, "无法识别的 AtCoder 题号")
		}
		return Link{
			Platform: AtCoder,
			Kind:     KindProblem,
			RawID:    taskID,
			Key:      UnifyKey(AtCoder, taskID),
			URL:      atCoderURL(segs[1], taskID),
		}, nil
	}
	if len(segs) >= 2 && segs[0] == "contests" {
		return Link{Platform: AtCoder, Kind: KindContest, URL: u.String()},
			NewError(CodeNotProblem, "这是 AtCoder 比赛页，不是题目链接")
	}
	return Link{Platform: AtCoder, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（提交记录/用户页/题单）")
}

func parseNowCoderPath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 3 && segs[0] == "acm" && segs[1] == "problem" {
		id := strings.TrimSpace(segs[2])
		if !nowCoderIDRe.MatchString(id) {
			return Link{Platform: NowCoder, Kind: KindOther, URL: u.String()},
				NewError(CodeInvalid, "无法识别的牛客题目 ID")
		}
		return Link{
			Platform: NowCoder,
			Kind:     KindProblem,
			RawID:    id,
			Key:      UnifyKey(NowCoder, id),
			URL:      "https://ac.nowcoder.com/acm/problem/" + url.PathEscape(id),
		}, nil
	}
	if len(segs) >= 2 && segs[0] == "acm" && segs[1] == "contest" {
		return Link{Platform: NowCoder, Kind: KindContest, URL: u.String()},
			NewError(CodeNotProblem, "这是牛客比赛页，不是题目链接（请粘贴 /acm/problem/ 题目页）")
	}
	return Link{Platform: NowCoder, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（提交记录/用户页/题单）")
}

func parseLuoguPath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 2 && segs[0] == "problem" {
		pid := strings.TrimSpace(segs[1])
		key := UnifyKey(LuoGu, pid)
		if !luoguKeyRe.MatchString(key) && !luoguATRe.MatchString(key) {
			return Link{Platform: LuoGu, Kind: KindOther, URL: u.String()},
				NewError(CodeInvalid, "无法识别的洛谷题号")
		}
		return Link{
			Platform: LuoGu,
			Kind:     KindProblem,
			RawID:    pid,
			Key:      key,
			URL:      "https://www.luogu.com.cn/problem/" + url.PathEscape(key),
		}, nil
	}
	return Link{Platform: LuoGu, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（题单/比赛/用户页）")
}

func parseQOJPath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 2 && segs[0] == "problem" {
		pid := strings.TrimPrefix(strings.TrimSpace(segs[1]), "#")
		if !isAllDigits(pid) {
			return Link{Platform: QOJ, Kind: KindOther, URL: u.String()},
				NewError(CodeInvalid, "无法识别的 QOJ 题目 ID")
		}
		return Link{
			Platform: QOJ,
			Kind:     KindProblem,
			RawID:    pid,
			Key:      UnifyKey(QOJ, pid),
			URL:      "https://qoj.ac/problem/" + url.PathEscape(pid),
		}, nil
	}
	return Link{Platform: QOJ, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（比赛/提交记录页）")
}

func parseLeetCodePath(u *url.URL, segs []string) (Link, error) {
	if len(segs) >= 2 && segs[0] == "problems" {
		slug := strings.ToLower(strings.TrimSpace(segs[1]))
		if !leetSlugRe.MatchString(slug) {
			return Link{Platform: LeetCode, Kind: KindOther, URL: u.String()},
				NewError(CodeInvalid, "无法识别的力扣题目标识")
		}
		return Link{
			Platform: LeetCode,
			Kind:     KindProblem,
			RawID:    slug,
			Key:      UnifyKey(LeetCode, slug),
			URL:      "https://leetcode.cn/problems/" + url.PathEscape(slug) + "/",
		}, nil
	}
	if len(segs) >= 2 && segs[0] == "contest" {
		return Link{Platform: LeetCode, Kind: KindContest, URL: u.String()},
			NewError(CodeNotProblem, "这是力扣比赛页，不是题目链接")
	}
	return Link{Platform: LeetCode, Kind: KindOther, URL: u.String()},
		NewError(CodeNotProblem, "不是题目链接（题单/用户页）")
}

// parseText 解析纯题号（含平台关键词）。
func parseText(s string) (Link, error) {
	lower := strings.ToLower(s)
	// 平台关键词：<关键词> <题号>（如「洛谷 P1001」「CF 1679B」）。
	if i := strings.IndexAny(s, " 	"); i > 0 {
		if p, ok := ParsePlatform(s[:i]); ok {
			if rest := strings.TrimSpace(s[i+1:]); rest != "" {
				return textLink(p, rest)
			}
		}
	}
	// 无空格 CF 前缀：CF1679A / Codeforces1679A。
	for _, prefix := range []string{"codeforces", "cf"} {
		if strings.HasPrefix(lower, prefix) && len(s) > len(prefix) {
			if link, err := textLink(CodeForces, s[len(prefix):]); err == nil {
				return link, nil
			}
		}
	}
	switch {
	case cfKeyRe.MatchString(s) || cfAcmsguruRe.MatchString(lower):
		return textLink(CodeForces, s)
	case atCoderKeyRe.MatchString(lower):
		return textLink(AtCoder, s)
	case luoguKeyRe.MatchString(s) || luoguATRe.MatchString(s):
		return textLink(LuoGu, s)
	case isAllDigits(strings.TrimPrefix(s, "#")):
		return Link{}, NewError(CodeAmbiguous, "纯数字题号无法确定平台，请带平台名（如「牛客 21301」「QOJ 1000」）或粘贴链接")
	default:
		return Link{}, NewError(CodeInvalid, "无法识别的题号或链接")
	}
}

// textLink 把平台 + 题号文本转成 Link（并生成规范 URL）。
func textLink(p Platform, rest string) (Link, error) {
	key := UnifyKey(p, rest)
	if key == "" {
		return Link{}, NewError(CodeInvalid, "题号不能为空")
	}
	switch p {
	case CodeForces:
		if cfAcmsguruRe.MatchString(strings.ToLower(key)) {
			return Link{Platform: p, Kind: KindProblem, RawID: key, Key: key}, nil
		}
		m := cfKeyRe.FindStringSubmatch(key)
		if m == nil {
			return Link{}, NewError(CodeInvalid, "不是合法的 CodeForces 题号（如 1679B / 1679-B）")
		}
		contest, index := m[1], m[2]
		rawID := contest + "-" + index
		return Link{
			Platform: p,
			Kind:     KindProblem,
			RawID:    rawID,
			Key:      UnifyKey(p, rawID),
			URL:      codeforcesURL(contest, index, isGymContest(contest)),
		}, nil
	case AtCoder:
		lowerKey := strings.ToLower(key)
		if !atCoderKeyRe.MatchString(lowerKey) {
			return Link{}, NewError(CodeInvalid, "不是合法的 AtCoder 题号（如 abc372_c）")
		}
		contest := strings.SplitN(lowerKey, "_", 2)[0]
		return Link{Platform: p, Kind: KindProblem, RawID: lowerKey, Key: lowerKey, URL: atCoderURL(contest, lowerKey)}, nil
	case NowCoder:
		if !nowCoderIDRe.MatchString(key) {
			return Link{}, NewError(CodeInvalid, "不是合法的牛客题目 ID（纯数字，如 21301）")
		}
		return Link{Platform: p, Kind: KindProblem, RawID: key, Key: key, URL: "https://ac.nowcoder.com/acm/problem/" + url.PathEscape(key)}, nil
	case LuoGu:
		if !luoguKeyRe.MatchString(key) && !luoguATRe.MatchString(key) {
			return Link{}, NewError(CodeInvalid, "不是合法的洛谷题号（如 P1001 / B2001 / SP123 / AT_abc372_c）")
		}
		return Link{Platform: p, Kind: KindProblem, RawID: key, Key: key, URL: "https://www.luogu.com.cn/problem/" + url.PathEscape(key)}, nil
	case QOJ:
		pid := strings.TrimPrefix(key, "#")
		if !isAllDigits(pid) {
			return Link{}, NewError(CodeInvalid, "不是合法的 QOJ 题目 ID（数字，如 1000）")
		}
		return Link{Platform: p, Kind: KindProblem, RawID: pid, Key: pid, URL: "https://qoj.ac/problem/" + url.PathEscape(pid)}, nil
	case LeetCode:
		slug := strings.ToLower(key)
		if !leetSlugRe.MatchString(slug) {
			return Link{}, NewError(CodeInvalid, "不是合法的力扣题目标识（slug，如 two-sum）")
		}
		return Link{Platform: p, Kind: KindProblem, RawID: slug, Key: slug, URL: "https://leetcode.cn/problems/" + url.PathEscape(slug) + "/"}, nil
	default:
		return Link{}, NewError(CodeInvalid, "不支持的平台")
	}
}

// codeforcesURL 生成规范 CF 题目链接；gym 走 /gym/ 路径。
func codeforcesURL(contest, index string, gym bool) string {
	if gym {
		return "https://codeforces.com/gym/" + url.PathEscape(contest) + "/problem/" + url.PathEscape(index)
	}
	return "https://codeforces.com/problemset/problem/" + url.PathEscape(contest) + "/" + url.PathEscape(index)
}

// atCoderURL 生成规范 AtCoder 题目链接。
func atCoderURL(contest, taskID string) string {
	return "https://atcoder.jp/contests/" + url.PathEscape(contest) + "/tasks/" + url.PathEscape(taskID)
}

// isGymContest 判断 CF contestId 是否按 gym 处理（gym id ≥ 100000）。
func isGymContest(contest string) bool {
	id, err := strconv.Atoi(contest)
	return err == nil && id >= 100000
}
