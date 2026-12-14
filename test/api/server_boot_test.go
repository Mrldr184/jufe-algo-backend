package api_test

// 独立验证（t11）：测试夹具的进程启动不吃端口竞态 —— 第一次启动撞上已被占用的端口时，
// 换端口重试后服务仍能就绪。端口/缓冲/重试的单元契约在 test/testutil/process_test.go
// （不依赖 DB，后端 job 的 -race 会跑）。

import (
	"net"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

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
			return taken.Addr().String(), testutil.FreeAddrs(t, 1)[0]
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
