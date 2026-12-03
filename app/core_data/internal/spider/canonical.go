package spider

import "strings"

// platformAliases 平台名归一表：key 为去掉首尾空格并小写后的写法，value 为标准 PascalCase 常量。
//
// 全栈严格使用 "CodeForces"/"AtCoder"/"NowCoder"/"LuoGu"/"QOJ"/"LeetCode"；历史数据与前端
// 偶有 "Codeforces"、"atcoder"、"leetcode-cn" 之类的写法，必须在入口经 CanonicalPlatform 归一后
// 再落库/查询，避免同一平台在库里存成两种大小写。
var platformAliases = map[string]string{
	"codeforces":  CodeForces,
	"atcoder":     AtCoder,
	"nowcoder":    NowCoder,
	"luogu":       LuoGu,
	"qoj":         QOJ,
	"leetcode":    LeetCode,
	"leetcode-cn": LeetCode,
	"leetcode_cn": LeetCode,
}

// CanonicalPlatform 把平台名归一为标准 PascalCase 常量（大小写不敏感）。
//
// 返回值 ok 为 false 表示不是受支持的平台，调用方应返回明确的参数错误，
// 而不是把原始字符串直接写库（platforms.platform 的 CHECK 约束会拒绝非法值）。
func CanonicalPlatform(name string) (string, bool) {
	canonical, ok := platformAliases[strings.ToLower(strings.TrimSpace(name))]
	return canonical, ok
}
