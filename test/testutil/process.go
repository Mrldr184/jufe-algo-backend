package testutil

// 子进程夹具的共享件（t11 / t15）：测试要起真实二进制时，端口从「选好」到「子进程 bind」
// 之间有竞态，进程输出又是「子进程写、测试读」的并发访问。两类都是夹具问题，不是被测行为，
// 所以集中在这里各给一份实现，test/api 与 test/server 共用。

import (
	"fmt"
	"net"
	"sync"
	"testing"
)

// FreeAddrs reserves n loopback addresses and releases them before returning.
//
// 先占满 n 个端口再一起释放：同一批地址因此互不相同。逐个「占一个放一个」时，上一次释放的
// 端口可能被下一次重新分到（http 与 metrics 撞在同一个端口上），也可能在返回前被别的进程拿走。
func FreeAddrs(t *testing.T, n int) []string {
	t.Helper()
	listeners := make([]net.Listener, 0, n)
	addrs := make([]string, 0, n)
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	for i := 0; i < n; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserve %d loopback addrs: %v", n, err)
		}
		listeners = append(listeners, listener)
		addrs = append(addrs, listener.Addr().String())
	}
	return addrs
}

// Retry calls attempt up to attempts times and returns nil on the first success.
//
// 用于「起子进程 + 等就绪」：端口被抢（bind: address already in use）这类失败换一组端口
// 重试即可，连续 attempts 次都失败才把最后一次的原因交给调用方判红。
func Retry(attempts int, attempt func(attemptNo int) error) error {
	if attempts < 1 {
		return fmt.Errorf("retry attempts must be >= 1, got %d", attempts)
	}
	var lastErr error
	for i := 1; i <= attempts; i++ {
		err := attempt(i)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return fmt.Errorf("all %d attempts failed, last error: %w", attempts, lastErr)
}

// CappedBuffer collects child-process output. It is safe for one writer plus concurrent
// readers (the test reads it to explain a failure while the child keeps writing), and
// keeps at most limit bytes so a noisy child cannot balloon the test process.
type CappedBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

// NewCappedBuffer returns a buffer capped at limit bytes; limit <= 0 means unlimited.
func NewCappedBuffer(limit int) *CappedBuffer {
	return &CappedBuffer{limit: limit}
}

func (b *CappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := len(p)
	if b.limit > 0 {
		remaining := b.limit - len(b.buf)
		if remaining <= 0 {
			return written, nil
		}
		if len(p) > remaining {
			p = p[:remaining]
		}
	}
	b.buf = append(b.buf, p...)
	return written, nil
}

func (b *CappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
