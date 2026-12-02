package spider

import (
	"net/http"
	"time"
)

// DefaultHTTPTimeout 是所有 OJ 抓取/登录 HTTP 请求的统一超时。
//
// 禁止再使用 http.DefaultClient / http.Get：没有超时的请求在平台无响应时会
// 一直挂住 asynq worker，最终拖死整个抓取队列。
const DefaultHTTPTimeout = 30 * time.Second

// NewHTTPClient 返回统一配置的 HTTP Client。
//
// 参数:
//   - jar http.CookieJar Cookie 容器；不需要保持登录态时传 nil
//
// 返回值:
//   - *http.Client 超时固定为 DefaultHTTPTimeout 的客户端
func NewHTTPClient(jar http.CookieJar) *http.Client {
	return &http.Client{
		Timeout: DefaultHTTPTimeout,
		Jar:     jar,
	}
}
