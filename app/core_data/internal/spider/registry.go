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
	LeetCode   = "LeetCode"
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

// DisabledServerSyncPlatforms 是阶段 2 起硬禁用服务端提交抓取的平台（v5 §6.7 / D9）。
// 洛谷 / QOJ 只能通过浏览器插件在学生本人登录态下同步；是否配置 oj.env 不再影响判定。
var DisabledServerSyncPlatforms = map[string]struct{}{
	LuoGu: {},
	QOJ:   {},
}

// IsServerSyncEnabled 统一判定某平台当前是否具备服务端自动抓取能力。
//
// 语义（唯一真相源）：
//   - 平台名先经 CanonicalPlatform 归一，大小写/首尾空格不敏感；不认识的平台返回 false；
//   - DisabledServerSyncPlatforms 中的平台（洛谷 / QOJ）恒返回 false，不依赖是否配置 oj.env；
//   - 已注册 Provider 实现 CredentialsChecker 时，以 HasServerCredentials() 为准；
//   - Provider 未实现 CredentialsChecker（免登公开接口平台，如 CodeForces/力扣）或暂未注册时返回 true。
//
// 所有需要区分“服务端自动抓取”与“阶段 2 浏览器插件同步”的入口（SetSpider、Update、Retry、
// LoadData 全平台跳过、HasPendingFullSync 补跑判定）必须复用此函数，杜绝多处口径分裂导致
// pending_full_sync 永不清或每小时误补投 bind_followup。
func IsServerSyncEnabled(platform string) bool {
	canonical, ok := CanonicalPlatform(platform)
	if !ok {
		return false
	}
	if _, disabled := DisabledServerSyncPlatforms[canonical]; disabled {
		return false
	}
	if p, registered := registry[canonical]; registered {
		if checker, hasChecker := p.(CredentialsChecker); hasChecker {
			return checker.HasServerCredentials()
		}
	}
	return true
}
