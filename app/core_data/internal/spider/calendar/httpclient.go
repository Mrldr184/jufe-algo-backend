package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	// DefaultHTTPTimeout 是赛历抓取的统一超时（遵循后端 AGENTS：平台 HTTP 客户端必须设 30s 超时）。
	DefaultHTTPTimeout = 30 * time.Second
	// maxCalendarResponseBytes 是单次响应体上限：CF contest.list 约 413KB，超限视为异常页面/攻击面。
	maxCalendarResponseBytes = 8 << 20
	// BrowserUserAgent 是统一浏览器 UA（CF/AtCoder 对默认 Go UA 不友好；力扣 GraphQL 也要求正常 UA）。
	BrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"
)

// ErrUpstreamStatus 表示平台返回了非 2xx 状态码。
var ErrUpstreamStatus = errors.New("赛历抓取：平台返回非 2xx 状态")

// httpClientLike 是赛历抓取器持有的 HTTP 客户端类型别名（*http.Client），
// 便于单测用 httptest.Server.Client() 注入，同时不引入额外接口复杂度。
type httpClientLike = http.Client

// newBrowserHTTPClient 返回带 30s 超时的客户端。
func newBrowserHTTPClient() *http.Client {
	return &http.Client{Timeout: DefaultHTTPTimeout}
}

// newBrowserRequest 构造带浏览器 UA 的请求。
func newBrowserRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", BrowserUserAgent)
	req.Header.Set("Accept", "*/*")
	return req, nil
}

// fetchResponse 执行请求并返回响应体（限长）；非 2xx 返回带状态码的 ErrUpstreamStatus。
// 注意：调用方保证每个平台每轮只调用一次，这里不做任何重试。
func fetchResponse(client *http.Client, req *http.Request) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("%w: HTTP %d", ErrUpstreamStatus, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCalendarResponseBytes))
	if err != nil {
		return nil, err
	}
	if len(body) >= maxCalendarResponseBytes {
		return nil, fmt.Errorf("赛历抓取：响应体超过 %d 字节上限", maxCalendarResponseBytes)
	}
	return body, nil
}
