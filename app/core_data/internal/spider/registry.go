package spider

import (
	"strings"

	"github.com/go-kratos/kratos/v2/log"
)

var (
	NowCoder   = "NowCoder"
	AtCoder    = "AtCoder"
	LuoGu      = "LuoGu"
	CodeForces = "CodeForces"
	QOJ        = "QOJ"
)
var registry = map[string]Provider{}

// Register 注册 provider。
//
// 平台名先经 CanonicalPlatform 归一，保证注册表 key 与全栈标准写法一致；
// 未登记的别名不会被注册，避免同一平台出现两个 key。
//
// 参数:
//   - p Provider 提供器
func Register(p Provider) {
	name := strings.TrimSpace(p.Name())
	if canonical, ok := CanonicalPlatform(name); ok {
		name = canonical
	}
	if _, ok := registry[name]; ok {
		log.Error("爬虫Provider重复注册：", name)
	}
	registry[name] = p
}

// Get 获取 Provider。
//
// name 先经 CanonicalPlatform 归一（大小写/首尾空格不敏感）后再查注册表，
// 避免调用方传 "codeforces"、"Codeforces" 等写法时查不到已注册的 Provider。
//
// 参数:
//   - name string Provider 名称
//
// 返回值:
//   - Provider
//   - bool 是否找到相关Provider
func Get(name string) (Provider, bool) {
	if canonical, ok := CanonicalPlatform(name); ok {
		name = canonical
	} else {
		name = strings.TrimSpace(name)
	}
	p, ok := registry[name]
	return p, ok
}
