package api_test

// 测试客户端的「源 IP」身份（W7-02 收尾：合跑稳定）。
//
// 为什么需要：cmd/server 的应用层限流按客户端 IP 建桶（普通私有 API 30r/s burst 60、
// 登录 5r/m burst 5、认领/教师注册 5r/m burst 5）。权限矩阵/多 spec 用例会在极短时间
// 内从同一连接对端（127.0.0.1）发上百个请求，合跑时会把桶打满，得到与断言无关的 429。
// 真实生产里每个浏览器都是从不同公网 IP 来的，测试进程的「单个 127.0.0.1」是失真。
//
// 标准做法（部署允许的 opt-in 语义）：
//   - 测试服务器子进程固定 TRUST_FORWARDED_FOR=true（生产在 Nginx 之后也必须是 true）；
//   - 每个请求默认注入唯一 X-Forwarded-For（10.77.x.y，按请求序号），等价于「独立客户端」；
//   - 需要验证限流本身的用例调用 pinClientIP(ip)，让所有请求共用同一桶，继续断言
//     429 + Retry-After + RATE_LIMITED；
//   - 生产中间件与限流常量一行不改。
//
// 安全前提与生产一致：只有边缘代理覆盖写入 XFF 时才可信；测试里由我们自己写入，
// 不存在「客户端伪造绕过限流」的语义。

import (
	"fmt"
	"net/http"
	"sync/atomic"
)

// clientIdentity is embedded in stack; zero value means "unique IP per request".
type clientIdentity struct {
	seq atomic.Uint64
	// pinned is empty by default; pinClientIP sets it for rate-limit cases.
	pinned string
}

// nextClientIP returns the X-Forwarded-For value for one request.
//
// Unpinned: 10.77.<seq/254 % 254>.<seq%254 + 1> — 该空间足够任何单测跑完不重复，
// 且是私有地址段，不会与真实流量混淆。Pinned: 固定值（限流用例）。
func (s *stack) nextClientIP() string {
	if s.identity.pinned != "" {
		return s.identity.pinned
	}
	n := s.identity.seq.Add(1)
	return fmt.Sprintf("10.77.%d.%d", (n/254)%254, n%254+1)
}

// injectClientIP stamps the per-request identity header. Every request helper in
// this package MUST go through it (do / doRaw / requestWithCookie / multipart /
// plugin doWithHeaders), otherwise that request falls back to 127.0.0.1 and can
// pollute the shared bucket.
func (s *stack) injectClientIP(req *http.Request) {
	req.Header.Set("X-Forwarded-For", s.nextClientIP())
}

// pinClientIP makes all subsequent requests from this stack share one client IP,
// so a rate-limit case really exercises one token bucket. Call it before the burst.
func (s *stack) pinClientIP(ip string) {
	s.identity.pinned = ip
}
