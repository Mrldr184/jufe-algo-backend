package api_test

// 独立验证（t11）：测试夹具的进程启动不吃端口竞态。
// 断言的是行为，不是实现：同一批预留地址互不相同；第一次启动撞上已被占用的端口时，
// 换端口重试后服务仍能就绪。

import (
	"net"
	"net/http"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

func TestFreeAddrsAreDistinct(t *testing.T) {
	for round := 0; round < 100; round++ {
		addrs := freeAddrs(t, 2)
		if addrs[0] == addrs[1] {
			t.Fatalf("round %d: duplicate loopback addrs %v", round, addrs)
		}
	}
}

// syncBuffer 的契约就是「子进程写、测试读」，裸 strings.Builder 在这里是数据竞争，
// 用 -race 跑本用例可以抓住回退。
func TestSyncBufferAllowsConcurrentRead(t *testing.T) {
	var buf syncBuffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = buf.Write([]byte("serve: listening\n"))
		}
	}()
	for i := 0; i < 200; i++ {
		_ = buf.String()
	}
	<-done
	if got := buf.String(); !strings.Contains(got, "serve: listening") {
		t.Fatalf("buffer lost writes: %q", got)
	}
}

func TestStartServerRetriesWhenPortIsTaken(t *testing.T) {
	_ = testutil.RequirePostgres(t, "启动重试（端口被占）")
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy loopback port: %v", err)
	}
	defer func() { _ = taken.Close() }()

	original := serveAddrs
	attempts := 0
	serveAddrs = func(t *testing.T) (string, string) {
		t.Helper()
		attempts++
		if attempts == 1 {
			return taken.Addr().String(), freeAddrs(t, 1)[0]
		}
		return original(t)
	}
	t.Cleanup(func() { serveAddrs = original })

	st, _ := startServer(t)
	if attempts < 2 {
		t.Fatalf("serve attempt count = %d, want >= 2（第一次撞端口后应换端口重试）", attempts)
	}
	resp, payload := st.do(t, http.MethodGet, "/healthz", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz after retry = %d (%s)", resp.StatusCode, payload)
	}
}
