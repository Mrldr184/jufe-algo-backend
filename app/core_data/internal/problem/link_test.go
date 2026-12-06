package problem

import "testing"

func TestParseLink(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		wantErr  string // 空=成功
		platform Platform
		kind     Kind
		key      string
		wantURL  bool
	}{
		{"CF problemset URL", "https://codeforces.com/problemset/problem/1679/A", "", CodeForces, KindProblem, "1679-A", true},
		{"CF contest URL", "https://codeforces.com/contest/1679/problem/B", "", CodeForces, KindProblem, "1679-B", true},
		{"CF gym URL", "https://codeforces.com/gym/104468/problem/A", "", CodeForces, KindProblem, "104468-A", true},
		{"CF m1 镜像", "https://m1.codeforces.com/contest/1679/problem/A", "", CodeForces, KindProblem, "1679-A", true},
		{"CF 无 scheme", "codeforces.com/problemset/problem/1679/A", "", CodeForces, KindProblem, "1679-A", true},
		{"CF 比赛页", "https://codeforces.com/contest/1679", CodeNotProblem, CodeForces, KindContest, "", false},
		{"CF 用户页", "https://codeforces.com/profile/tourist", CodeNotProblem, CodeForces, KindOther, "", false},
		{"AtCoder 题目页", "https://atcoder.jp/contests/abc372/tasks/abc372_c", "", AtCoder, KindProblem, "abc372_c", true},
		{"AtCoder 比赛页", "https://atcoder.jp/contests/abc372", CodeNotProblem, AtCoder, KindContest, "", false},
		{"NowCoder 题目页", "https://ac.nowcoder.com/acm/problem/21301", "", NowCoder, KindProblem, "21301", true},
		{"NowCoder www 等价", "https://www.ac.nowcoder.com/acm/problem/21301", "", NowCoder, KindProblem, "21301", true},
		{"NowCoder 比赛页", "https://ac.nowcoder.com/acm/contest/12345", CodeNotProblem, NowCoder, KindContest, "", false},
		{"洛谷题目页", "https://www.luogu.com.cn/problem/P1001", "", LuoGu, KindProblem, "P1001", true},
		{"洛谷无 www", "https://luogu.com.cn/problem/p1001", "", LuoGu, KindProblem, "P1001", true},
		{"QOJ 题目页", "https://qoj.ac/problem/1000", "", QOJ, KindProblem, "1000", true},
		{"力扣题目页", "https://leetcode.cn/problems/two-sum/", "", LeetCode, KindProblem, "two-sum", true},
		{"非白名单 host", "https://github.com/foo/bar", CodeNotOJ, "", "", "", false},
		{"纯洛谷 P", "P1001", "", LuoGu, KindProblem, "P1001", true},
		{"纯洛谷 B", "B2001", "", LuoGu, KindProblem, "B2001", true},
		{"纯洛谷 SP", "SP123", "", LuoGu, KindProblem, "SP123", true},
		{"纯洛谷 AT", "AT_abc372_c", "", LuoGu, KindProblem, "AT_abc372_c", true},
		{"纯 CF 无连字符", "1679A", "", CodeForces, KindProblem, "1679-A", true},
		{"纯 CF 连字符", "1679-B", "", CodeForces, KindProblem, "1679-B", true},
		{"纯 CF acmsguru", "acmsguru-108", "", CodeForces, KindProblem, "acmsguru-108", false},
		{"纯 AtCoder", "abc372_c", "", AtCoder, KindProblem, "abc372_c", true},
		{"纯 AtCoder 大写", "ABC372_C", "", AtCoder, KindProblem, "abc372_c", true},
		{"关键词 洛谷", "洛谷 P1001", "", LuoGu, KindProblem, "P1001", true},
		{"关键词 CF", "CF 1679B", "", CodeForces, KindProblem, "1679-B", true},
		{"关键词 Codeforces", "Codeforces 1679-B", "", CodeForces, KindProblem, "1679-B", true},
		{"关键词 牛客", "牛客 21301", "", NowCoder, KindProblem, "21301", true},
		{"关键词 QOJ", "QOJ 1000", "", QOJ, KindProblem, "1000", true},
		{"关键词 力扣", "力扣 two-sum", "", LeetCode, KindProblem, "two-sum", true},
		{"纯数字歧义", "1000", CodeAmbiguous, "", "", "", false},
		{"空输入", "   ", CodeEmpty, "", "", "", false},
		{"无法识别", "hello world", CodeInvalid, "", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			link, err := ParseLink(tt.raw)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("期望错误 %s，实际成功: %+v", tt.wantErr, link)
				}
				if got := CodeOf(err); got != tt.wantErr {
					t.Fatalf("错误码 = %s, want %s (err=%v)", got, tt.wantErr, err)
				}
				if tt.platform != "" && link.Platform != tt.platform {
					t.Fatalf("错误行 platform = %s, want %s", link.Platform, tt.platform)
				}
				if tt.kind != "" && link.Kind != tt.kind {
					t.Fatalf("错误行 kind = %s, want %s", link.Kind, tt.kind)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if link.Platform != tt.platform || link.Kind != tt.kind || link.Key != tt.key {
				t.Fatalf("解析结果 = %+v, want platform=%s kind=%s key=%s", link, tt.platform, tt.kind, tt.key)
			}
			if tt.wantURL && link.URL == "" {
				t.Fatalf("期望生成规范 URL，实际为空: %+v", link)
			}
		})
	}
}

func TestParseLinkCodeforcesGymURL(t *testing.T) {
	link, err := ParseLink("https://codeforces.com/gym/104468/problem/C")
	if err != nil {
		t.Fatalf("gym 解析失败: %v", err)
	}
	want := "https://codeforces.com/gym/104468/problem/C"
	if link.URL != want {
		t.Fatalf("gym URL = %q, want %q", link.URL, want)
	}
}
